package main

import (
	"fmt"
	"os"
	"regexp"
	"slices"
	"sort"
	"strings"

	"github.com/errata-ai/harper/internal/rx"
)

// taggerModel names the tagger the generated rules read tags with.
var taggerModel string

// fellBack counts why a chain could not be compiled, for rules that then had
// to be built from their tests instead. A rule built that way only catches the
// phrases its tests happen to show, so these counts rank what closing each gap
// in the parser would be worth.
var fellBack = map[string]int{}

// debugName names a linter to explain, set by -explain.
var debugName string

// step is one call in a SequenceExpr chain.
type step struct {
	name string
	args []string
	// raw is the argument text, which is how a reference to another
	// expression is recognised.
	raw string
}

var (
	callRe = regexp.MustCompile(`(?:SequenceExpr::)?(\w+)\s*\(`)
	strRe  = regexp.MustCompile(`"((?:[^"\\]|\\.)*)"`)
)

// parseChain splits a SequenceExpr chain into its calls.
//
// Only the calls at the top of the chain. A call inside another's arguments is
// that argument, and reading the two as siblings gave the wrapped words a
// position of their own as well as the one their wrapper already holds:
// `optional(SequenceExpr::word_set(&["full", "fully"]).t_ws_h())` compiled to
// two positions both matching `full|fully`, so the rule wanted `full full` and
// never fired.
func parseChain(chain string) []step {
	var out []step

	nested := 0
	for _, loc := range callRe.FindAllStringSubmatchIndex(chain, -1) {
		if loc[0] < nested {
			continue
		}
		name := chain[loc[2]:loc[3]]

		// Arguments run to the matching close paren.
		depth, end := 0, -1
		for i := loc[1] - 1; i < len(chain); i++ {
			switch chain[i] {
			case '(':
				depth++
			case ')':
				depth--
				if depth == 0 {
					end = i
				}
			}
			if end >= 0 {
				break
			}
		}
		if end < 0 {
			continue
		}

		var args []string
		for _, s := range strRe.FindAllStringSubmatch(chain[loc[1]:end], -1) {
			args = append(args, unquote(s[1]))
		}
		out = append(out, step{name: name, args: args, raw: chain[loc[1]:end]})
		nested = end
	}

	return out
}

