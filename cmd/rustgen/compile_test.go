package main

import (
	"strings"
	"testing"
)

// A wrapped expression holds its own words. Reading the calls inside another
// call's arguments as siblings gave those words a second position of their
// own, so FleshOutVsFullFledged wanted `full full ... out out` and no document
// has ever contained that.
func TestParseChainSkipsNestedCalls(t *testing.T) {
	chain := `SequenceExpr::optional(SequenceExpr::word_set(&["full", "fully"]).t_ws_h())` +
		`.then_word_set(&["fledged", "fleshed"])` +
		`.then_optional(SequenceExpr::default().t_ws_h().t_aco("out"))`

	var names []string
	for _, s := range parseChain(chain) {
		names = append(names, s.name)
	}

	want := []string{"optional", "then_word_set", "then_optional"}
	if strings.Join(names, ",") != strings.Join(want, ",") {
		t.Fatalf("parsed %v, want %v", names, want)
	}

	seqs, err := tokens(parseChain(chain), map[string]string{}, 0)
	if err != nil {
		t.Fatalf("chain would not compile: %v", err)
	}
	for _, seq := range seqs {
		if len(seq) > 3 {
			t.Fatalf("branch has %d positions, want at most 3: %+v", len(seq), seq)
		}
	}
}

// An alternation between expressions is not a word list. Taking the words out
// of one collapses every branch into a single position: MoreBetter became the
// bare word `more|most` and reported 263 findings Harper does not make.
func TestAlternationOverExpressionsIsNotAWordList(t *testing.T) {
	chain := `SequenceExpr::any_of(vec![
		Box::new(SequenceExpr::default().t_aco("more").t_ws().then_comparative_adjective()),
		Box::new(SequenceExpr::default().t_aco("most").t_ws().then_superlative_adjective()),
	])`

	if _, err := tokens(parseChain(chain), map[string]string{}, 0); err == nil {
		t.Fatal("compiled an alternation whose branches Vale cannot express")
	}
}

// A single-branch alternation wrapping a word set is a word set, and has to
// keep compiling: ThePointFor is written that way.
func TestAlternationOverWordSetCompiles(t *testing.T) {
	chain := `SequenceExpr::any_of(vec![Box::new(WordSet::new(&["is", "was"]))])` +
		`.t_ws().t_aco("the")`

	seqs, err := tokens(parseChain(chain), map[string]string{}, 0)
	if err != nil {
		t.Fatalf("would not compile: %v", err)
	}
	if len(seqs) != 1 || len(seqs[0]) != 2 {
		t.Fatalf("got %+v, want one branch of two positions", seqs)
	}
	if got := seqs[0][0].pattern; len(got) != 2 || got[0] != "is" {
		t.Fatalf("first position is %v, want the word set", got)
	}
}

// A phrase taken from the words a correction changed keeps those words and
// loses the context that made them wrong. AfterLater corrects `after 22 years
// later`, and the diff of its examples is `years later` -- which is most of
// what anyone writes about the past, and which its own corrected sentence
// contains.
func TestSwapFiringOnACleanExampleIsDropped(t *testing.T) {
	l := &linter{
		name: "AfterLater",
		tests: []example{
			{"Completed the campaign after 22 years later.",
				"Completed the campaign after 22 years."},
			{"This buyer contacted me after almost 2 years later.",
				"This buyer contacted me almost 2 years later."},
		},
	}
	l.clean = []string{
		"Completed the campaign after 22 years.",
		"This buyer contacted me almost 2 years later.",
	}

	if _, err := fromTests(l); err == nil {
		t.Fatal("kept a swap that rewrites the linter's own corrected sentence")
	}
}

// The check only applies to sequences made of literal words. A position naming
// a part of speech needs a tagger to decide, and assuming it matches anything
// would throw away rules that are right.
func TestSequencePatternNeedsLiteralPositions(t *testing.T) {
	if _, ok := sequencePattern([]token{
		{pattern: []string{"full", "fully"}},
		{upos: []string{"VERB"}},
	}); ok {
		t.Fatal("rendered a tagged position as a regexp")
	}

	got, ok := sequencePattern([]token{
		{pattern: []string{"full"}},
		{pattern: []string{"fledged"}},
	})
	if !ok {
		t.Fatal("would not render a literal sequence")
	}
	if !firesOn(got, []string{"Run a full-fledged ubuntu in termux."}) {
		t.Fatalf("%q did not match the hyphenated form Vale splits", got)
	}
}

