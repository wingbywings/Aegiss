package runtimeapi

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	db "github.com/wingbywings/Aegiss/db/runstore"
)

func TestExtensionHTTP(t *testing.T) {
	ctx, s := openRuntimeTestStore(t)
	if err := s.SetInitialPassword(ctx, []byte("fixture")); err != nil {
		t.Fatal(err)
	}
	p, err := s.CreateProject(ctx, "isolated", "isolated")
	if err != nil {
		t.Fatal(err)
	}
	a := &aegissAPI{store: s, live: &LiveEngine{extensionWake: make(chan struct{}, 1)}}
	mux := http.NewServeMux()
	a.registerExtensions(mux)
	root := "/api/v1/projects/" + itoa(p.ID) + "/extensions"
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, httptest.NewRequest("GET", root, nil))
	if w.Code != 401 {
		t.Fatal(w.Code)
	}
	w = httptest.NewRecorder()
	req := httptest.NewRequest("POST", root, strings.NewReader(`{"name":"local","topic":"changes.v1"}`))
	req.Header.Set("Content-Type", "application/json")
	req.SetPathValue("project", itoa(p.ID))
	a.extensions(w, req)
	var created struct {
		Extension db.DomainExtension
		Token     string
	}
	if err = json.Unmarshal(w.Body.Bytes(), &created); err != nil || created.Token == "" {
		t.Fatal(w.Code, err)
	}
	id := created.Extension.ID
	w = httptest.NewRecorder()
	req = httptest.NewRequest("GET", root, nil)
	req.SetPathValue("project", itoa(p.ID))
	a.extensions(w, req)
	if w.Code != 200 || strings.Contains(w.Body.String(), created.Token) {
		t.Fatal("secret in catalog or bad status")
	}
	now := time.Now().UTC()
	input := db.ExtensionEnvelope{Schema: 1, Topic: "changes.v1", EventID: "event-1", ObservedAt: now, ExpiresAt: now.Add(time.Minute), Payload: json.RawMessage(`{"value":1}`)}
	send := func(token string, want int) {
		raw, _ := json.Marshal(input)
		req := httptest.NewRequest("POST", "/api/v1/extensions/"+itoa(id)+"/events", bytes.NewReader(raw))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+token)
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, req)
		if w.Code != want {
			t.Fatalf("expected %d got %d %s", want, w.Code, w.Body.String())
		}
	}
	send("", 401)
	send(created.Token, 202)
	send(created.Token, 200)
	if len(a.live.extensionWake) != 1 {
		t.Fatal("event wakeup lost")
	}
	input.Payload = json.RawMessage(`{"value":2}`)
	send(created.Token, 409)
	input.Topic = "other"
	send(created.Token, 422)
	input.Topic = "changes.v1"
	e, token, err := s.ChangeExtension(ctx, p.ID, id, 1, true)
	if err != nil {
		t.Fatal(err)
	}
	input.EventID = "event-2"
	send(created.Token, 401)
	send(token, 202)
	if _, _, err = s.ChangeExtension(ctx, p.ID, id, e.Revision, false); err != nil {
		t.Fatal(err)
	}
	send(token, 401)
}