// tokens converts a chain into Vale sequence positions.
//
// Only the vocabulary that names words or parts of speech is handled. A step
// that asks Rust a question -- "is this token a possessive determiner" with no
// Vale equivalent -- stops the compile rather than being dropped, which would
// widen the rule silently.
// tokens converts a chain into one or more Vale sequence positions lists.
//
// Optionals and alternations produce several: a `sequence` matches a fixed
// number of positions, so "with or without this word" is two rules.
func tokens(steps []step, parts map[string]string, depth int) ([][]token, error) {
	if depth > 6 {
		return nil, fmt.Errorf("expression nests too deeply")
	}

	out := [][]token{{}}

	add := func(t ...token) {
		for i := range out {
			out[i] = append(out[i], t...)
		}
	}

	for _, s := range steps {
		switch s.name {
		// Structural: no position of its own.
		case "default", "SequenceExpr":
			continue

		// `new` is a constructor: structural when it takes no words, a word
		// set when it does -- `WordSet::new(&["am", "are", "is"])`. Treating
		// it as structural either way silently dropped the words, and the
		// chain then failed to compile at all.
		case "new":
			if len(s.args) == 0 {
				continue
			}
			if !spelledOut(s.raw) {
				return nil, fmt.Errorf("step new composes expressions")
			}
			add(token{pattern: append([]string(nil), s.args...)})
		case "t_ws", "then_whitespace", "then_optional_whitespace", "t_ows", "t_ws_h",
			"then_whitespace_or_hyphen", "whitespace":
			continue

		// A literal word, matched in any case.
		case "aco", "t_aco", "any_capitalization_of", "then_any_capitalization_of":
			if len(s.args) != 1 {
				return nil, fmt.Errorf("word step without a word")
			}
			add(token{pattern: []string{s.args[0]}})

		// A set of alternative words in one position.
		case "word_set", "then_word_set", "t_set":
			if len(s.args) == 0 {
				return nil, fmt.Errorf("empty word set")
			}
			add(token{pattern: append([]string(nil), s.args...)})

		// A run of literal words, each its own position.
		case "word_seq", "fixed_phrase", "from_phrase":
			if len(s.args) == 0 {
				return nil, fmt.Errorf("empty phrase")
			}
			for _, w := range s.args {
				for _, part := range strings.Fields(w) {
					add(token{pattern: []string{part}})
				}
			}

		case "any_word", "then_any_word", "t_any", "then_anything", "anything":
			add(token{any: true})

		// A literal word, matched exactly as written.
		case "then_exact_word", "then_fixed_phrase", "then_word_seq":
			if len(s.args) == 0 {
				return nil, fmt.Errorf("word step without a word")
			}
			for _, w := range s.args {
				for _, part := range strings.Fields(w) {
					add(token{pattern: []string{part}})
				}
			}

		// Parts of speech, which Vale names universally.
		case "then_noun":
			add(token{upos: []string{"NOUN"}})
		case "then_verb", "then_verb_lemma":
			add(token{upos: []string{"VERB"}})
		case "then_preposition":
			add(token{upos: []string{"ADP"}})
		case "then_adjective":
			add(token{upos: []string{"ADJ"}})
		case "then_adverb":
			add(token{upos: []string{"ADV"}})
		case "then_pronoun", "then_subject_pronoun", "then_object_pronoun",
			"then_third_person_singular_pronoun":
			add(token{upos: []string{"PRON"}})
		case "then_determiner", "then_quantifier":
			add(token{upos: []string{"DET"}})
		case "then_nominal", "then_plural_nominal":
			add(token{upos: []string{"NOUN"}})
		case "then_positive_adjective":
			add(token{upos: []string{"ADJ"}})
		case "then_verb_progressive_form":
			add(token{upos: []string{"VERB"}})
		case "then_punctuation":
			add(token{upos: []string{"PUNCT"}})
		case "then_optional_comma":
			out = append(cross(clone(out), [][]token{{{pattern: []string{","}}}}), out...)

		// Closed classes Harper names but a tag cannot single out. Listing the
		// words is exact where a part of speech would be too wide.
		case "then_indefinite_article":
			add(token{pattern: []string{"a", "an"}})
		case "then_possessive_determiner":
			add(token{pattern: []string{
				"my", "your", "his", "her", "its", "our", "their"}})

		// A step naming a sub-expression: compile that and splice it in.
		case "then", "with", "then_seq", "then_boxed":
			if subs, ok := inline(s, parts, depth); ok {
				out = cross(out, subs)
				continue
			}
			if subs, err := compileExpr(s.raw, parts, depth); err == nil {
				out = cross(out, subs)
				continue
			}
			// Built inline from words -- `with(FixedPhrase::from_phrase("..."))`
			// or `then(WordSet::new(&[...]))` -- rather than from a binding.
			if words := literalWords(s); spelledOut(s.raw) && len(words) > 0 {
				add(words...)
				continue
			}
			return nil, fmt.Errorf("step %s names something not in this file", s.name)

		// Optional: one branch has it, one does not.
		case "then_optional", "optional", "then_optional_whitespace_or":
			subs, ok := inline(s, parts, depth)
			if !ok {
				var err error
				if subs, err = compileExpr(s.raw, parts, depth); err != nil {
					if !spelledOut(s.raw) || len(s.args) == 0 {
						return nil, fmt.Errorf("optional step is not made of words")
					}
					subs = [][]token{{token{pattern: append([]string(nil), s.args...)}}}
				}
			}
			out = append(cross(clone(out), subs), out...)

		// Alternation over whole sub-expressions.
		case "any_of", "then_any_of", "longest_of", "then_longest_of":
			// Alternatives written inline as words collapse into one position.
			if subs, ok := inline(s, parts, depth); ok {
				out = cross(out, subs)
				continue
			}
			if subs, err := alternatives(s.raw, parts, depth); err == nil {
				out = cross(out, subs)
				continue
			}
			if spelledOut(s.raw) && len(s.args) > 0 {
				add(token{pattern: append([]string(nil), s.args...)})
				continue
			}
			return nil, fmt.Errorf("alternation is not made of words")

		default:
			return nil, fmt.Errorf("step %s has no Vale equivalent", s.name)
		}
	}

	kept := out[:0]
	for _, seq := range out {
		if len(seq) > 0 {
			kept = append(kept, seq)
		}
	}
	if len(kept) == 0 {
		return nil, fmt.Errorf("expression matched no tokens")
	}
	if len(kept) > 16 {
		return nil, fmt.Errorf("expression expands past 16 sequences")
	}

	return kept, nil
}

