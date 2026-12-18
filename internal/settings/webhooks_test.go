package settings

import (
	"crypto/sha256"
	"encoding/json"
	"maps"
	"strings"
	"testing"
)

func TestWebhookIsolationAndUpgrade(t *testing.T) {
	t.Setenv(webhookProject, "")
	t.Setenv(webhookToken, "")
	a, b, c := strings.Repeat("a", 32), strings.Repeat("b", 32), strings.Repeat("c", 32)
	legacy := Document{Values: Values{webhookProject: "7", webhookToken: a}}
	check := func(doc Document, want map[int64]string) {
		t.Helper()
		v, s := doc.Resolve(nil)
		got := doc.WebhookHashes(v)
		if len(s.Webhooks) != len(want) || len(got) != len(want) {
			t.Fatal("unexpected webhook count")
		}
		for project, token := range want {
			if got[project] != sha256.Sum256([]byte(token)) || !s.Webhooks[project].Set {
				t.Fatalf("incorrect token or status for %d", project)
			}
		}
		raw, err := json.Marshal(s)
		if err != nil || strings.Contains(string(raw), a) || strings.Contains(string(raw), b) || strings.Contains(string(raw), c) {
			t.Fatal("settings snapshot exposed a token")
		}
	}
	check(legacy, map[int64]string{7: a})
	if _, err := legacy.Patch(nil, Values{webhookProject: "8"}); err != ErrInvalid {
		t.Fatal("legacy field can rebind a token")
	}
	for _, edit := range []WebhookEdit{
		{Project: 0, Token: b}, {Project: 8}, {Project: 8, Revoke: true}, {Project: 8, Token: b, Revoke: true},
		{Project: 8, Token: "short"}, {Project: 8, Token: b + " "}, {Project: 8, Token: strings.Repeat("x", 8193)},
	} {
		if _, err := legacy.PatchWebhook(nil, edit); err != ErrInvalid {
			t.Fatal("accepted invalid edit")
		}
	}
	if _, err := legacy.PatchWebhook(nil, WebhookEdit{Project: 8, Token: a}); err != ErrWebhookReuse {
		t.Fatal("reused legacy token")
	}
	added, err := legacy.PatchWebhook(nil, WebhookEdit{Project: 8, Token: b})
	if err != nil {
		t.Fatal(err)
	}
	check(added, map[int64]string{7: a, 8: b})
	f := File{Dir: t.TempDir(), Instance: "webhooks"}
	if err = f.Save(added); err != nil {
		t.Fatal(err)
	}
	loaded, err := f.Load()
	if err != nil {
		t.Fatal(err)
	}
	check(loaded, map[int64]string{7: a, 8: b})
	rotated, err := loaded.PatchWebhook(nil, WebhookEdit{Project: 7, Token: c})
	if err != nil || rotated.Values[webhookToken] != "" || rotated.Values[webhookProject] != "" {
		t.Fatal("legacy token retained")
	}
	check(loaded, map[int64]string{7: a, 8: b})
	check(rotated, map[int64]string{7: c, 8: b})
	if _, err = rotated.PatchWebhook(nil, WebhookEdit{Project: 7, Token: b}); err != ErrWebhookReuse {
		t.Fatal("shared token accepted")
	}
	other, err := rotated.Patch(nil, Values{"AEGISS_EMBEDDING_DIMENSIONS": "384"})
	if err != nil || !maps.Equal(other.Webhooks, rotated.Webhooks) {
		t.Fatal("unrelated change lost webhooks")
	}
	revoked, err := other.PatchWebhook(nil, WebhookEdit{Project: 7, Revoke: true})
	if err != nil || revoked.Revision != 4 {
		t.Fatal("revoke failed")
	}
	check(revoked, map[int64]string{8: b})
	removed, err := added.PatchWebhook(nil, WebhookEdit{Project: 7, Revoke: true})
	if err != nil {
		t.Fatal(err)
	}
	check(removed, map[int64]string{8: b})
}

func TestWebhookEnvironmentScope(t *testing.T) {
	token := strings.Repeat("a", 32)
	t.Setenv(webhookProject, "5")
	t.Setenv(webhookToken, token)
	d := Document{Values: Values{}}
	v, s := d.Resolve(nil)
	if !s.Webhooks[5].Locked || !s.Webhooks[5].Set || d.WebhookHashes(v)[5] != sha256.Sum256([]byte(token)) {
		t.Fatal("environment scope lost")
	}
	if _, err := d.PatchWebhook(nil, WebhookEdit{Project: 5, Revoke: true}); err != ErrWebhookLocked {
		t.Fatal("host token editable")
	}
	if _, err := d.PatchWebhook(nil, WebhookEdit{Project: 6, Token: token}); err != ErrWebhookReuse {
		t.Fatal("host token reused")
	}
	second := strings.Repeat("b", 32)
	d, err := d.PatchWebhook(nil, WebhookEdit{Project: 6, Token: second})
	if err != nil || len(d.Values) != 0 || len(d.Webhooks) != 1 {
		t.Fatal("environment persisted or unrelated domain blocked")
	}
	t.Setenv(webhookToken, second)
	v, s = d.Resolve(nil)
	if len(d.WebhookHashes(v)) != 1 || !s.Webhooks[5].Set || s.Webhooks[6].Set {
		t.Fatal("host override enabled cross-domain token reuse")
	}
}
