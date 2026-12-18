package runtimeapi

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/wingbywings/Aegiss/internal/intercept"
	"github.com/wingbywings/Aegiss/internal/settings"
)

func TestJevInstances(t *testing.T) {
	le := &LiveEngine{jevFile: settings.File{Dir: t.TempDir(), Instance: "test"}}
	a := aegissAPI{live: le}
	mux := http.NewServeMux()
	for _, route := range []string{"POST /api/v1/approvals/jev", "POST /api/v1/approvals/jev/test", "PUT /api/v1/approvals/jev/{id}", "GET /api/v1/approvals/jev"} {
		mux.HandleFunc(route, a.jevInstances)
	}
	request := func(method, path string, d jevDraft, status int, code string) []jevSummary {
		t.Helper()
		b, err := json.Marshal(d)
		if err != nil {
			t.Fatal(err)
		}
		r := httptest.NewRequest(method, "/api/v1/approvals/jev"+path, bytes.NewReader(b))
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, r)
		var res struct {
			Items []jevSummary `json:"items"`
			Code  string       `json:"code"`
		}
		if json.Unmarshal(w.Body.Bytes(), &res) != nil || w.Code != status || res.Code != code {
			t.Fatalf("%s %s: %d %q", method, path, w.Code, res.Code)
		}
		for _, s := range []string{"key-private", "proxy-private", "api_key", "upstream-private"} {
			if strings.Contains(w.Body.String(), s) {
				t.Fatal("response leaked secrets")
			}
		}
		return res.Items
	}
	one := jevDraft{Name: "Primary", APIKey: "key-private", Proxy: "socks5://user:proxy-private@localhost:1080"}
	first := request("POST", "", one, 200, "")[0]
	if !first.HasProxy || first.ID == "" || first.Revision != 1 {
		t.Fatal(first)
	}
	request("POST", "", one, 409, "jev_duplicate")
	two := jevDraft{Name: "Backup", APIKey: "key-private-two"}
	list := request("POST", "", two, 200, "")
	if len(list) != 2 || list[1].ID == first.ID {
		t.Fatal(list)
	}
	d := jevDraft{Name: "Renamed", ID: first.ID, Revision: first.Revision}
	request("PUT", "/"+first.ID, d, 200, "")
	request("PUT", "/"+first.ID, d, 409, "jev_changed")
	d.Revision++
	saved, err := le.jevConfig(first.ID)
	if err != nil || saved.APIKey != one.APIKey || saved.Proxy != one.Proxy {
		t.Fatal("key/proxy lost", err)
	}
	d.BaseURL = "https://other.invalid"
	request("POST", "/test", d, 400, "jev_key_required_for_route")
	request("PUT", "/"+first.ID, d, 400, "jev_key_required_for_route")
	d.BaseURL = ""
	d.ClearProxy = true
	request("POST", "/test", d, 400, "jev_key_required_for_route")
	d.APIKey = "key-private-new"
	third := request("PUT", "/"+first.ID, d, 200, "")[0]
	if third.HasProxy || third.Revision != 3 {
		t.Fatal(third)
	}
	d.Revision = third.Revision
	for _, base := range []string{"http://remote.invalid", "https://user:password@remote.invalid", "https://remote.invalid/?token=bad", "https://remote.invalid:99999", "/"} {
		d.BaseURL = base
		request("POST", "/test", d, 400, "invalid_jev_url")
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/systemone" {
			http.Redirect(w, r, "/other", http.StatusTemporaryRedirect)
			return
		}
		t.Error("followed redirect")
	}))
	defer srv.Close()
	request("POST", "/test", jevDraft{Name: "Test", BaseURL: srv.URL, APIKey: "key-private"}, 502, "jev_test_failed")
	bad := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "upstream-private "+r.Header.Get("Authorization"), 401)
	}))
	defer bad.Close()
	request("POST", "/test", jevDraft{Name: "Test", BaseURL: bad.URL, APIKey: "key-private"}, 502, "jev_auth_failed")
	if list := request("GET", "", jevDraft{}, 200, ""); len(list) != 2 || list[0] != third {
		t.Fatal("test changed saved profiles")
	}
	// A missing saved profile must not fall through to the environment.
	t.Setenv("AEGISS_JEV_BASE_URL", srv.URL)
	t.Setenv("AEGISS_JEV_API_KEY", "key-private")
	if _, err := le.reviewTool(t.Context(), intercept.JudgeConfig{Jev: true, JevID: "missing"}, intercept.ReviewInput{}); err == nil || err.Error() != "unknown Jev instance" {
		t.Fatal(err)
	}
}

func TestJevEnvironmentUsesSameRoutePolicy(t *testing.T) {
	t.Setenv("AEGISS_JEV_API_KEY", "fixture")
	t.Setenv("AEGISS_JEV_BASE_URL", "http://example.invalid")
	t.Setenv("AEGISS_JEV_PROXY", "")
	le := &LiveEngine{}
	cfg := intercept.JudgeConfig{Jev: true}
	d, err := le.reviewerFor(cfg)(t.Context(), cfg, intercept.ReviewInput{})
	if err == nil || d.Phase != "local" || d.Failure != "invalid_jev_config" {
		t.Fatal(d, err)
	}
	t.Setenv("AEGISS_JEV_BASE_URL", "https://example.invalid")
	t.Setenv("AEGISS_JEV_API_KEY", "   ")
	d, err = le.reviewerFor(cfg)(t.Context(), cfg, intercept.ReviewInput{})
	if err == nil || d.Phase != "local" || d.Failure != "key_missing" {
		t.Fatal(d, err)
	}
}