// spelledOut reports whether a step's argument is a word list rather than an
// expression built out of other expressions.
//
// The two are told apart by what the argument mentions, because the words read
// out of either look the same. `word_set(&["a", "b"])` is two words in one
// position; `any_of(vec![Box::new(SequenceExpr...), ...])` is two whole
// expressions, and taking its words gives one position where the rule wanted
// several -- `MoreBetter` became the single word `more|most` and fired 263
// times on text Harper says nothing about.
func spelledOut(raw string) bool {
	for _, marker := range []string{"Expr", "::new(", "vec!", "|tok"} {
		if strings.Contains(raw, marker) {
			return false
		}
	}
	return true
}

// wrapperRe matches the smart-pointer constructors Rust needs to put an
// expression in a list. They carry no matching behaviour of their own.
var wrapperRe = regexp.MustCompile(`^\s*(?:Box|Lrc|Rc|Arc)::new\s*\(`)

// unwrap strips those constructors back off, outermost first.
func unwrap(s string) string {
	for {
		m := wrapperRe.FindStringIndex(s)
		if m == nil {
			return strings.TrimSpace(s)
		}

		depth, end := 0, -1
		for i := m[1] - 1; i < len(s); i++ {
			switch s[i] {
			case '(':
				depth++
			case ')':
				if depth--; depth == 0 {
					end = i
				}
			}
			if end >= 0 {
				break
			}
		}
		if end < 0 {
			return strings.TrimSpace(s)
		}
		s = s[m[1]:end]
	}
}

// compileExpr compiles one sub-expression written out where it is used.
//
// A bare name is looked up among the file's bindings first: an alternative is
// often a binding built a few lines above, and `Box::new(most_superlative)`
// says nothing on its own.
func compileExpr(src string, parts map[string]string, depth int) ([][]token, error) {
	src = unwrap(src)

	name := strings.TrimSuffix(strings.TrimSpace(src), ".clone()")
	if body, ok := parts[name]; ok {
		src = body
	}

	return tokens(parseChain(src), parts, depth+1)
}

// listItems splits the outermost bracketed list into its top-level entries.
func listItems(raw string) []string {
	start := strings.IndexAny(raw, "[")
	if start < 0 {
		return nil
	}

	var (
		items []string
		depth int
		from  = start + 1
	)
	for i := start; i < len(raw); i++ {
		switch raw[i] {
		case '[', '(', '{':
			depth++
		case ']', ')', '}':
			if depth--; depth == 0 {
				return append(items, raw[from:i])
			}
		case ',':
			if depth == 1 {
				items = append(items, raw[from:i])
				from = i + 1
			}
		}
	}

	return nil
}

// alternatives compiles an alternation whose branches are expressions.
//
// Every branch has to compile. One that does not is a branch the rule would
// silently stop matching, and a narrower rule reported as the whole one is
// worse than falling back to the tests, which at least says what it covers.
func alternatives(raw string, parts map[string]string, depth int) ([][]token, error) {
	items := listItems(raw)
	if len(items) == 0 {
		return nil, fmt.Errorf("alternation has no branches")
	}

	var out [][]token
	for _, item := range items {
		if strings.TrimSpace(item) == "" {
			continue
		}
		subs, err := compileExpr(item, parts, depth)
		if err != nil {
			return nil, err
		}
		out = append(out, subs...)
	}

	if len(out) == 0 {
		return nil, fmt.Errorf("alternation has no branches")
	}

	return out, nil
}

// literalWords reads a step whose argument is spelled out in the source.
//
// A single string is one position; a phrase is one per word; a list of strings
// is one position accepting any of them.
func literalWords(s step) []token {
	if len(s.args) == 0 {
		return nil
	}

	if len(s.args) == 1 {
		fields := strings.Fields(s.args[0])
		out := make([]token, 0, len(fields))
		for _, w := range fields {
			out = append(out, token{pattern: []string{w}})
		}
		return out
	}

	return []token{{pattern: append([]string(nil), s.args...)}}
}

// cross appends every alternative to every branch built so far.
func cross(base, subs [][]token) [][]token {
	if len(subs) == 0 {
		return base
	}

	out := make([][]token, 0, len(base)*len(subs))
	for _, b := range base {
		for _, s := range subs {
			joined := make([]token, 0, len(b)+len(s))
			joined = append(joined, b...)
			joined = append(joined, s...)
			out = append(out, joined)
		}
	}
	return out
}

