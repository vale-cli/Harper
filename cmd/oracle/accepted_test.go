package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestLoadAccepted(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "accepted.tsv")
	body := "# a comment\n\n" +
		"Harper.ItsPossessive\tFYI, USL is changing it's tack.\tours is right\n" +
		"Harper.Everyday\tSome example.\twhy it stays\n"
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}

	got, err := loadAccepted(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 {
		t.Fatalf("got %d entries, want 2", len(got))
	}
	if why := got[acceptKey{"Harper.ItsPossessive", "FYI, USL is changing it's tack."}]; why != "ours is right" {
		t.Errorf("reason = %q, want %q", why, "ours is right")
	}
}

// A port with nothing to declare should not have to carry an empty file.
func TestLoadAcceptedMissingFileIsNotAnError(t *testing.T) {
	got, err := loadAccepted(filepath.Join(t.TempDir(), "absent.tsv"))
	if err != nil {
		t.Fatalf("a missing file must not be an error: %v", err)
	}
	if len(got) != 0 {
		t.Errorf("got %d entries, want none", len(got))
	}
}

// A malformed entry has to be loud: silently dropping one would let a finding
// the port never explained pass the gate as though it had.
func TestLoadAcceptedRejectsShortLines(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "accepted.tsv")
	if err := os.WriteFile(path, []byte("Harper.Everyday\tno reason given\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	if _, err := loadAccepted(path); err == nil {
		t.Error("an entry without a reason must be an error")
	}
}

func TestExampleAt(t *testing.T) {
	src := []string{"first", "  second  ", "third"}

	for _, tt := range []struct {
		line int
		want string
	}{
		{1, "first"},
		{2, "second"},
		{3, "third"},
		{0, ""},
		{4, ""},
	} {
		if got := exampleAt(src, tt.line); got != tt.want {
			t.Errorf("exampleAt(%d) = %q, want %q", tt.line, got, tt.want)
		}
	}
}
