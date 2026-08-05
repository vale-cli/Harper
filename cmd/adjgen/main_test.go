package main

import (
	"os"
	"testing"
)

// The dictionary gives a word every tag it can take on one line, so a loader
// that reads only the first one sees `clearer` as a noun and never as a
// comparative. That is how this rule first shipped empty.
func TestLoadKeepsEveryTag(t *testing.T) {
	path := t.TempDir() + "/d.dict"
	write(t, path, "clearer\tNN\tJJR\nclear\tNN\tVB\tJJ\n")

	tags, err := load(path)
	if err != nil {
		t.Fatal(err)
	}

	if got := len(tags["clearer"]); got != 2 {
		t.Errorf("clearer: got %d tags, want 2 (%v)", got, tags["clearer"])
	}
	if got := len(tags["clear"]); got != 3 {
		t.Errorf("clear: got %d tags, want 3 (%v)", got, tags["clear"])
	}
}

func TestStem(t *testing.T) {
	tags := map[string][]string{
		"clear": {"JJ"},
		"able":  {"JJ"},
		"achy":  {"JJ"},
		"big":   {"JJ"},
		"run":   {"VB"},
	}

	for _, tt := range []struct {
		word, tag, want string
	}{
		{"clearer", "JJR", "clear"},
		{"clearest", "JJS", "clear"},
		{"abler", "JJR", "able"},  // the silent e comes back
		{"achier", "JJR", "achy"}, // the i was a y
		{"biggest", "JJS", "big"}, // the consonant was doubled
		{"runner", "JJR", ""},     // stems to a verb, not an adjective
		{"worse", "JJR", ""},      // irregular: nothing to strip
		{"clearer", "JJS", ""},    // wrong suffix for the tag
	} {
		got, ok := stem(tt.word, tt.tag, tags)
		if tt.want == "" {
			if ok {
				t.Errorf("stem(%q, %q) = %q, want no match", tt.word, tt.tag, got)
			}
			continue
		}
		if !ok || got != tt.want {
			t.Errorf("stem(%q, %q) = %q, %v; want %q", tt.word, tt.tag, got, ok, tt.want)
		}
	}
}

func TestInflectionsPairsBothDegrees(t *testing.T) {
	got := inflections(map[string][]string{
		"clear":    {"JJ"},
		"clearer":  {"JJR"},
		"clearest": {"JJS"},
	})

	if want := ([2]string{"clearer", "clearest"}); got["clear"] != want {
		t.Errorf("clear: got %v, want %v", got["clear"], want)
	}
}

// write is a small helper so the tests read as tables rather than as I/O.
func write(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}
