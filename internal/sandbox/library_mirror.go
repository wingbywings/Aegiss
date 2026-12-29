package sandbox

import (
	"bytes"
	"encoding/json"
	"fmt"
	"hash/fnv"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"unicode"
	"unicode/utf8"
)

// MirrorArtifact carries the fields needed to materialize an active domain
// library item into the host-side read-only mirror without importing db/runstore.
type MirrorArtifact struct {
	ID         int64
	Name       string
	Summary    string
	Version    int
	Kind       string
	SourcePath string
	Digest     string
	Size       int
	Content    []byte
	Body       *string
}

type LibraryMirrorEntry struct {
	ID         int64  `json:"id"`
	Name       string `json:"name"`
	Version    int    `json:"version"`
	Kind       string `json:"kind"`
	Size       int    `json:"size"`
	Summary    string `json:"summary,omitempty"`
	Digest     string `json:"sha256"`
	LatestPath string `json:"latest_path,omitempty"`
	TextPath   string `json:"text_path,omitempty"`
	ByIDPath   string `json:"by_id_path"`
}

type LibraryMirrorIndex struct {
	ProjectID int64                `json:"project_id"`
	Entries   []LibraryMirrorEntry `json:"entries"`
}

var libraryMirrorLocks [63]sync.Mutex

func lockLibraryMirror(projectID int64) func() {
	h := fnv.New32a()
	_, _ = fmt.Fprintf(h, "%d", projectID)
	mu := &libraryMirrorLocks[h.Sum32()%uint32(len(libraryMirrorLocks))]
	mu.Lock()
	return mu.Unlock
}

// LibraryMirrorRoot returns <dataDir>/domain-library/<projectID>.
func LibraryMirrorRoot(dataDir string, projectID int64) string {
	return filepath.Join(filepath.Clean(dataDir), "domain-library", strconv.FormatInt(projectID, 10))
}

func safeMirrorFilename(raw string, fallback string) string {
	name := strings.TrimSpace(path.Base(strings.ReplaceAll(raw, "\\", "/")))
	if name == "" || name == "." || name == ".." || name == "/" {
		name = fallback
	}
	name = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || strings.ContainsRune("/\\:*?\"<>|", r) {
			return '_'
		}
		return r
	}, name)
	name = strings.TrimSpace(name)
	for strings.HasPrefix(name, ".") {
		name = "_" + name[1:]
	}
	if name == "" {
		name = fallback
	}
	for len(name) > 180 {
		_, n := utf8.DecodeRuneInString(name)
		name = name[n:]
	}
	return name
}

func withIDDisambiguator(name string, id int64) string {
	ext := path.Ext(name)
	stem := strings.TrimSuffix(name, ext)
	suffix := fmt.Sprintf("-%d", id)
	if len(stem)+len(suffix)+len(ext) > 200 {
		maxStem := 200 - len(suffix) - len(ext)
		if maxStem > 0 {
			for len(stem) > maxStem {
				_, size := utf8.DecodeLastRuneInString(stem)
				stem = stem[:len(stem)-size]
			}
		} else {
			stem = "file"
		}
	}
	return stem + suffix + ext
}

func writeFileAtomic(dst string, data []byte) error {
	if existing, err := os.ReadFile(dst); err == nil && bytes.Equal(existing, data) {
		return nil
	}
	dir := filepath.Dir(dst)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".aegiss-lib-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpName)
		}
	}()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Chmod(0o644); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpName, dst); err != nil {
		return err
	}
	cleanup = false
	return nil
}

func linkOrCopyAtomic(src, dst string, data []byte) error {
	if srcInfo, err := os.Stat(src); err == nil {
		if dstInfo, derr := os.Stat(dst); derr == nil && os.SameFile(srcInfo, dstInfo) {
			return nil
		}
	}
	dir := filepath.Dir(dst)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	tmp := filepath.Join(dir, fmt.Sprintf(".aegiss-link-%d", os.Getpid()))
	_ = os.Remove(tmp)
	if err := os.Link(src, tmp); err == nil {
		if rerr := os.Rename(tmp, dst); rerr == nil {
			return nil
		}
		_ = os.Remove(tmp)
	}
	return writeFileAtomic(dst, data)
}

func isPlainTextFile(name string, data []byte) bool {
	ext := strings.ToLower(path.Ext(name))
	switch ext {
	case ".txt", ".md", ".markdown", ".csv", ".tsv", ".json", ".jsonl", ".yaml", ".yml", ".xml", ".html", ".htm", ".py", ".sh", ".js", ".ts", ".go", ".sql", ".ini", ".toml", ".log":
		return utf8.Valid(data) && bytes.IndexByte(data, 0) < 0
	default:
		return false
	}
}

