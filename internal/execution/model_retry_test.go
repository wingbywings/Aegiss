package execution

import (
	"context"
	"errors"
	"fmt"
	"io"
	"testing"
	"testing/synctest"
	"time"

	db "github.com/wingbywings/Aegiss/db/runstore"
)

func TestModelRetryClassification(t *testing.T) {
	for _, err := range []error{io.EOF, fmt.Errorf("read stream: %w", io.ErrUnexpectedEOF), context.DeadlineExceeded,
		errors.New("openai: status 429: rate limit"), errors.New("status 503: unavailable"), errors.New("connection reset by peer")} {
		if !TransientModelError(err) {
			t.Errorf("missed %v", err)
		}
	}
	for _, err := range []error{nil, context.Canceled, errors.New("status 429: insufficient_quota"),
		errors.New("status 401: unexpected EOF"), errors.New("status 400: unsupported tools"), errors.New("unknown error")} {
		if TransientModelError(err) {
			t.Errorf("unexpected retry for %v", err)
		}
	}
	for _, reason := range []string{"model_timeout", "model_transient", "empty_planner_reply"} {
		if !missedDecision(db.RunWait{Kind: "stalled", Reason: reason}) ||
			missedDecision(db.RunWait{Kind: "stalled", Reason: reason, NeedsInput: true}) {
			t.Fatal(reason)
		}
	}
	for _, reason := range []string{"model_call_failed", "model_read_permission_or_limit", "input_digest_mismatch", "browser_scope_denied"} {
		if missedDecision(db.RunWait{Kind: "stalled", Reason: reason}) {
			t.Errorf("unexpected recovery for %s", reason)
		}
	}
}

func TestModelRetryPolicyAndCancellation(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		start := time.Now()
		for i := range 2 {
			if !WaitModelRetry(t.Context(), i) || time.Since(start) != time.Duration(i+1)*3*time.Second {
				t.Fatalf("unexpected wait for retry %d", i)
			}
		}
		if WaitModelRetry(t.Context(), 2) {
			t.Fatal("unexpected third retry")
		}
		ctx, cancel := context.WithCancel(t.Context())
		start = time.Now()
		time.AfterFunc(time.Second, cancel)
		if WaitModelRetry(ctx, 0) || time.Since(start) != time.Second {
			t.Fatal("retry ignored cancellation")
		}
	})
}
