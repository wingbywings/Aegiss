package resource

import (
	"archive/zip"
	"bytes"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"path"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/wingbywings/Aegiss/internal/capability"
	"gopkg.in/yaml.v3"
)

const MaxSkillArchive = 4 << 20
const maxSkillUnpacked = 16 << 20
const maxSkillFiles = 192
const maxSkillMetadata = 64 << 10

// SkillGuidance reads the already-verified package's text without extracting
// any file to the filesystem or interpreting it as code.
func SkillGuidance(raw []byte) (string, error) {
	if len(raw) > MaxSkillArchive {
		return "", ErrSkillPackage
	}
	archive, err := zip.NewReader(bytes.NewReader(raw), int64(len(raw)))
	if err != nil {
		return "", ErrSkillPackage
	}
	for _, file := range archive.File {
		if file.Name == "SKILL.md" && file.Mode().IsRegular() {
			data, err := inspectSkillEntry(file, true)
			return string(data), err
		}
	}
	return "", ErrSkillPackage
}

var ErrSkillPackage = errors.New("invalid skill package")
var skillIdentifier = regexp.MustCompile(`^[a-z0-9][a-z0-9_.-]{0,79}$`)
var inferredMCPTokens = regexp.MustCompile(`\bmcp__[A-Za-z0-9_.-]+__[A-Za-z0-9_.-]+\b`)

type SkillRequirement struct {
	Kind    string `json:"kind"`
	Name    string `json:"name"`
	Version string `json:"version,omitempty"`
	Digest  string `json:"sha256,omitempty"`
}

type SkillManifest struct {
	Name           string             `json:"name"`
	Description    string             `json:"description"`
	Version        string             `json:"version"`
	Requires       []SkillRequirement `json:"requires,omitempty"`
	Permissions    []string           `json:"permissions,omitempty"`
	Runner         string             `json:"runner,omitempty"`
	TestEntry      string             `json:"test_entry,omitempty"`
	LegacyTools    bool               `json:"legacy_tools,omitempty"`
	HasExecutables bool               `json:"has_executables,omitempty"`
}

type SkillIssue struct {
	Kind   string `json:"kind"`
	Name   string `json:"name"`
	Reason string `json:"reason"`
}

// InspectSkill validates a ZIP in memory. Its files remain in the immutable
// project upload; neither metadata nor package content is loaded as code.
func InspectSkill(raw []byte) (SkillManifest, error) {
	var manifest SkillManifest
	if len(raw) > MaxSkillArchive {
		return manifest, ErrSkillPackage
	}
	archive, err := zip.NewReader(bytes.NewReader(raw), int64(len(raw)))
	if err != nil || len(archive.File) > maxSkillFiles {
		return manifest, ErrSkillPackage
	}
	entries := make(map[string]bool, len(archive.File))
	metadata := make(map[string][]byte, 2)
	executables := false
	var plainBytes uint64
	for _, file := range archive.File {
		name := strings.TrimSuffix(file.Name, "/")
		folded := strings.ToLower(name)
		if _, duplicate := entries[folded]; duplicate || !ValidGitPath(name) {
			return manifest, ErrSkillPackage
		}
		mode := file.Mode()
		entries[folded] = mode.IsDir()
		if file.UncompressedSize64 > maxSkillUnpacked-plainBytes {
			return manifest, ErrSkillPackage
		}
		plainBytes += file.UncompressedSize64
		if mode.IsDir() && file.UncompressedSize64 == 0 {
			continue
		}
		if !mode.IsRegular() {
			return manifest, ErrSkillPackage
		}
		if folded == "scripts" || strings.HasPrefix(folded, "scripts/") || mode.Perm()&0o111 != 0 {
			executables = true
		}
		data, err := inspectSkillEntry(file, name == "SKILL.md" || name == "aegiss.json")
		if err != nil {
			return manifest, err
		}
		if data != nil {
			metadata[name] = data
		}
	}
	for entry := range entries {
		for parent := path.Dir(entry); parent != "."; parent = path.Dir(parent) {
			if directory, exists := entries[parent]; exists && !directory {
				return manifest, ErrSkillPackage
			}
		}
	}
	manifest, err = parseSkillMetadata(metadata["SKILL.md"], metadata["aegiss.json"])
	if err != nil {
		return manifest, err
	}
	manifest.HasExecutables = executables
	if manifest.TestEntry != "" && !slices.ContainsFunc(archive.File, func(file *zip.File) bool {
		return file.Name == manifest.TestEntry && file.Mode().IsRegular()
	}) {
		return manifest, ErrSkillPackage
	}
	return manifest, nil
}

func inspectSkillEntry(file *zip.File, metadata bool) ([]byte, error) {
	if metadata && file.UncompressedSize64 > maxSkillMetadata {
		return nil, ErrSkillPackage
	}
	r, err := file.Open()
	if err != nil {
		return nil, ErrSkillPackage
	}
	defer r.Close()
	input := io.LimitReader(r, int64(file.UncompressedSize64)+1)
	if metadata {
		raw, err := io.ReadAll(input)
		if err != nil || uint64(len(raw)) != file.UncompressedSize64 || !utf8.Valid(raw) {
			return nil, ErrSkillPackage
		}
		return raw, nil
	}
	if n, err := io.Copy(io.Discard, input); err != nil || uint64(n) != file.UncompressedSize64 {
		return nil, ErrSkillPackage
	}
	return nil, nil
}