// SyncDomainLibraryMirror atomically synchronizes a project's read-only domain
// library mirror directory while keeping the root directory inode stable for
// active Docker bind mounts.
func SyncDomainLibraryMirror(dataDir string, projectID int64, items []MirrorArtifact) (string, error) {
	if strings.TrimSpace(dataDir) == "" || projectID <= 0 {
		return "", fmt.Errorf("invalid domain library mirror target")
	}
	unlock := lockLibraryMirror(projectID)
	defer unlock()

	var public, private []MirrorArtifact
	for _, item := range items {
		if item.Kind == "wallet" {
			private = append(private, item)
			continue
		}
		if strings.HasSuffix(strings.ToLower(item.Name), ".bgwkey") || strings.HasSuffix(strings.ToLower(item.SourcePath), ".bgwkey") || bytes.HasPrefix(item.Content, []byte("BGWKEY")) {
			continue
		}
		public = append(public, item)
	}
	root := LibraryMirrorRoot(dataDir, projectID)
	if _, err := syncMirror(root, projectID, public); err != nil {
		return "", err
	}
	signer := SignerMirrorRoot(dataDir, projectID)
	if len(private) > 0 {
		parent := filepath.Dir(signer)
		if err := os.MkdirAll(parent, 0o700); err != nil {
			return "", err
		}
		if err := os.Chmod(parent, 0o700); err != nil {
			return "", err
		}
	}
	if _, err := os.Stat(signer); len(private) > 0 || err == nil {
		if _, err := syncMirror(signer, projectID, private); err != nil {
			return "", err
		}
	}
	return root, nil
}

func SignerMirrorRoot(dataDir string, projectID int64) string {
	return filepath.Join(filepath.Clean(dataDir), "signer-library", strconv.FormatInt(projectID, 10))
}

func syncMirror(root string, projectID int64, items []MirrorArtifact) (string, error) {
	byIDDir := filepath.Join(root, "by-id")
	latestDir := filepath.Join(root, "latest")
	textDir := filepath.Join(latestDir, ".text")
	for _, d := range []string{root, byIDDir, latestDir, textDir} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			return "", err
		}
	}

	// Select highest version (tie-break highest ID) per distinct artifact name.
	latestByName := map[string]MirrorArtifact{}
	for _, item := range items {
		prev, exists := latestByName[item.Name]
		if !exists || item.Version > prev.Version || (item.Version == prev.Version && item.ID > prev.ID) {
			latestByName[item.Name] = item
		}
	}
	// Deterministic ordering for collision disambiguation.
	latestList := make([]MirrorArtifact, 0, len(latestByName))
	for _, item := range latestByName {
		latestList = append(latestList, item)
	}
	sort.Slice(latestList, func(i, j int) bool {
		if latestList[i].ID != latestList[j].ID {
			return latestList[i].ID < latestList[j].ID
		}
		return latestList[i].Name < latestList[j].Name
	})

	usedLatestNames := map[string]bool{}
	latestFileByID := map[int64]string{}
	textFileByID := map[int64]string{}
	for _, item := range latestList {
		candidate := safeMirrorFilename(item.Name, fmt.Sprintf("artifact-%d", item.ID))
		if item.SourcePath != "" && path.Ext(candidate) == "" && path.Ext(item.SourcePath) != "" {
			candidate += path.Ext(item.SourcePath)
		}
		if usedLatestNames[strings.ToLower(candidate)] {
			candidate = withIDDisambiguator(candidate, item.ID)
		}
		usedLatestNames[strings.ToLower(candidate)] = true
		latestFileByID[item.ID] = candidate
	}

	keepByID := map[string]bool{}
	keepLatest := map[string]bool{".text": true}
	keepText := map[string]bool{}

	// Sort entries newest-first in INDEX.json.
	sortedItems := make([]MirrorArtifact, len(items))
	copy(sortedItems, items)
	sort.Slice(sortedItems, func(i, j int) bool { return sortedItems[i].ID > sortedItems[j].ID })

	entries := make([]LibraryMirrorEntry, 0, len(sortedItems))
	for _, item := range sortedItems {
		idStr := strconv.FormatInt(item.ID, 10)
		base := safeMirrorFilename(item.SourcePath, "")
		if base == "" {
			base = safeMirrorFilename(item.Name, fmt.Sprintf("artifact-%d", item.ID))
		}
		itemDir := filepath.Join(byIDDir, idStr)
		itemFile := filepath.Join(itemDir, base)
		if err := writeFileAtomic(itemFile, item.Content); err != nil {
			return "", err
		}
		keepByID[idStr] = true
		// Prune any unexpected files inside by-id/<id>/.
		if dirEntries, err := os.ReadDir(itemDir); err == nil {
			for _, de := range dirEntries {
				if de.Name() != base {
					_ = os.RemoveAll(filepath.Join(itemDir, de.Name()))
				}
			}
		}

		entry := LibraryMirrorEntry{
			ID:       item.ID,
			Name:     item.Name,
			Version:  item.Version,
			Kind:     item.Kind,
			Size:     len(item.Content),
			Summary:  item.Summary,
			Digest:   item.Digest,
			ByIDPath: "by-id/" + idStr + "/" + base,
		}
		if latestName, ok := latestFileByID[item.ID]; ok {
			dst := filepath.Join(latestDir, latestName)
			if err := linkOrCopyAtomic(itemFile, dst, item.Content); err != nil {
				return "", err
			}
			keepLatest[latestName] = true
			entry.LatestPath = "latest/" + latestName
			if item.Body != nil && strings.TrimSpace(*item.Body) != "" && !isPlainTextFile(latestName, item.Content) {
				textName := latestName + ".txt"
				textDst := filepath.Join(textDir, textName)
				if err := writeFileAtomic(textDst, []byte(*item.Body)); err != nil {
					return "", err
				}
				keepText[textName] = true
				entry.TextPath = "latest/.text/" + textName
				textFileByID[item.ID] = entry.TextPath
			}
		}
		entries = append(entries, entry)
	}
	_ = textFileByID

	// Prune stale by-id/<id> dirs.
	if dirs, err := os.ReadDir(byIDDir); err == nil {
		for _, de := range dirs {
			if !keepByID[de.Name()] {
				_ = os.RemoveAll(filepath.Join(byIDDir, de.Name()))
			}
		}
	}
	// Prune stale latest/* files.
	if files, err := os.ReadDir(latestDir); err == nil {
		for _, de := range files {
			if !keepLatest[de.Name()] {
				_ = os.RemoveAll(filepath.Join(latestDir, de.Name()))
			}
		}
	}
	// Prune stale latest/.text/* files.
	if files, err := os.ReadDir(textDir); err == nil {
		for _, de := range files {
			if !keepText[de.Name()] {
				_ = os.RemoveAll(filepath.Join(textDir, de.Name()))
			}
		}
	}

	idx := LibraryMirrorIndex{
		ProjectID: projectID,
		Entries:   entries,
	}
	raw, err := json.MarshalIndent(idx, "", "  ")
	if err != nil {
		return "", err
	}
	if err := writeFileAtomic(filepath.Join(root, "INDEX.json"), raw); err != nil {
		return "", err
	}
	return root, nil
}

