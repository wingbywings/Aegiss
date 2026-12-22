// Package toolreceipt carries observations from the tool implementation to
// the caller. Each invocation gets its own result, including concurrent calls.
package toolreceipt

import (
	"context"
	"crypto/sha256"
	"fmt"
	"net/url"
)

type Result struct {
	Target        string `json:"target"`
	RequestTarget string `json:"request_target,omitempty"`
	Digest        string `json:"sha256"`
	Size          int64  `json:"size_bytes"`
	ExitCode      *int   `json:"exit_code,omitempty"`
	HTTPStatus    *int   `json:"http_status,omitempty"`
}
type key struct{}

func Capture(ctx context.Context, r *Result) context.Context { return context.WithValue(ctx, key{}, r) }
func Current(ctx context.Context) *Result                    { v, _ := ctx.Value(key{}).(*Result); return v }
func Hash(data []byte) string                                { return fmt.Sprintf("%x", sha256.Sum256(data)) }
func (r *Result) Data(data []byte)                           { r.Size = int64(len(data)); r.Digest = Hash(data) }
func Command(ctx context.Context, cmd string, code int, output string) {
	if r := Current(ctx); r != nil {
		r.Target = Hash([]byte(cmd))
		r.ExitCode = &code
		r.Data([]byte(output))
	}
}
func URLTarget(u *url.URL) string {
	// Never store URL credentials, paths, fragment or query values in the ledger.
	v := *u
	v.Fragment = ""
	v.User = nil
	return v.Scheme + "://" + v.Host + "#" + Hash([]byte(v.String()))
}
func Response(ctx context.Context, u *url.URL, code int, body []byte) {
	if r := Current(ctx); r != nil {
		r.Target = URLTarget(u)
		r.HTTPStatus = &code
		r.Data(body)
	}
}

func RequestURL(ctx context.Context, raw string) {
	if r := Current(ctx); r != nil {
		if u, err := url.Parse(raw); err == nil && u.Host != "" {
			r.RequestTarget = URLTarget(u)
		}
	}
}