func TestExtensionDeleteHTTP(t *testing.T) {
	ctx, s := openRuntimeTestStore(t)
	if err := s.SetInitialPassword(ctx, []byte("fixture")); err != nil {
		t.Fatal(err)
	}
	digest := sha256.Sum256([]byte("fixture"))
	if err := s.SaveSession(ctx, digest[:], time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	p, err := s.CreateProject(ctx, "del", "del")
	if err != nil {
		t.Fatal(err)
	}
	ext, token, err := s.CreateExtension(ctx, p.ID, "to-delete", "bridge.v1")
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()

	a := &aegissAPI{store: s, live: &LiveEngine{extensionWake: make(chan struct{}, 1)}}
	mux := http.NewServeMux()
	a.registerExtensions(mux)
	root := "/api/v1/projects/" + itoa(p.ID) + "/extensions"
	itemPath := root + "/" + itoa(ext.ID)

	doDelete := func(auth bool, ifMatch string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodDelete, itemPath, nil)
		if auth {
			req.AddCookie(&http.Cookie{Name: aegissSessionCookie, Value: "fixture"})
		}
		if ifMatch != "" {
			req.Header.Set("If-Match", ifMatch)
		}
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, req)
		return w
	}

	if w := doDelete(false, `"1"`); w.Code != 401 {
		t.Fatalf("unauth delete: got %d %s", w.Code, w.Body.String())
	}
	if w := doDelete(true, ""); w.Code != 428 {
		t.Fatalf("missing if-match: got %d %s", w.Code, w.Body.String())
	}
	if w := doDelete(true, `"2"`); w.Code != 409 || !strings.Contains(w.Body.String(), "extension_conflict") {
		t.Fatalf("stale if-match: got %d %s", w.Code, w.Body.String())
	}
	other, err := s.CreateProject(ctx, "other-proj", "other-proj")
	if err != nil {
		t.Fatal(err)
	}
	eventsPath := itemPath + "/events?limit=20"
	unauthEvents := httptest.NewRequest(http.MethodGet, eventsPath, nil)
	unauthEventsW := httptest.NewRecorder()
	mux.ServeHTTP(unauthEventsW, unauthEvents)
	if unauthEventsW.Code != 401 {
		t.Fatalf("unauth list events: got %d %s", unauthEventsW.Code, unauthEventsW.Body.String())
	}

	seedRaw, _ := json.Marshal(db.ExtensionEnvelope{
		Schema:     1,
		Topic:      ext.Topic,
		EventID:    "ev-seed",
		ObservedAt: now,
		ExpiresAt:  now.Add(time.Minute),
		Payload:    json.RawMessage(`{"ok":true}`),
	})
	seedReq := httptest.NewRequest(http.MethodPost, "/api/v1/extensions/"+itoa(ext.ID)+"/events", bytes.NewReader(seedRaw))
	seedReq.Header.Set("Content-Type", "application/json")
	seedReq.Header.Set("Authorization", "Bearer "+token)
	seedW := httptest.NewRecorder()
	mux.ServeHTTP(seedW, seedReq)
	if seedW.Code != 202 {
		t.Fatalf("seed event: got %d %s", seedW.Code, seedW.Body.String())
	}

	listEvents := httptest.NewRequest(http.MethodGet, eventsPath, nil)
	listEvents.AddCookie(&http.Cookie{Name: aegissSessionCookie, Value: "fixture"})
	listEventsW := httptest.NewRecorder()
	mux.ServeHTTP(listEventsW, listEvents)
	if listEventsW.Code != 200 || !strings.Contains(listEventsW.Body.String(), "ev-seed") {
		t.Fatalf("list events: got %d %s", listEventsW.Code, listEventsW.Body.String())
	}

	wrongProjEvents := httptest.NewRequest(http.MethodGet, "/api/v1/projects/"+itoa(other.ID)+"/extensions/"+itoa(ext.ID)+"/events", nil)
	wrongProjEvents.AddCookie(&http.Cookie{Name: aegissSessionCookie, Value: "fixture"})
	wrongProjEventsW := httptest.NewRecorder()
	mux.ServeHTTP(wrongProjEventsW, wrongProjEvents)
	if wrongProjEventsW.Code != 404 {
		t.Fatalf("wrong project list events: got %d %s", wrongProjEventsW.Code, wrongProjEventsW.Body.String())
	}

	if w := doDelete(true, `"1"`); w.Code != 204 {
		t.Fatalf("delete success: got %d %s", w.Code, w.Body.String())
	}

	deletedEvents := httptest.NewRequest(http.MethodGet, eventsPath, nil)
	deletedEvents.AddCookie(&http.Cookie{Name: aegissSessionCookie, Value: "fixture"})
	deletedEventsW := httptest.NewRecorder()
	mux.ServeHTTP(deletedEventsW, deletedEvents)
	if deletedEventsW.Code != 404 {
		t.Fatalf("deleted extension list events: got %d %s", deletedEventsW.Code, deletedEventsW.Body.String())
	}

	req := httptest.NewRequest(http.MethodGet, root, nil)
	req.AddCookie(&http.Cookie{Name: aegissSessionCookie, Value: "fixture"})
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, req)
	if w.Code != 200 || strings.Contains(w.Body.String(), "to-delete") {
		t.Fatalf("expected deleted extension absent from GET: %d %s", w.Code, w.Body.String())
	}

	evRaw, _ := json.Marshal(db.ExtensionEnvelope{
		Schema:     1,
		Topic:      ext.Topic,
		EventID:    "ev-2",
		ObservedAt: now,
		ExpiresAt:  now.Add(time.Minute),
		Payload:    json.RawMessage("{}"),
	})
	evReq := httptest.NewRequest(http.MethodPost, "/api/v1/extensions/"+itoa(ext.ID)+"/events", bytes.NewReader(evRaw))
	evReq.Header.Set("Content-Type", "application/json")
	evReq.Header.Set("Authorization", "Bearer "+token)
	evW := httptest.NewRecorder()
	mux.ServeHTTP(evW, evReq)
	if evW.Code != 401 {
		t.Fatalf("deleted token should be rejected: got %d %s", evW.Code, evW.Body.String())
	}
	if w := doDelete(true, `"1"`); w.Code != 404 {
		t.Fatalf("repeated delete: got %d %s", w.Code, w.Body.String())
	}
}
