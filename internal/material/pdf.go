package material

import (
	"context"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/klippa-app/go-pdfium/requests"
	"github.com/klippa-app/go-pdfium/webassembly"
	"github.com/tetratelabs/wazero"
	"github.com/tetratelabs/wazero/api"
	"github.com/tetratelabs/wazero/experimental"
)

var pdfCache = wazero.NewCompilationCache()

func pdfText(parent context.Context, raw []byte) (text string, err error) {
	ctx, cancel := context.WithTimeout(parent, 30*time.Second)
	defer cancel()
	// Share only compiled code. Each document gets a memory-limited runtime
	// with no host mounts, and cancellation interrupts in-flight WASM calls.
	cfg := wazero.NewRuntimeConfig().WithCoreFeatures(api.CoreFeaturesV2 | experimental.CoreFeaturesExceptionHandling).
		WithMemoryLimitPages(4096).WithCloseOnContextDone(true).WithCompilationCache(pdfCache)
	p, err := webassembly.Init(webassembly.Config{Context: ctx, MaxTotal: 1, FSConfig: wazero.NewFSConfig(), RuntimeConfig: cfg, Stdout: io.Discard, Stderr: io.Discard})
	if err != nil {
		return "", ErrDocument
	}
	defer p.Close()
	inst, err := p.GetInstanceWithContext(ctx)
	if err != nil {
		return "", ErrDocument
	}
	defer inst.Close()
	doc, err := inst.OpenDocument(&requests.OpenDocument{File: &raw})
	if err != nil {
		return "", ErrDocument
	}
	count, err := inst.FPDF_GetPageCount(&requests.FPDF_GetPageCount{Document: doc.Document})
	if err != nil {
		return "", ErrDocument
	}
	if count.PageCount > 2000 {
		return "", ErrLimit
	}
	var out output
	for i := 0; i < count.PageCount; i++ {
		if ctx.Err() != nil {
			return "", ErrLimit
		}
		page, err := inst.GetPageText(&requests.GetPageText{Page: requests.Page{ByIndex: &requests.PageByIndex{Document: doc.Document, Index: i}}})
		if err != nil {
			return "", ErrDocument
		}
		content := strings.TrimSpace(strings.ReplaceAll(page.Text, "\x00", ""))
		if content != "" {
			if out.add(fmt.Sprintf("[Page %d]\n", i+1)) != nil || out.add(content) != nil || out.add("\n") != nil {
				return "", ErrLimit
			}
		}
	}
	return out.String(), nil
}
