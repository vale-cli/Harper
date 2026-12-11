package main

import (
	"strings"
	"testing"

	"github.com/errata-ai/harper/internal/weir"
)

func parseRule(t *testing.T, src string) *weir.Rule {
	t.Helper()
	r, err := weir.Parse(strings.NewReader(src), "Sample")
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func TestRenderScript(t *testing.T) {
	r := parseRule(t, `
expr noun [bug, case]
expr main <(there [NOUN, @noun, (well-known PROG)]), there>
let message "Did you mean `+"`their`"+`?"
let description "Corrects there."
let kind "Grammar"
let becomes "their"
`)

	got, err := renderScript("Sample", r)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"extends: script\n",
		"level: warning\n",
		`h := import("Harper/lib/harper")`,
		// A reference is inlined, an all-word alternation is one set, and a
		// hyphenated literal is the three tokens Harper reads.
		`x := h.ready(["within", [["seq", [["all", [W, ["like", "t", "there"]]], S, ["longest", [["in", "pos", ["NOUN"]], ` +
			`["all", [W, ["among", "t", ["bug", "case"]]]], ["seq", [["seq", [["all", [W, ["like", "t", "well"]]], ` +
			`["all", [["is", "k", "p"], ["in", "t", ["-"]]]], ["all", [W, ["like", "t", "known"]]]]], S, ` +
			`["has", "f", 8448]]]]]]], ["all", [W, ["like", "t", "there"]]]]])`,
		`opts := {sentences: false}`,
		`fix: h.match_case("their", m.text)`,
		"script: |\n  matches := h.lint(scope, x, opts, found)\n",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("script lacks %q in:\n%s", want, got)
		}
	}
}

// `Exact` keeps the replacement as written, and `Sentence` widens the unit.
func TestRenderScriptExactSentence(t *testing.T) {
	r := parseRule(t, `
expr main (a !b *)
let message "m"
let description "d"
let kind "Typo"
let becomes "A B"
let strategy "Exact"
let scope "Sentence"
`)

	got, err := renderScript("Sample", r)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"level: error\n",
		`x := h.ready(["seq", [["all", [W, ["like", "t", "a"]]], S, ["not", ["all", [W, ["like", "t", "b"]]]], S, ["any"]]])`,
		`opts := {sentences: true}`,
		`fix: "A B"} }`,
	} {
		if !strings.Contains(got, want) {
			t.Errorf("script lacks %q in:\n%s", want, got)
		}
	}
}

func TestRenderScriptErrors(t *testing.T) {
	for name, src := range map[string]string{
		"no replacement":   "expr main (a b)\nlet message \"m\"\n",
		"unknown ref":      "expr main (a @missing)\nlet becomes \"x\"\n",
		"no main":          "expr other (a b)\nlet becomes \"x\"\n",
		"self-referential": "expr main (a @main)\nlet becomes \"x\"\n",
	} {
		r, err := weir.Parse(strings.NewReader(src), "Sample")
		if err != nil {
			continue // the parser may refuse it first, which is as good
		}
		if _, err = renderScript("Sample", r); err == nil {
			t.Errorf("%s: want an error", name)
		}
	}
}

// A rule with several replacements offers each, in Harper's order.
func TestRenderScriptOffersEachReplacement(t *testing.T) {
	r := parseRule(t, `
expr main (a !b)
let message "m"
let description "d"
let kind "Typo"
let becomes ["one", "two"]
`)

	got, err := renderScript("Sample", r)
	if err != nil {
		t.Fatal(err)
	}
	want := `fix: [h.match_case("one", m.text), h.match_case("two", m.text)]} }`
	if !strings.Contains(got, want) {
		t.Errorf("script lacks %q in:\n%s", want, got)
	}
}