func clone(in [][]token) [][]token {
	out := make([][]token, len(in))
	for i, s := range in {
		out[i] = append([]token(nil), s...)
	}
	return out
}

// inline compiles a sub-expression the chain refers to by name.
//
// Depth is bounded: a binding that refers to itself would otherwise recurse
// until the stack gives out.
//
// Names are tried longest first, and never in map order. One binding's name is
// often a substring of another's -- `am` inside `maybe_ws_am` -- so the
// shorter name matches text that belongs to the longer one, and whichever the
// map happened to yield first decided what the rule compiled to. That made the
// output differ between two runs over identical input, which is the one thing
// a generated style cannot afford: nothing downstream can be pinned to a
// build that will not reproduce itself.
func inline(s step, parts map[string]string, depth int) ([][]token, bool) {
	if depth > 4 {
		return nil, false
	}

	names := make([]string, 0, len(parts))
	for name := range parts {
		names = append(names, name)
	}
	slices.SortFunc(names, func(a, b string) int {
		if len(a) != len(b) {
			return len(b) - len(a)
		}
		return strings.Compare(a, b)
	})

	for _, name := range names {
		if !strings.Contains(s.raw, name) {
			continue
		}
		sub, err := tokens(parseChain(parts[name]), parts, depth+1)
		if err != nil {
			return nil, false
		}
		return sub, true
	}

	return nil, false
}

// fix derives the correction from the linter's own tests.
//
// The Rust code builds its suggestion from the matched tokens, which is not
// something the chain records. The tests do state it: each gives a sentence
// before and after. Diffing them word by word yields the words the rule
// replaces and what it replaces them with, and requiring every test to agree
// is what makes the result trustworthy rather than a guess from one example.
func fix(tests []example) (from []string, to []string, err error) {
	if len(tests) == 0 {
		return nil, nil, fmt.Errorf("no tests to derive the correction from")
	}

	for _, t := range tests {
		a, b := strings.Fields(t.in), strings.Fields(t.out)

		head := 0
		for head < len(a) && head < len(b) && a[head] == b[head] {
			head++
		}
		tail := 0
		for tail < len(a)-head && tail < len(b)-head &&
			a[len(a)-1-tail] == b[len(b)-1-tail] {
			tail++
		}

		gotFrom, gotTo := trimEdges(a[head:len(a)-tail], b[head:len(b)-tail])
		if len(gotFrom) == 0 || len(gotTo) == 0 {
			return nil, nil, fmt.Errorf("a test adds or removes words")
		}

		if from == nil {
			from, to = gotFrom, gotTo
			continue
		}
		// Both halves have to agree. A linter that corrects different words in
		// different tests is making a decision in Rust that the chain does not
		// record, and pairing one test's `from` with another's `to` produces a
		// rule that rewrites correct text.
		if !sameWords(from, gotFrom) || !sameWords(to, gotTo) {
			return nil, nil, fmt.Errorf("tests disagree about the correction")
		}
	}

	return from, to, nil
}

func sameWords(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if !strings.EqualFold(a[i], b[i]) {
			return false
		}
	}
	return true
}

// dropped counts rules and swaps thrown away for firing on text the linter is
// tested not to flag.
var dropped = map[string]int{}

// firesOn reports whether a pattern matches any of the text a linter is
// asserted to leave alone.
//
// Harper's tests say as much about what a rule must not do as about what it
// must, and the port had been reading only half of them. A pattern taken from
// the words a correction changed keeps those words and loses the context that
// made them wrong: `after 22 years later` yields `years later`, which is most
// of what anyone writes about the past. Every one of these fired on the
// linter's own corrected sentence, so the linter itself already knew.
func firesOn(pattern string, clean []string) bool {
	if len(clean) == 0 {
		return false
	}

	// Vale wraps a rule in a word boundary and reads it case-insensitively;
	// the gap the generated patterns carry is there for text wrapped across
	// lines, which a test sentence never is.
	pattern = strings.ReplaceAll(pattern, rx.Gap, `[\s-]+`)

	re, err := regexp.Compile(`(?i)\b(?:` + pattern + `)\b`)
	if err != nil {
		return false
	}

	for _, s := range clean {
		if re.MatchString(s) {
			return true
		}
	}

	return false
}

