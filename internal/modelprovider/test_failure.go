package modelprovider

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"strconv"
	"strings"
	"syscall"
)

// Only return allowlisted diagnostics. Provider errors may include the full
// response body, request URL, API key or proxy credentials.
func TestFailure(err error, stop string) (reason, message string) {
	if err == nil {
		if stop == "max_tokens" || stop == "length" {
			return "token_limit", "Reached the test token limit before returning text"
		}
		return "empty_response", "The model returned no text"
	}

	var dns *net.DNSError
	var cert *tls.CertificateVerificationError
	var network net.Error
	var syntax *json.SyntaxError
	var mismatch *json.UnmarshalTypeError
	switch {
	case errors.Is(err, context.DeadlineExceeded), errors.As(err, &network) && network.Timeout():
		return "timeout", "Request timed out"
	case errors.Is(err, context.Canceled):
		return "canceled", "Request canceled"
	case errors.As(err, &dns):
		return "dns", "DNS lookup failed"
	case errors.As(err, &cert):
		return "certificate", "TLS certificate verification failed"
	case errors.Is(err, syscall.ECONNREFUSED):
		return "refused", "Connection refused"
	case errors.Is(err, syscall.ECONNRESET):
		return "reset", "Connection reset by peer"
	case errors.As(err, &syntax), errors.As(err, &mismatch):
		return "invalid_response", "The response does not match the selected API protocol"
	case errors.As(err, &network):
		return "network", "Could not connect to the model service or proxy"
	}

	// Both norma and the Gemini adapter format non-200 responses as
	// "<provider>: status <code>: <body>". Never pass through the body.
	provider, detail, _ := strings.Cut(err.Error(), ": ")
	switch provider {
	case "openai", "openai-responses", "anthropic", "gemini":
		if status, ok := strings.CutPrefix(detail, "status "); ok {
			number, _, found := strings.Cut(status, ":")
			if code, e := strconv.Atoi(number); found && e == nil && code >= 100 && code <= 599 {
				return "http", strings.TrimSpace("HTTP " + strconv.Itoa(code) + " " + http.StatusText(code))
			}
		}
		if strings.HasPrefix(detail, "empty response") {
			return "empty_response", "The model returned no text"
		}
	}
	return "provider", "The model service returned an error"
}
