package runstore

import (
	"database/sql"
	"errors"
	"strings"
	"sync"
	"testing"
)

func TestDomainConcurrentVersionsAndReferences(t *testing.T) {
	ctx, dsn, _ := newAegissTestDatabase(t)
	s, err := OpenAegiss(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if err = s.SetInitialPassword(ctx, []byte("fixture")); err != nil {
		t.Fatal(err)
	}
	a, err := s.CreateProject(ctx, "Domain A", "domain-a")
	if err != nil {
		t.Fatal(err)
	}
	b, err := s.CreateProject(ctx, "Domain B", "domain-b")
	if err != nil {
		t.Fatal(err)
	}
	first, err := s.CreateExploration(ctx, a.ID, nil, "", "first", 2, 0)
	if err != nil {
		t.Fatal(err)
	}
	second, err := s.CreateExploration(ctx, a.ID, nil, "", "second", 1, 0)
	if err != nil {
		t.Fatal(err)
	}
	chat, err := s.CreateConversation(ctx, &a.ID, "assistant", "chat", nil)
	if err != nil {
		t.Fatal(err)
	}
	if !s.DomainEventVisible(ctx, a.ID, first.ID, 0) || !s.DomainEventVisible(ctx, a.ID, 0, chat.ID) || s.DomainEventVisible(ctx, b.ID, first.ID, 0) || s.DomainEventVisible(ctx, b.ID, 0, chat.ID) {
		t.Fatal("event scope mismatch")
	}
	if _, err = s.SaveDomainProfile(ctx, a.ID, DomainProfile{Goal: "first"}); err != nil {
		t.Fatal(err)
	}
	if _, err = s.SaveDomainProfile(ctx, a.ID, DomainProfile{Goal: "second"}); !errors.Is(err, ErrAegissStale) {
		t.Fatal("lost profile edit", err)
	}
	profile, err := s.DomainProfile(ctx, a.ID)
	if err != nil || profile.Goal != "first" {
		t.Fatal(err, profile)
	}
	var group sync.WaitGroup
	for range 8 {
		group.Go(func() {
			if _, err := s.PublishDomainArtifact(ctx, a.ID, DomainArtifact{Task: &first.ID, Path: "report", Name: "report"}, []byte("snapshot")); err != nil {
				t.Error(err)
			}
		})
	}
	group.Wait()
	list, err := s.DomainArtifacts(ctx, a.ID, 0, "report", false, 0)
	if err != nil || len(list) != 8 {
		t.Fatal(err, list)
	}
	for n, item := range list {
		if item.Version != 8-n {
			t.Fatal("invalid version sequence")
		}
	}
	current := list[0]
	receipt, data, err := s.ReadDomainArtifact(ctx, a.ID, second.ID, current.ID, false)
	if err != nil || receipt.Referenced == nil || string(data) != "snapshot" {
		t.Fatal(err, receipt)
	}
	if _, _, err = s.ReadDomainArtifact(ctx, b.ID, 0, current.ID, true); !errors.Is(err, sql.ErrNoRows) {
		t.Fatal("foreign domain read")
	}
	if err = s.WithdrawDomainArtifact(ctx, a.ID, current.ID); err != nil {
		t.Fatal(err)
	}
	if _, _, err = s.ReadDomainArtifact(ctx, a.ID, second.ID, current.ID, false); !errors.Is(err, sql.ErrNoRows) {
		t.Fatal("withdrawn bytes read")
	}
	if list, err = s.DomainArtifacts(ctx, a.ID, second.ID, "", true, 0); err != nil || list[0].Referenced == nil || !list[0].Referenced.Equal(*receipt.Referenced) {
		t.Fatal("history lost")
	}
	if list, err = s.DomainArtifacts(ctx, a.ID, second.ID, "", false, 0); err != nil || len(list) != 7 {
		t.Fatal("withdrawn entry in catalog")
	}
	if err = s.SetExplorationStatus(ctx, second.ID, "achieved", "historical report"); err == nil || !strings.Contains(err.Error(), "verified evidence") {
		t.Fatal("historical reference accepted as proof", err)
	}
}