func parseSkillMetadata(markdown, config []byte) (SkillManifest, error) {
	var result SkillManifest
	doc := strings.ReplaceAll(string(markdown), "\r\n", "\n")
	body, ok := strings.CutPrefix(doc, "---\n")
	if !ok {
		return result, ErrSkillPackage
	}
	header, _, ok := strings.Cut(body+"\n", "\n---\n")
	var front struct {
		Name         string    `yaml:"name"`
		Description  string    `yaml:"description"`
		AllowedTools yaml.Node `yaml:"allowed-tools"`
		MCP          yaml.Node `yaml:"mcp"`
	}
	if !ok || yaml.Unmarshal([]byte(header), &front) != nil || !skillIdentifier.MatchString(front.Name) ||
		strings.TrimSpace(front.Description) == "" || len(front.Description) > 1024 {
		return result, ErrSkillPackage
	}
	result.Name, result.Description, result.Version = front.Name, front.Description, "1"
	result.LegacyTools = front.AllowedTools.Kind != 0 || front.MCP.Kind != 0
	if config != nil {
		var v struct {
			SchemaVersion int                `json:"schema_version"`
			Version       string             `json:"version"`
			Requires      []SkillRequirement `json:"requires"`
			Permissions   []string           `json:"permissions"`
			Runner        string             `json:"runner"`
			TestEntry     string             `json:"test_entry"`
		}
		decoder := json.NewDecoder(bytes.NewReader(config))
		decoder.DisallowUnknownFields()
		if decoder.Decode(&v) != nil || !errors.Is(decoder.Decode(new(any)), io.EOF) || v.SchemaVersion != 1 ||
			(v.Version != "" && !skillIdentifier.MatchString(v.Version)) ||
			(v.Runner != "" && !skillIdentifier.MatchString(v.Runner)) ||
			(v.TestEntry != "" && !ValidGitPath(v.TestEntry)) {
			return result, ErrSkillPackage
		}
		if v.Version != "" {
			result.Version = v.Version
		}
		result.Requires, result.Permissions, result.Runner, result.TestEntry = v.Requires, v.Permissions, v.Runner, v.TestEntry
	}
	sortedTokens := inferredMCPTokens.FindAllString(doc, 33)
	slices.Sort(sortedTokens)
	for _, name := range slices.Compact(sortedTokens) {
		if !slices.ContainsFunc(result.Requires, func(ref SkillRequirement) bool { return ref.Kind == "mcp" && ref.Name == name }) {
			result.Requires = append(result.Requires, SkillRequirement{Kind: "mcp", Name: name})
		}
	}
	if len(result.Requires) > 32 || len(result.Permissions) > 32 {
		return result, ErrSkillPackage
	}
	seen := make(map[[2]string]bool, len(result.Requires))
	for _, ref := range result.Requires {
		switch ref.Kind {
		case "file", "mcp", "skill", "script", "plugin":
		default:
			return result, ErrSkillPackage
		}
		key := [2]string{ref.Kind, ref.Name}
		if strings.TrimSpace(ref.Name) != ref.Name || ref.Name == "" || len(ref.Name) > 192 ||
			strings.ContainsAny(ref.Name, "\x00\r\n") || seen[key] ||
			(ref.Version != "" && !skillIdentifier.MatchString(ref.Version)) ||
			(ref.Digest != "" && !validSkillDigest(ref.Digest)) {
			return result, ErrSkillPackage
		}
		seen[key] = true
	}
	for _, permission := range result.Permissions {
		if !skillIdentifier.MatchString(permission) {
			return result, ErrSkillPackage
		}
	}
	return result, nil
}

func validSkillDigest(digest string) bool {
	_, err := hex.DecodeString(digest)
	return len(digest) == 64 && err == nil && digest == strings.ToLower(digest)
}

// CheckDependencies tests dependency pins against the current project-visible
// catalog. Matching a dependency never approves the candidate package.
func (s SkillManifest) CheckDependencies(fileRunner bool) []SkillIssue {
	issues := make([]SkillIssue, 0)
	for _, ref := range s.Requires {
		reason := "unapproved"
		if ref.Kind == "file" {
			_, available := capability.File(ref.Name, nil)
			_, pinned := capability.File(ref.Name, &capability.Ref{Version: ref.Version, Digest: ref.Digest})
			switch {
			case !available:
				reason = "missing"
			case ref.Version == "" || ref.Digest == "":
				reason = "unpinned"
			case !pinned:
				reason = "version_mismatch"
			case !fileRunner:
				reason = "runner_unavailable"
			default:
				continue
			}
		}
		issues = append(issues, SkillIssue{ref.Kind, ref.Name, reason})
	}
	for _, permission := range s.Permissions {
		issues = append(issues, SkillIssue{"permission", permission, "unapproved"})
	}
	if s.Runner != "" && (s.Runner != "file" || !fileRunner) {
		issues = append(issues, SkillIssue{"runner", s.Runner, "runner_unavailable"})
	}
	if s.LegacyTools {
		issues = append(issues, SkillIssue{"tool", "SKILL.md", "unapproved"})
	}
	if s.HasExecutables {
		issues = append(issues, SkillIssue{"script", "package", "unapproved"})
	}
	return issues
}
