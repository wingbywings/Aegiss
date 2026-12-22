package runtimeapi

import (
	"errors"
	"strings"
	"testing"
)

func TestDraftFailureReason(t *testing.T) {
	got := draftFailureReason(errors.New(`anthropic: status 400: {"error":{"type":"invalid_request_error","message":"K3.1 Pro does not support disabled thinking mode. Please enable thinking and try again, or choose another model."},"type":"error"}`))
	if !strings.Contains(got, "HTTP 400") || !strings.Contains(got, "does not support disabled thinking mode") {
		t.Fatalf("provider message: %q", got)
	}
	got = draftFailureReason(errors.New(`openai: status 401: {"error":{"message":"invalid api_key=sk-secretvalue123"}}`))
	if strings.Contains(got, "sk-secretvalue123") || !strings.Contains(got, "HTTP 401") {
		t.Fatalf("secret leaked: %q", got)
	}
	if got = draftFailureReason(errors.New("invalid memory agent response")); got != "The model returned an invalid memory draft" {
		t.Fatalf("invalid draft: %q", got)
	}
	if got = draftFailureReason(errors.New("invalid research proposal")); got != "The model returned an invalid research draft" {
		t.Fatalf("invalid research: %q", got)
	}
}
