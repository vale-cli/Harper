package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/errata-ai/harper/internal/rx"
)

// writeLint lays out the two directories Harper keeps its tables in.
func writeLint(t *testing.T, files map[string]string) string {
	t.Helper()
	root := t.TempDir()
	dir := filepath.Join(root, "src", "linting")
	for name, body := range files {
		path := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func TestClosedCompounds(t *testing.T) {
	dir := writeLint(t, map[string]string{"closed_compounds.rs": `
        // "Skipped" => (&["not a row"][..], "comment"),
        "Backplane" => (&["back plane", "back-plane"][..], "backplane"),
        "Anybody"   => (&["any body"][..], "anybody"),

#[cfg(test)]
mod tests {
        "InATest" => (&["in a test"][..], "inatest"),
}
`})

	rules, err := closedCompounds(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(rules) != 2 {
		t.Fatalf("got %d rules, want 2: a comment and a test are not rows", len(rules))
	}
	r := rules[0]
	if r.name != "Backplane" || len(r.swaps) != 2 || r.swaps[1] != [2]string{"back-plane", "backplane"} {
		t.Errorf("unexpected rule %+v", r)
	}
	if !strings.Contains(r.message, "`backplane`") {
		t.Errorf("message %q does not name the compound", r.message)
	}
}

func TestInitialisms(t *testing.T) {
	dir := writeLint(t, map[string]string{"initialisms.rs": `
        "ByTheWay" => ("btw", &["By the way"]),
        "InMyOpinion" => ("imo", &["in my opinion", "In My Humble Opinion"]),
`})

	rules, err := initialisms(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(rules) != 2 {
		t.Fatalf("got %d rules, want 2", len(rules))
	}
	// Harper lowers the expansion; several are offered together.
	if got := rules[1].swaps[0]; got != [2]string{"imo", "in my opinion|in my humble opinion"} {
		t.Errorf("swap = %q", got)
	}
}

func TestPhraseSets(t *testing.T) {
	dir := writeLint(t, map[string]string{"phrase_set_corrections/mod.rs": `
#[cfg(test)]
mod tests;

    add_1_to_1_mappings!(group, {
        "Ado" => (
            &[("further adieu", "further ado"), ("much adieu", "much ado")],
            "Don't confuse the French/German adieu.",
            "Corrects adieu to ado."
        ),
    });

    add_many_to_many_mappings!(group, {
        "ChangeTack" => (
            &[
                (&["change tact", "change tacks"], &["change tack"]),
                (&["changed tact"], &["changed tack", "changed course"]),
            ],
            "A change in direction is a change of tack.",
            "Corrects tact."
        ),
    });
`})

	rules, err := phraseSets(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(rules) != 2 {
		t.Fatalf("got %d rules, want 2: %+v", len(rules), rules)
	}

	ado, tack := rules[0], rules[1]
	if ado.name != "Ado" || len(ado.swaps) != 2 || ado.swaps[0] != [2]string{"further adieu", "further ado"} {
		t.Errorf("one-to-one rule read as %+v", ado)
	}
	if ado.message != "Don't confuse the French/German adieu." {
		t.Errorf("message = %q", ado.message)
	}
	want := [][2]string{
		{"change tact", "change tack"},
		{"change tacks", "change tack"},
		{"changed tact", "changed tack|changed course"},
	}
	if len(tack.swaps) != len(want) {
		t.Fatalf("many-to-many swaps = %q", tack.swaps)
	}
	for i, w := range want {
		if tack.swaps[i] != w {
			t.Errorf("swap %d = %q, want %q", i, tack.swaps[i], w)
		}
	}
}

func TestProperNouns(t *testing.T) {
	dir := writeLint(t, map[string]string{"../../proper_noun_rules.json": `{
		"Zebra": {"canonical": ["Zebra Technologies"], "description": "Zebra."},
		"Azure": {"canonical": ["Microsoft Azure", "Azure DevOps"], "description": "Azure names."}
	}`})

	rules, err := properNouns(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(rules) != 2 || rules[0].name != "Azure" {
		t.Fatalf("rules are not sorted by name: %+v", rules)
	}
	// A canonical spelling maps to itself: Vale reports only a difference.
	if got := rules[0].swaps[1]; got != [2]string{"Azure DevOps", "Azure DevOps"} {
		t.Errorf("swap = %q", got)
	}
}

func TestEmptyTableIsAnError(t *testing.T) {
	dir := writeLint(t, map[string]string{"closed_compounds.rs": "// nothing here\n"})
	if _, err := closedCompounds(dir); err == nil {
		t.Error("want an error when a table yields no rows")
	}
}

func TestPattern(t *testing.T) {
	tail := `(?!['\x{2019}]s\b|-\w)`
	for _, tt := range []struct {
		phrase string
		bare   bool
		want   string
	}{
		{"any body", false, "any" + rx.Gap + "body" + tail},
		// A nonword rule gets no boundaries from Vale, so they are written.
		{"any body", true, `\bany` + rx.Gap + `body\b` + tail},
		{"a.k.a.", true, `\ba\.k\.a\.`},
	} {
		if got := pattern(tt.phrase, tt.bare); got != tt.want {
			t.Errorf("pattern(%q, %v) = %q, want %q", tt.phrase, tt.bare, got, tt.want)
		}
	}
}

func TestNonword(t *testing.T) {
	if nonword([][2]string{{"any body", "anybody"}}) {
		t.Error("a phrase of words is not nonword")
	}
	if !nonword([][2]string{{"any body", "anybody"}, {"e.g.", "for example"}}) {
		t.Error("a phrase ending in a period is nonword")
	}
}

func TestMergeSwaps(t *testing.T) {
	got := mergeSwaps([][2]string{
		{"use to", "used to"},
		{"Use To", "be used to"},
		{"use to", "used to"},
		{"other", "another"},
	})
	want := [][2]string{{"use to", "used to|be used to"}, {"other", "another"}}
	if len(got) != len(want) || got[0] != want[0] || got[1] != want[1] {
		t.Errorf("mergeSwaps = %q, want %q", got, want)
	}
}

func TestRender(t *testing.T) {
	got := render(rule{
		name: "Sample", source: "phrase set", message: `Say "ado".`,
		description: "Line one\nline two.", matchCase: true,
		swaps: [][2]string{{"much adieu", "much ado"}},
	})
	for _, want := range []string{
		"# Generated from Harper's Sample phrase set. Do not edit by hand.\n",
		"# Line one line two.\n",
		"extends: substitution\n",
		`message: "Say \"ado\"."` + "\n",
		"matchcase: true\n",
		`: "much ado"` + "\n",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("rule lacks %q in:\n%s", want, got)
		}
	}
	if strings.Contains(got, "nonword") {
		t.Error("a phrase of words needs no nonword")
	}
}

func TestUnquote(t *testing.T) {
	if got := unquote(`a \"b\" c\\d \'e\'`); got != `a "b" c\d 'e'` {
		t.Errorf("unquote = %q", got)
	}
}