// sequencePattern renders a sequence as a regexp, or reports that it cannot be
// one.
//
// Only sequences built entirely of literal words. A position that names a part
// of speech needs a tagger to decide, and guessing it matches anything would
// throw away rules that are right.
func sequencePattern(seq []token) (string, bool) {
	parts := make([]string, 0, len(seq))
	for _, t := range seq {
		if t.any || len(t.upos) > 0 || len(t.pattern) == 0 {
			return "", false
		}
		words := make([]string, 0, len(t.pattern))
		for _, w := range t.pattern {
			words = append(words, regexp.QuoteMeta(w))
		}
		parts = append(parts, `(?:`+strings.Join(words, "|")+`)`)
	}

	if len(parts) == 0 {
		return "", false
	}

	return strings.Join(parts, `[\s-]+`), true
}

// compile renders one linter as a Vale sequence rule.
func compile(l *linter) ([]string, error) {
	toks, err := tokens(parseChain(l.chain), l.parts, 0)
	if err != nil {
		fellBack[err.Error()]++
		if debugName != "" && l.name == debugName {
			fmt.Fprintf(os.Stderr, "%s: chain failed: %v\n  chain: %q\n  parts: %v\n",
				l.name, err, l.chain, l.parts)
		}
		// The chain needs Rust to resolve. The tests still say what this rule
		// corrects, so a rule covering exactly the phrases Harper demonstrates
		// is better than nothing -- narrower than the linter, and honest about
		// it, rather than a guess at the general shape.
		return fromTests(l)
	}

	from, to, err := fix(l.tests)
	if err != nil {
		// The examples do not agree on one correction, but the chain still
		// says exactly what to match. Reporting that without a fix beats a
		// swap table built from the diffs: the diff keeps the words and drops
		// the surrounding structure, so `despite it is` becomes a rule about
		// `it is` and fires on most of the language.
		//
		// Only when the chain says nothing usable is the swap table better
		// than silence.
		if out, derr := detectOnly(l, toks); derr == nil {
			return out, nil
		} else if debugName != "" && l.name == debugName {
			fmt.Fprintf(os.Stderr, "%s: detect failed: %v (toks=%d)\n", l.name, derr, len(toks))
		}
		return fromTests(l)
	}

	// A sequence rule has nothing to fill a format! variable with.
	if l.message == "" || hasHole(l.message) {
		l.message = fmt.Sprintf("Did you mean %q?", strings.Join(to, " "))
	}

	// Each branch becomes its own rule: Vale matches a fixed number of
	// positions, so an optional word is two rules rather than one.
	var out []string
	for _, seq := range toks {
		// Vale replaces everything a rule matches. The tests say which words
		// the correction stands in for, so those positions are marked and the
		// rest of the match is left alone -- without this, `have another think
		// coming` would be replaced wholesale by `thing`.
		if !markTarget(seq, from) {
			continue
		}

		// A position that also accepts the correct word would fire on text
		// that is already right: `once or twice` matches, and the rule then
		// "corrects" it to itself.
		if !excludeCorrect(seq, to) {
			continue
		}

		if pat, ok := sequencePattern(seq); ok && firesOn(pat, l.clean) {
			dropped["branch fires on text the linter leaves alone"]++
			continue
		}

		out = append(out, render(l, seq, strings.Join(to, " ")))
	}

	if len(out) == 0 {
		return fromTests(l)
	}

	return out, nil
}

// detectOnly emits rules that report the problem without offering a fix.
//
// Harper builds some corrections in Rust from the matched text, which the
// chain does not record. Flagging the phrase with Harper's own message still
// tells the writer what is wrong.
func detectOnly(l *linter, seqs [][]token) ([]string, error) {
	// A linter that builds its message in code leaves none to copy, but its
	// description says what it is for and is written for a reader.
	if hasHole(l.message) {
		l.message = l.purpose
	}
	if l.message == "" {
		l.message = l.description
	}
	if l.message == "" {
		return nil, fmt.Errorf("no tests to derive the correction from")
	}

	var out []string
	for _, seq := range seqs {
		// A rule with no fix has to earn its place by being specific. A
		// sequence of only parts of speech and any-tokens matches most of the
		// document -- `pattern: \S+` alone flags every word there is.
		if !anchored(seq) {
			continue
		}
		if pat, ok := sequencePattern(seq); ok && firesOn(pat, l.clean) {
			dropped["branch fires on text the linter leaves alone"]++
			continue
		}
		out = append(out, renderDetect(l, seq))
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("no tests to derive the correction from")
	}

	return out, nil
}

