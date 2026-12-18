// Package material extracts searchable text from an immutable publication.
// It never follows external relationships, runs macros or evaluates formulas.
package material

import (
	"bytes"
	"context"
	"errors"
	"path"
	"strings"
	"unicode/utf8"
)

const maxText = 32 << 20

var (
	ErrNoText   = errors.New("no readable text")
	ErrLimit    = errors.New("document exceeds extraction limits")
	ErrDocument = errors.New("invalid or encrypted document")
	slots       = make(chan struct{}, 2)
)

func Extract(ctx context.Context, name string, raw []byte) (string, error) {
	if len(raw) > maxText {
		return "", ErrLimit
	}
	ext := strings.ToLower(path.Ext(name))
	if bytes.HasPrefix(raw, []byte("%PDF-")) {
		ext = ".pdf"
	}
	switch ext {
	case ".pdf", ".docx", ".xlsx":
	default:
		if bytes.IndexByte(raw, 0) >= 0 || !utf8.Valid(raw) {
			return "", ErrNoText
		}
		return string(raw), nil
	}
	select {
	case slots <- struct{}{}:
		defer func() { <-slots }()
	case <-ctx.Done():
		return "", ctx.Err()
	}
	var text string
	var err error
	if ext == ".pdf" {
		text, err = pdfText(ctx, raw)
	} else {
		text, err = officeText(ctx, raw, ext)
	}
	if err != nil {
		return "", err
	}
	if strings.TrimSpace(text) == "" {
		return "", ErrNoText
	}
	return text, nil
}

type output struct{ strings.Builder }

func (o *output) add(s string) error {
	if len(s) > maxText-o.Len() {
		return ErrLimit
	}
	o.WriteString(s)
	return nil
}
