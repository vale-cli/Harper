package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The ids are Harper's own, read from `harper-cli metadata`: a derived word
// names its lemma by this number.
func TestWordID(t *testing.T) {
	for word, want := range map[string]uint64{
		"click":               12344810571304759683, // clicked
		"double":              3948598927018199299,  // doubling
		"LVM":                 11834044826291278637, // LVM's: case is folded
		"lvm":                 11834044826291278637,
		"incomprehensibility": 15004307181966648555, // longer than one fold
	} {
		if got := wordID(word); got != want {
			t.Errorf("wordID(%q) = %d, want %d", word, got, want)
		}
	}

	if wordID("don’t") != wordID("don't") {
		t.Error("a curly apostrophe should hash as a straight one")
	}
}

func TestFlags(t *testing.T) {
	var m metadata
	err := json.Unmarshal([]byte(`{
		"noun": {"is_proper": null, "is_plural": true, "is_possessive": null},
		"pronoun": {"is_possessive": true, "person": "Third", "is_singular": true},
		"verb": {"is_auxiliary": true, "verb_form": "PRETERITE | PAST_PARTICIPLE"},
		"adjective": {"degree": "Comparative"},
		"determiner": {"is_quantifier": true},
		"preposition": true, "common": true, "dialects": "BRITISH",
		"orth_info": "LOWERCASE | APOSTROPHE"
	}`), &m)
	if err != nil {
		t.Fatal(err)
	}

	want := []string{
		"noun", "plural", "pronoun", "pronposs", "thirdp", "pronsingular", "verb", "aux",
		"preterite", "pp", "adj", "comparative", "det", "detquant", "prep", "common",
		"olower", "oapos",
	}
	var bits uint64
	for _, name := range want {
		bits |= flagBit[name]
	}
	if got := m.flags(); got != bits {
		t.Errorf("flags = %b, want %b", got, bits)
	}
}

// A verb Harper records no form for is its own lemma, and a word of no
// dialect is American.
func TestFlagsDefaults(t *testing.T) {
	var m metadata
	if err := json.Unmarshal([]byte(`{"verb": {"verb_form": null}, "dialects": ""}`), &m); err != nil {
		t.Fatal(err)
	}
	want := flagBit["verb"] | flagBit["lemma"] | flagBit["us"]
	if got := m.flags(); got != want {
		t.Errorf("flags = %b, want %b", got, want)
	}
}

func TestBuckets(t *testing.T) {
	b := buckets{}
	b.add("cat", "cat=1")
	b.add("car", "car=2")
	b.add("a", "a=3")
	b.add("école", "école=4")

	got := b.literal()
	for _, want := range []string{
		`"c": {` + "\n" + ` "a": {"3": "|car=2|cat=1|"}`,
		`"a": {` + "\n" + ` "": {"1": "|a=3|"}`,
		`"~": {` + "\n" + ` "": {"6": "|école=4|"}`,
	} {
		if !strings.Contains(got, want) {
			t.Errorf("literal lacks %q in:\n%s", want, got)
		}
	}
}

func TestWordBuckets(t *testing.T) {
	var clicked metadata
	if err := json.Unmarshal([]byte(`{"derived_from": {"hash": 12344810571304759683}}`), &clicked); err != nil {
		t.Fatal(err)
	}
	words, lemmas := wordBuckets(map[string]metadata{
		"click": {}, "clicked": clicked, "Paris": {Common: true},
	})

	if got := lemmas.literal(); !strings.Contains(got, `"|clicked=click|"`) {
		t.Errorf("lemmas lack clicked=click:\n%s", got)
	}
	// A word is filed lowercase, with its spelling when that differs.
	if got := words.literal(); !strings.Contains(got, `"|paris=c000000=Paris|"`) {
		t.Errorf("words lack Paris:\n%s", got)
	}
}

func TestTaggerModule(t *testing.T) {
	path := filepath.Join(t.TempDir(), "model.json")
	model := `{
		"base": {"mapping": {"to": "PART", "a|b": "X"}},
		"patches": [
			{"from": "PART", "to": "ADP", "criteria": {"Combined": {
				"a": {"WordIs": {"relative": 0, "word": "To"}},
				"b": {"AnyWordIsTaggedWith": {"max_relative": 2, "is_tagged": "DET"}}}}},
			{"from": "NOUN", "to": "VERB", "criteria": {"SandwichTaggedWith": {
				"prev_word_tagged": "PRON", "post_word_tagged": "DET"}}}
		]
	}`
	if err := os.WriteFile(path, []byte(model), 0o600); err != nil {
		t.Fatal(err)
	}

	got, err := taggerModule(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		`"|to=PART|"`,
		`["PART", "ADP", ["C", ["W", 0, "to"], ["A", 2, "DET"]]]`,
		`["NOUN", "VERB", ["S", "PRON", "DET"]]`,
		"export {base: base, patches: patches}",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("module lacks %q in:\n%s", want, got)
		}
	}
	if strings.Contains(got, "a|b") {
		t.Error("a word holding a bucket's own marks should be left out")
	}
}

func TestTaggerModuleUnknownCriteria(t *testing.T) {
	path := filepath.Join(t.TempDir(), "model.json")
	model := `{"patches": [{"from": "A", "to": "B", "criteria": {"Novel": {}}}]}`
	if err := os.WriteFile(path, []byte(model), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := taggerModule(path); err == nil {
		t.Error("want an error for criteria the reader does not know")
	}
}
