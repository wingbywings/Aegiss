package memory

import (
	"errors"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestValidKeyAndBoundedText(t *testing.T) {
	for _, ok := range []string{"a", "arch/rule-1.v2_test"} {
		if !ValidKey(ok) {
			t.Errorf("ValidKey(%q) = false, want true", ok)
		}
	}
	for _, bad := range []string{"", "Upper", "-lead", "has space", strings.Repeat("a", 97)} {
		if ValidKey(bad) {
			t.Errorf("ValidKey(%q) = true, want false", bad)
		}
	}

	if !BoundedText("hello", 5) || BoundedText("", 5) || BoundedText("a\x00b", 10) || BoundedText("abcdef", 5) {
		t.Fatal("BoundedText validation mismatch")
	}
}

func TestContentValidate(t *testing.T) {
	ent := int64(42)
	now := time.Date(2026, 12, 18, 8, 0, 0, 123456789, time.FixedZone("UTC+8", 8*3600))
	c := Content{
		Title:      "  Cache policy  ",
		Text:       "  Use immutable keys.  ",
		Class:      "decision",
		Conditions: "  prod  ",
		Entity:     &ent,
		ValidUntil: &now,
	}
	if err := c.Validate(); err != nil {
		t.Fatalf("Validate failed: %v", err)
	}
	if c.Title != "Cache policy" || c.Text != "Use immutable keys." || c.Conditions != "prod" {
		t.Fatalf("fields were not trimmed: %+v", c)
	}
	if c.ValidUntil.Location() != time.UTC || c.ValidUntil.Nanosecond()%1000 != 0 {
		t.Fatalf("ValidUntil not normalized to UTC microseconds: %v", c.ValidUntil)
	}

	// Counterexample requires Conditions
	badCounter := Content{Title: "Bad", Text: "Avoid X", Class: "counterexample"}
	if err := badCounter.Validate(); !errors.Is(err, ErrInvalid) {
		t.Fatalf("counterexample without conditions should return ErrInvalid, got %v", err)
	}

	// Invalid class
	badClass := Content{Title: "Bad", Text: "Text", Class: "unknown"}
	if err := badClass.Validate(); !errors.Is(err, ErrInvalid) {
		t.Fatalf("invalid class should return ErrInvalid, got %v", err)
	}
}

func TestHanTermsAndChunks(t *testing.T) {
	got := HanTermsLimit("中文分词中文测试abc甲乙丙", 3)
	want := []string{"中文", "文分", "分词"}
	if !slices.Equal(got, want) {
		t.Fatalf("HanTermsLimit = %v, want %v", got, want)
	}
	if HanTermsLimit("中文", 0) != nil {
		t.Fatal("limit 0 should return nil")
	}

	c := Content{
		Title:      "T",
		Text:       strings.Repeat("x", 1250),
		Conditions: "C",
	}
	chunks := Chunks(c)
	if len(chunks) != 3 {
		t.Fatalf("expected 3 chunks, got %d", len(chunks))
	}
}
