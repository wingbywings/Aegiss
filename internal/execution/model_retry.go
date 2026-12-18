package execution

import (
	"context"
	"errors"
	"io"
	"net"
	"regexp"
	"strings"
	"time"

	"github.com/wingbywings/Aegiss/internal/modelprovider"
)

// The SDK exposes HTTP failures as text. Only retry recognized temporary
// failures. An unknown error, a bad request or an exhausted account needs
// intervention, even when the provider also mentions a connection problem.
var modelStatus = regexp.MustCompile(`(?i)\b(?:status(?: code)?|http)\s*[:=]?\s*(\d{3})\b`)

func TransientModelError(err error) bool {
	if err == nil || errors.Is(err, context.Canceled) || modelprovider.IsQuotaExhaustedMessage(err.Error()) {
		return false
	}
	if m := modelStatus.FindStringSubmatch(err.Error()); m != nil {
		switch m[1] {
		case "408", "429", "500", "502", "503", "504", "529":
			return true
		}
		return false
	}
	var network net.Error
	if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) || errors.Is(err, context.DeadlineExceeded) ||
		(errors.As(err, &network) && network.Timeout()) {
		return true
	}
	message := strings.ToLower(err.Error())
	for _, marker := range []string{"unexpected eof", "connection reset by peer", "broken pipe", "connection refused", "stream interrupted", "stream error:", "stream closed", "server closed idle connection", "i/o timeout"} {
		if strings.Contains(message, marker) {
			return true
		}
	}
	return false
}

const (
	IntentRetries    = 2
	IntentRetryDelay = 3 * time.Second
)

// WaitModelRetry follows ARTEX server/engine.go after SDK retries and failover.
// Index zero is the first extra attempt.
func WaitModelRetry(ctx context.Context, index int) bool {
	if index >= IntentRetries || ctx.Err() != nil {
		return false
	}
	timer := time.NewTimer(IntentRetryDelay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return ctx.Err() == nil
	}
}