// The diff is taken over whitespace-separated words, so punctuation rides
// along on the last one. As a swap key it is dead: Vale wraps keys in
// `\b(?:...)\b`, and no word boundary follows a full stop.
func TestDiffDropsSharedPunctuation(t *testing.T) {
	from, to, ok := diff("This game is addicting.", "This game is addictive.")
	if !ok {
		t.Fatal("no difference found")
	}
	if from != "addicting" || to != "addictive" {
		t.Fatalf("got %q -> %q, want the words alone", from, to)
	}
}

// Only punctuation both sides share. Where the two differ it is the correction
// itself, which is the whole of what DotInitialisms is for.
func TestDiffKeepsPunctuationThatChanged(t *testing.T) {
	from, to, ok := diff("I live in the US.", "I live in the U.S.")
	if !ok {
		t.Fatal("no difference found")
	}
	if from != "US" || to != "U.S" {
		t.Fatalf("got %q -> %q, want the dots that differ kept", from, to)
	}
}

// One binding's name is often a substring of another's. Iterating the map to
// find a match picked whichever the runtime yielded first, so two runs over
// identical input could compile a rule two different ways -- or compile it in
// one run and skip it in the next. `AskNoPreposition` appeared in four builds
// out of six.
func TestInlinePrefersTheLongestName(t *testing.T) {
	parts := map[string]string{
		"am":          `SequenceExpr::aco("wrong")`,
		"maybe_ws_am": `SequenceExpr::aco("right")`,
	}

	for i := 0; i < 50; i++ {
		got, ok := inline(step{raw: "maybe_ws_am.clone()"}, parts, 0)
		if !ok {
			t.Fatal("no binding matched")
		}
		if len(got) == 0 || len(got[0]) == 0 {
			t.Fatal("binding compiled to nothing")
		}
		if want := "right"; got[0][0].pattern[0] != want {
			t.Fatalf("chose the wrong binding: got %q, want %q", got[0][0].pattern, want)
		}
	}
}

// A format! message names Rust variables, and Vale prints a name it cannot
// fill as written: `{phrase}` reached readers that way.
func TestFillSwap(t *testing.T) {
	cases := []struct {
		name string
		l    linter
		want string
	}{
		{
			name: "the correction, by the variable the suggestion uses",
			l: linter{
				message: "`{phrase}` should be written as two words.",
				fix:     "suggestions: vec![Suggestion::replace_with_match_case(phrase.chars().collect(), x)],",
			},
			want: "%[1]s should be written as two words.",
		},
		{
			name: "the correction, by a variable derived from it",
			l: linter{
				message: "Did you mean `{replacement}`?",
				fix:     "suggestions: vec![Suggestion::replace_with_match_case(replacement_chars, y)],",
			},
			want: "Did you mean %[1]s?",
		},
		{
			name: "anything else is the text that matched",
			l: linter{
				message: "`{word}` is not a word.",
				fix:     "suggestions: vec![Suggestion::ReplaceWith(fixed)],",
			},
			want: "`%[2]s` is not a word.",
		},
		{
			name: "a correction inside a longer phrase stays unfilled",
			l: linter{
				message: "Did you mean `{verb} allowed`?",
				fix:     `suggestions: vec![Suggestion::ReplaceWith(format!("{verb} allowed"))],`,
			},
			want: "Did you mean `{verb} allowed`?",
		},
		{
			name: "no variables",
			l:    linter{message: "Use `a lot`."},
			want: "Use `a lot`.",
		},
	}

	for _, c := range cases {
		if got := fillSwap(&c.l); got != c.want {
			t.Errorf("%s: fillSwap = %q, want %q", c.name, got, c.want)
		}
	}

	if !hasHole("Did you mean `{verb} allowed`?") || hasHole("Did you mean %[1]s?") {
		t.Error("hasHole misjudged a message")
	}
}

// A rule that reports without fixing has nothing to fill a variable with,
// so it says what the linter is for instead.
func TestDetectOnlyDropsUnfillableMessage(t *testing.T) {
	l := &linter{
		name:    "AskNoPreposition",
		message: "The verb `to {verb} someone` should not be preceded by the preposition `to`.",
		purpose: "Identifies sequences like `ask to us`.",
	}
	seq := []token{{pattern: []string{"ask"}}, {pattern: []string{"to"}}, {pattern: []string{"us"}}}

	out, err := detectOnly(l, [][]token{seq})
	if err != nil {
		t.Fatalf("detectOnly: %v", err)
	}
	if len(out) != 1 || hasHole(out[0]) || !strings.Contains(out[0], "Identifies sequences") {
		t.Fatalf("detectOnly kept the variable or lost the rule:\n%v", out)
	}
}
