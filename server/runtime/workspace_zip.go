package runtimeapi

import (
	"archive/zip"
	"bytes"
	"errors"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/wingbywings/Aegiss/internal/sandbox"
)

var (
	errArchiveTooLarge    = errors.New("archive_too_large")
	errArchiveUnavailable = errors.New("archive_unavailable")
)

func skipWorkspaceInternalName(name string) bool {
	return name == ".git" || name == ".tmp" || name == ".tool-out" || name == "node_modules"
}

func (a *aegissAPI) downloadWorkspaceZip(w http.ResponseWriter, root, absPath, cleanRel string) {
	payload, filename, err := buildWorkspaceZip(root, absPath, cleanRel)
	if err != nil {
		switch {
		case errors.Is(err, errArchiveTooLarge):
			aegissError(w, http.StatusRequestEntityTooLarge, "archive_too_large")
		case errors.Is(err, errArchiveUnavailable):
			aegissError(w, http.StatusConflict, "archive_unavailable")
		default:
			aegissError(w, http.StatusInternalServerError, err.Error())
		}
		return
	}
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Type", "application/zip")
	w.Header().Set("Content-Disposition", `attachment; filename="`+filename+`"`)
	w.Header().Set("Content-Length", strconv.Itoa(len(payload)))
	_, _ = w.Write(payload)
}

func buildWorkspaceZip(root, absPath, cleanRel string) ([]byte, string, error) {
	rootReal, ok := sandbox.CheckPathWithinRoot(root, root)
	if !ok {
		rootReal = filepath.Clean(root)
	}
	prefix := cleanRel
	filename := "workspace.zip"
	if cleanRel != "" {
		filename = strings.ReplaceAll(path.Base(cleanRel), `"`, "_") + ".zip"
	}

	type member struct {
		abs  string
		name string
	}
	members := make([]member, 0, 32)
	var total int64
	tooLarge := false
	err := filepath.WalkDir(absPath, func(cur string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		name := d.Name()
		if d.IsDir() && skipWorkspaceInternalName(name) {
			return filepath.SkipDir
		}
		relToTarget, err := filepath.Rel(absPath, cur)
		if err != nil {
			return err
		}
		slashRel := filepath.ToSlash(relToTarget)
		fullRel := slashRel
		if prefix != "" && slashRel != "." {
			fullRel = prefix + "/" + slashRel
		} else if prefix != "" {
			fullRel = prefix
		} else if slashRel == "." {
			return nil
		}
		if isSensitiveWorkspaceRel(fullRel) {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if d.Type()&os.ModeSymlink != 0 {
			if _, ok := sandbox.CheckPathWithinRoot(rootReal, cur); !ok {
				if d.IsDir() {
					return filepath.SkipDir
				}
				return nil
			}
		}
		if d.IsDir() {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() {
			return nil
		}
		if _, ok := sandbox.CheckPathWithinRoot(rootReal, cur); !ok {
			return nil
		}
		if total+info.Size() > maxWorkspaceZipBytes || len(members) >= maxWorkspaceZipFiles {
			tooLarge = true
			return fs.SkipAll
		}
		total += info.Size()
		zipName := fullRel
		if zipName == "" || zipName == "." {
			zipName = path.Base(cur)
		}
		if strings.Contains(zipName, "..") || strings.HasPrefix(zipName, "/") {
			return errArchiveUnavailable
		}
		members = append(members, member{abs: cur, name: zipName})
		return nil
	})
	if err != nil {
		return nil, "", err
	}
	if tooLarge {
		return nil, "", errArchiveTooLarge
	}

	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for _, item := range members {
		src, err := os.Open(item.abs)
		if err != nil {
			_ = zw.Close()
			return nil, "", errArchiveUnavailable
		}
		dst, err := zw.Create(item.name)
		if err != nil {
			_ = src.Close()
			_ = zw.Close()
			return nil, "", errArchiveUnavailable
		}
		_, copyErr := io.Copy(dst, src)
		_ = src.Close()
		if copyErr != nil {
			_ = zw.Close()
			return nil, "", errArchiveUnavailable
		}
	}
	if err := zw.Close(); err != nil {
		return nil, "", err
	}
	return buf.Bytes(), filename, nil
}