// anchored reports whether a sequence pins at least one literal word.
//
// Parts of speech and any-tokens say how much text to match, not which text.
// Without a word among them the rule describes a shape every sentence has.
func anchored(seq []token) bool {
	for _, t := range seq {
		if !t.any && len(t.upos) == 0 && len(t.pattern) > 0 {
			return true
		}
	}
	return false
}

// functionWords are the words English uses to build sentences rather than to
// carry meaning. A correction derived from a test diff that narrows to one of
// these has lost the context that made it a correction: Harper's rule is
// "arrive to <destination>", and `to` on its own is every infinitive in the
// language.
var functionWords = map[string]bool{
	"a": true, "an": true, "and": true, "are": true, "as": true, "at": true,
	"be": true, "been": true, "but": true, "by": true, "do": true, "for": true,
	"from": true, "had": true, "has": true, "have": true, "he": true,
	"her": true, "his": true, "i": true, "if": true, "in": true, "is": true,
	"it": true, "its": true, "me": true, "my": true, "no": true, "not": true,
	"of": true, "on": true, "or": true, "our": true, "out": true, "she": true,
	"so": true, "than": true, "that": true, "the": true, "their": true,
	"them": true, "then": true, "there": true, "they": true, "this": true,
	"to": true, "up": true, "us": true, "was": true, "we": true, "were": true,
	"what": true, "when": true, "which": true, "who": true, "will": true,
	"with": true, "would": true, "you": true, "your": true,
}

// fromTests builds a substitution from the linter's examples alone.
//
// Each example is a sentence before and after; the words that differ are one
// phrase and its correction. Several examples usually demonstrate several
// phrases, and together they make a swap table.
func fromTests(l *linter) ([]string, error) {
	if len(l.tests) == 0 {
		return nil, fmt.Errorf("no tests to derive the correction from")
	}

	seen := map[string][]string{}
	for _, t := range l.tests {
		from, to, ok := diff(t.in, t.out)
		if !ok {
			continue
		}

		// A phrase corrected two ways depends on context this cannot see, so
		// both are offered and the writer picks. Vale shows them as separate
		// fixes rather than applying one blindly.
		key := strings.ToLower(from)

		// A one-word difference carries no context, and the context is often
		// what made it wrong. `ThereIsAgreement` corrects `there is bugs`, and
		// the diff of its examples is just `bug` -> `bugs`: kept as a rule,
		// that flags the word everywhere it appears.
		//
		// It is safe when the word is not a word at all -- a misspelling is
		// wrong wherever it occurs, no context needed. Harper's dictionary is
		// what decides, so this uses it rather than a guess.
		if len(strings.Fields(from)) < 2 && dictionary[strings.ToLower(from)] {
			continue
		}
		if functionWords[key] {
			// See functionWords: the diff kept the word but lost the reason.
			continue
		}
		if firesOn(phrasePattern(from), l.clean) {
			dropped["swap fires on text the linter leaves alone"]++
			continue
		}
		if !slices.Contains(seen[key], to) {
			seen[key] = append(seen[key], to)
		}
	}

	// A phrase that is also somebody's correction would be rewritten back and
	// forth: `awhile` -> `a while` alongside `a while` -> `awhile`.
	corrections := map[string]bool{}
	for _, opts := range seen {
		for _, to := range opts {
			corrections[strings.ToLower(to)] = true
		}
	}
	for from := range seen {
		if corrections[from] {
			delete(seen, from)
		}
	}

	if len(seen) == 0 {
		return nil, fmt.Errorf("tests show no phrase-level correction")
	}

	swaps := make([][2]string, 0, len(seen))
	for from, opts := range seen {
		sort.Strings(opts)
		swaps = append(swaps, [2]string{from, strings.Join(opts, "|")})
	}
	sort.Slice(swaps, func(i, j int) bool { return swaps[i][0] < swaps[j][0] })

	if l.message = fillSwap(l); l.message == "" || hasHole(l.message) {
		l.message = "Did you mean %s?"
	}

	// Re-casing only makes sense when the correction is the same kind of word.
	// `B` -> `bytes` is an expansion, and copying the capital gives `Bytes`.
	match := true
	for _, s := range swaps {
		if caseShape(s[0]) != caseShape(s[1]) {
			match = false
			break
		}
	}

	return []string{renderSubstitution(l, swaps, match)}, nil
}

