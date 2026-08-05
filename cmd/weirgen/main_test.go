package main

import "strings"

import "testing"

func TestTemplatize(t *testing.T) {
	for _, tt := range []struct {
		name string
		rule *compiledRule
		text string
		want string
	}{
		{
			name: "replacement alone",
			rule: &compiledRule{replacement: "capitalise on"},
			text: "Did you mean `capitalise on`?",
			want: "Did you mean %[1]s?",
		},
		{
			// Vale hands the message the replacement first and the matched
			// text second, so the two get different indices.
			name: "replacement and match",
			rule: &compiledRule{
				replacement: "configuration",
				swaps:       [][2]string{{"config", "configuration"}},
			},
			text: "Use `configuration` instead of `config`",
			want: "Use %[1]s instead of %[2]s",
		},
		{
			// A rule naming several of its phrases collapses to one
			// placeholder: only the phrase that fired is substituted.
			name: "several matches join into one",
			rule: &compiledRule{
				replacement: "configuration",
				swaps: [][2]string{
					{"config", "configuration"},
					{"conf", "configuration"},
				},
			},
			text: "Use `configuration` instead of `config` or `conf`",
			want: "Use %[1]s instead of %[2]s",
		},
		{
			// `conf` is a prefix of `config`; replacing it first would leave
			// a stray `ig` behind.
			name: "longest phrase first",
			rule: &compiledRule{
				swaps: [][2]string{{"conf", "x"}, {"config", "x"}},
			},
			text: "about `config`",
			want: "about %[2]s",
		},
	} {
		if got := templatize(tt.text, tt.rule); got != tt.want {
			t.Errorf("%s: got %q, want %q", tt.name, got, tt.want)
		}
	}
}

// Harper exposes a directory of rules under the directory's name, and reports
// its lints under that name too. Children that fail to merge get one Vale rule
// each, named `<Group><Child>` -- a name Harper never reports, which makes
// every one of their findings look invented.
func TestMergeCombinesDegrees(t *testing.T) {
	yaml, ok := merge("ExpandConfiguration", []*compiledRule{
		{
			message:     "Use `configuration` instead of `config` or `conf`",
			replacement: "configuration",
			level:       "suggestion",
			swaps:       [][2]string{{"config", "configuration"}, {"conf", "configuration"}},
		},
		{
			message:     "Use `configurations` instead of `configs`",
			replacement: "configurations",
			level:       "suggestion",
			swaps:       [][2]string{{"configs", "configurations"}},
		},
	})

	if !ok {
		t.Fatal("children did not merge")
	}
	for _, want := range []string{"config", "configs", "%[1]s", "%[2]s"} {
		if !strings.Contains(yaml, want) {
			t.Errorf("merged rule is missing %q:\n%s", want, yaml)
		}
	}
}

func TestMergeRefusesUnrelatedRules(t *testing.T) {
	if _, ok := merge("Group", []*compiledRule{
		{message: "Did you mean `a`?", replacement: "a", level: "warning"},
		{message: "Consider rephrasing to `b`", replacement: "b", level: "warning"},
	}); ok {
		t.Error("merged two rules that say different things")
	}
}

// The gap between two words is itself a lookahead, so a `contains` test for one
// reads every pattern as already asserting what follows and closeBoundary stops
// adding the `\b` a nonword rule has to supply. That is how `threat` began
// matching inside `threaten` again.
func TestEndsWithLookaround(t *testing.T) {
	for _, tt := range []struct {
		name string
		tok  string
		want bool
	}{
		{"plain group", `(?:threat)`, false},
		{"gap inside, group last", `(?<=\b(?:will)(?!\s*\n\s*\n)\s+)(?:threat)`, false},
		{"lookahead last", `(?:better)\s+(?:of)(?=\s+(?:with)\b)`, true},
		{"negative lookahead last", `(?:more able)(?!\s+than\b)`, true},
		{"nested lookahead last", `(?:x)(?=(?!\s*\n)\s+y)`, true},
		{"escaped paren", `(?:foo\))`, false},
		{"no group", `threat`, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if got := endsWithLookaround(tt.tok); got != tt.want {
				t.Errorf("endsWithLookaround(%q) = %v, want %v", tt.tok, got, tt.want)
			}
		})
	}
}

// The two rules the boundary exists for: a pattern ending in a word gets `\b`,
// whatever assertions sit earlier in it.
func TestCloseBoundaryAddsBoundaryAfterGap(t *testing.T) {
	tok := `(?<=\b(?:will|would)(?!\s*\n\s*\n)\s+)(?:threat)`

	if got := closeBoundary(tok); got != tok+`\b` {
		t.Errorf("closeBoundary(%q) = %q, want a trailing \\b", tok, got)
	}
}
