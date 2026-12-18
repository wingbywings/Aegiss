package execution

import (
	"archive/zip"
	"bytes"
	"crypto/rand"
	"image/png"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// Worker-provided bytes are never serialized into transcripts. Only a
// host-generated name relative to the task root is returned to the model.
func saveBrowserCapture(cfg AssemblyConfig, obs *browserObservation) (string, error) {
	data := obs.capture
	if obs.Command == "tracing-stop" {
		var err error
		data, err = packBrowserTrace(obs.trace)
		if err != nil {
			return "", err
		}
	}
	if obs.Failed || obs.Notice == "login_page" || len(data) == 0 || len(data) > 4<<20 {
		return "", ErrBrowserSnapshot
	}
	var ext string
	switch obs.Command {
	case "video-stop":
		if !bytes.HasPrefix(data, []byte{0x1a, 0x45, 0xdf, 0xa3}) || !bytes.Contains(data[:min(len(data), 128)], []byte("webm")) {
			return "", ErrBrowserSnapshot
		}
		ext = ".webm"
	case "tracing-stop":
		ext = ".zip"
	case "screenshot":
		meta, err := png.DecodeConfig(bytes.NewReader(data))
		if err != nil || meta.Width > 8192 || meta.Height > 8192 || meta.Width*meta.Height > 12<<20 {
			return "", ErrBrowserSnapshot
		}
		if _, err := png.Decode(bytes.NewReader(data)); err != nil {
			return "", ErrBrowserSnapshot
		}
		ext = ".png"
	case "pdf":
		if !bytes.HasPrefix(data, []byte("%PDF-")) || !bytes.HasSuffix(bytes.TrimSpace(data), []byte("%%EOF")) {
			return "", ErrBrowserSnapshot
		}
		ext = ".pdf"
	default:
		return "", ErrBrowserSnapshot
	}
	root, err := os.OpenRoot(cfg.WorkDir)
	if err != nil {
		return "", err
	}
	defer root.Close()
	path := filepath.Join(cfg.DefaultSubdir, "browser-"+rand.Text()+ext)
	file, err := root.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return "", err
	}
	_, err = file.Write(data)
	if closeErr := file.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		_ = root.Remove(path)
		return "", err
	}
	return filepath.ToSlash(path), nil
}

var traceMember = regexp.MustCompile(`^(trace-[0-9]+\.(trace|network|stacks)|(resources|screencast)/[a-zA-Z0-9@_-][a-zA-Z0-9@_.-]{0,180})$`)

func packBrowserTrace(parts map[string][]byte) ([]byte, error) {
	var body bytes.Buffer
	w := zip.NewWriter(&body)
	left := 4 << 20
	found := false
	if len(parts) > 512 {
		return nil, ErrBrowserSnapshot
	}
	for name, data := range parts {
		left -= len(data)
		if left < 0 || !traceMember.MatchString(name) {
			return nil, ErrBrowserSnapshot
		}
		if strings.HasSuffix(name, ".trace") && len(data) > 0 {
			found = true
		}
		f, err := w.Create(name)
		if err != nil {
			return nil, err
		}
		if _, err = f.Write(data); err != nil {
			return nil, err
		}
	}
	if !found || w.Close() != nil {
		return nil, ErrBrowserSnapshot
	}
	return body.Bytes(), nil
}