// RemoveDomainLibraryMirror removes a deleted project's mirror directory.
func RemoveDomainLibraryMirror(dataDir string, projectID int64) error {
	if strings.TrimSpace(dataDir) == "" || projectID <= 0 {
		return nil
	}
	unlock := lockLibraryMirror(projectID)
	defer unlock()
	if err := os.RemoveAll(SignerMirrorRoot(dataDir, projectID)); err != nil {
		return err
	}
	return os.RemoveAll(LibraryMirrorRoot(dataDir, projectID))
}

// LookupLibraryArtifact resolves a host file path inside libraryRoot to its
// artifact ID and sha256 digest using INDEX.json (or the by-id/<id>/ prefix).
func LookupLibraryArtifact(libraryRoot, hostPath string) (id int64, digest string, ok bool) {
	if strings.TrimSpace(libraryRoot) == "" || strings.TrimSpace(hostPath) == "" {
		return 0, "", false
	}
	rel, err := filepath.Rel(filepath.Clean(libraryRoot), filepath.Clean(hostPath))
	if err != nil || strings.HasPrefix(rel, "..") || rel == "." {
		return 0, "", false
	}
	relSlash := filepath.ToSlash(rel)
	raw, err := os.ReadFile(filepath.Join(libraryRoot, "INDEX.json"))
	if err == nil {
		var idx LibraryMirrorIndex
		if json.Unmarshal(raw, &idx) == nil {
			for _, e := range idx.Entries {
				if e.LatestPath == relSlash || e.TextPath == relSlash || e.ByIDPath == relSlash {
					return e.ID, e.Digest, true
				}
			}
		}
	}
	segs := strings.Split(relSlash, "/")
	if len(segs) >= 2 && segs[0] == "by-id" {
		if parsed, err := strconv.ParseInt(segs[1], 10, 64); err == nil && parsed > 0 {
			return parsed, "", true
		}
	}
	return 0, "", false
}
