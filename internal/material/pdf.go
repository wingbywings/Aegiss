package material

import (
	"context"
	"fmt"
	"io"
	"strings"
	"sync"
	"time"

	"github.com/klippa-app/go-pdfium/requests"
	"github.com/klippa-app/go-pdfium/webassembly"
	"github.com/tetratelabs/wazero"
	"github.com/tetratelabs/wazero/api"
	"github.com/tetratelabs/wazero/experimental"
)

var (
	pdfCache      = wazero.NewCompilationCache()
	pdfCacheMu    sync.Mutex
	pdfCacheReady bool
)

func pdfRuntimeConfig() wazero.RuntimeConfig {
	return wazero.NewRuntimeConfig().WithCoreFeatures(api.CoreFeaturesV2 | experimental.CoreFeaturesExceptionHandling).
		WithMemoryLimitPages(4096).WithCloseOnContextDone(true).WithCompilationCache(pdfCache)
}

func ensurePDFCache(parent context.Context) error {
	pdfCacheMu.Lock()
	defer pdfCacheMu.Unlock()
	if pdfCacheReady {
		return nil
	}
	if parent.Err() != nil {
		return parent.Err()
	}
	// Warm up compilation of the embedded static PDFium WASM binary separately
	// so one-time compilation does not consume per-document extraction timeouts.
	p, err := webassembly.Init(webassembly.Config{
		Context:       parent,
		MaxTotal:      1,
		FSConfig:      wazero.NewFSConfig(),
		RuntimeConfig: pdfRuntimeConfig(),
		Stdout:        io.Discard,
		Stderr:        io.Discard,
	})
	if err != nil {
		if parent.Err() != nil {
			return parent.Err()
		}
		return ErrDocument
	}
	_ = p.Close()
	pdfCacheReady = true
	return nil
}

func pdfStepError(parent, ctx context.Context) error {
	if parent.Err() != nil {
		return parent.Err()
	}
	if ctx.Err() != nil {
		return ErrLimit
	}
	return ErrDocument
}

func pdfText(parent context.Context, raw []byte) (text string, err error) {
	if err := ensurePDFCache(parent); err != nil {
		return "", err
	}
	ctx, cancel := context.WithTimeout(parent, 30*time.Second)
	defer cancel()
	// Share only compiled code. Each document gets a memory-limited runtime
	// with no host mounts, and cancellation interrupts in-flight WASM calls.
	p, err := webassembly.Init(webassembly.Config{Context: ctx, MaxTotal: 1, FSConfig: wazero.NewFSConfig(), RuntimeConfig: pdfRuntimeConfig(), Stdout: io.Discard, Stderr: io.Discard})
	if err != nil {
		return "", pdfStepError(parent, ctx)
	}
	defer p.Close()
	inst, err := p.GetInstanceWithContext(ctx)
	if err != nil {
		return "", pdfStepError(parent, ctx)
	}
	defer inst.Close()
	doc, err := inst.OpenDocument(&requests.OpenDocument{File: &raw})
	if err != nil {
		return "", pdfStepError(parent, ctx)
	}
	count, err := inst.FPDF_GetPageCount(&requests.FPDF_GetPageCount{Document: doc.Document})
	if err != nil {
		return "", pdfStepError(parent, ctx)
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
			return "", pdfStepError(parent, ctx)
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
