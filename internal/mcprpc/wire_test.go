package mcprpc

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestWriteResultAndWriteError(t *testing.T) {
	rec := httptest.NewRecorder()
	WriteResult(rec, json.RawMessage(`42`), map[string]string{"ok": "yes"})
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	var resp Response
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if resp.JSONRPC != "2.0" || string(resp.ID) != "42" || resp.Error != nil {
		t.Fatalf("unexpected response: %+v", resp)
	}

	errRec := httptest.NewRecorder()
	WriteError(errRec, http.StatusBadRequest, nil, InvalidRequest, "bad request")
	if errRec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", errRec.Code)
	}
	var errResp Response
	if err := json.Unmarshal(errRec.Body.Bytes(), &errResp); err != nil {
		t.Fatal(err)
	}
	if string(errResp.ID) != "null" || errResp.Error == nil || errResp.Error.Code != InvalidRequest {
		t.Fatalf("unexpected error response: %+v", errResp)
	}
}

func TestBearerToken(t *testing.T) {
	cases := []struct {
		header string
		want   string
	}{
		{"Bearer abc123", "abc123"},
		{"bearer   xyz  ", "xyz"},
		{"BEARER token-1", "token-1"},
		{"Basic abc123", ""},
		{"Bearer ", ""},
		{"", ""},
	}
	for _, tc := range cases {
		req := httptest.NewRequest(http.MethodPost, "/", nil)
		if tc.header != "" {
			req.Header.Set("Authorization", tc.header)
		}
		if got := BearerToken(req); got != tc.want {
			t.Errorf("BearerToken(%q) = %q, want %q", tc.header, got, tc.want)
		}
	}
}