// caseShape describes how a phrase is cased, so a correction that changes the
// shape can be spotted.
func caseShape(s string) string {
	var upper, lower int
	for _, r := range s {
		switch {
		case r >= 'A' && r <= 'Z':
			upper++
		case r >= 'a' && r <= 'z':
			lower++
		}
	}
	switch {
	case upper == 0:
		return "lower"
	case lower == 0:
		return "upper"
	}
	return "mixed"
}

// diff returns the words that changed between two sentences.
func diff(in, out string) (string, string, bool) {
	a, b := strings.Fields(in), strings.Fields(out)

	head := 0
	for head < len(a) && head < len(b) && a[head] == b[head] {
		head++
	}
	tail := 0
	for tail < len(a)-head && tail < len(b)-head &&
		a[len(a)-1-tail] == b[len(b)-1-tail] {
		tail++
	}

	from := strings.Join(a[head:len(a)-tail], " ")
	to := strings.Join(b[head:len(b)-tail], " ")

	from, to = trimShared(from, to)
	if from == "" || to == "" {
		return "", "", false
	}

	return from, to, true
}

// trimShared drops punctuation the two sides have in common at either end.
//
// The diff is taken over whitespace-separated words, so whatever punctuation
// sat against the last one comes along with it: an example ending `addicting.`
// yields the phrase `addicting.`, which is not a phrase. As a swap key it is
// worse than useless, because Vale wraps keys in `\b(?:...)\b` and no word
// boundary follows a full stop -- sixteen rules were built this way and not one
// of them could ever fire.
//
// Only punctuation both sides share is dropped. Where the two differ it is the
// correction itself, which is the whole of what `DotInitialisms` is about.
// trimEdges is trimShared over the outermost words of a diff, for the callers
// that keep it split.
func trimEdges(from, to []string) ([]string, []string) {
	if len(from) == 0 || len(to) == 0 {
		return from, to
	}

	from = append([]string(nil), from...)
	to = append([]string(nil), to...)

	from[0], to[0] = trimShared(from[0], to[0])
	i, j := len(from)-1, len(to)-1
	from[i], to[j] = trimShared(from[i], to[j])

	if from[0] == "" || to[0] == "" || from[i] == "" || to[j] == "" {
		return nil, nil
	}

	return from, to
}

func trimShared(from, to string) (string, string) {
	punct := func(b byte) bool {
		return strings.IndexByte(`.,;:!?"'`+"`", b) >= 0
	}

	for len(from) > 0 && len(to) > 0 {
		last := len(from) - 1
		if !punct(from[last]) || from[last] != to[len(to)-1] {
			break
		}
		from, to = from[:last], to[:len(to)-1]
	}

	for len(from) > 0 && len(to) > 0 {
		if !punct(from[0]) || from[0] != to[0] {
			break
		}
		from, to = from[1:], to[1:]
	}

	return strings.TrimSpace(from), strings.TrimSpace(to)
}

// markTarget flags the positions holding the words the correction replaces.
//
// A position matches when it accepts that word literally. A part-of-speech
// position cannot be checked this way, so a correction landing on one is
// refused rather than guessed at.
func markTarget(toks []token, from []string) bool {
	for i := 0; i+len(from) <= len(toks); i++ {
		ok := true
		for j, w := range from {
			if !accepts(toks[i+j], w) {
				ok = false
				break
			}
		}
		if !ok {
			continue
		}
		for j := range from {
			toks[i+j].target = true
		}
		return true
	}
	return false
}

// excludeCorrect drops the already-correct wording from the targeted
// positions. It reports false if that leaves a position matching nothing.
func excludeCorrect(toks []token, to []string) bool {
	correct := map[string]bool{}
	for _, w := range to {
		correct[strings.ToLower(w)] = true
	}

	for i := range toks {
		if !toks[i].target || len(toks[i].pattern) == 0 {
			continue
		}

		kept := make([]string, 0, len(toks[i].pattern))
		for _, p := range toks[i].pattern {
			if !correct[strings.ToLower(p)] {
				kept = append(kept, p)
			}
		}
		if len(kept) == 0 {
			return false
		}
		toks[i].pattern = kept
	}

	return true
}

func accepts(t token, word string) bool {
	for _, p := range t.pattern {
		if strings.EqualFold(p, word) {
			return true
		}
	}
	return false
}
