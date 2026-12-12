// Command weirgen compiles Harper's .weir rules into a Vale style.
//
// Rules built from literal phrases become `substitution` checks. Rules that
// need the part-of-speech tagger are reported as skipped, with the reason, so
// the gap between what Harper expresses and what this generates stays visible
// rather than silently shrinking the port.
//
// Usage:
//
//	weirgen -dir /path/to/weir_rules -out Harper
package main

import (
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/errata-ai/harper/internal/rx"
	"github.com/errata-ai/harper/internal/weir"
)

// taggerModel names the tagger the generated `sequence` rules read tags with.
//
// Rules ported from another checker are written against that checker's idea of
// a noun; naming its model has them read the same way.
var taggerModel string

// noisyVariant names members of a numbered family the port does not emit.
//
// A family splits one rule across phrase lengths, and a single length can
// invent more than it reproduces while its siblings are clean. TomorrowPossessiveModifier2
// reproduces nothing and invents one.
var noisyVariant = map[string]bool{
	"TomorrowPossessiveModifier2": true,
}

// phraseLimit caps how far an alternation may expand. A rule past this is
// better expressed as a sequence than as thousands of literal swaps.
const phraseLimit = 512

func main() {
	dir := flag.String("dir", "", "directory of .weir files (required)")
	out := flag.String("out", "generated", "directory to write generated rules to")
	dry := flag.Bool("n", false, "report what would be written, without writing")
	verbose := flag.Bool("v", false, "name each skipped rule")
	hand := flag.String("hand", "Harper",
		"directory of hand-written rules, which are never generated over")
	model := flag.String("model", "",
		"tagger model the generated `sequence` rules should read tags with")
	flag.Parse()

	taggerModel = *model

	// A rule written by hand replaces the generated one entirely: it exists
	// because the generated version was wrong.
	handWritten := map[string]bool{}
	if *hand != "" {
		matches, _ := filepath.Glob(filepath.Join(*hand, "*.yml"))
		for _, m := range matches {
			handWritten[strings.TrimSuffix(filepath.Base(m), ".yml")] = true
		}
	}

	if *dir == "" {
		fmt.Fprintln(os.Stderr, "error: -dir is required")
		os.Exit(2)
	}

	paths, err := collect(*dir)
	if err != nil {
		fatal(err)
	}

	var (
		written int
		scripts int
		skipped = map[string][]string{}
	)

	var generated []string

	emit := func(name, yaml string) {
		written++
		generated = append(generated, name+".yml")
		if *dry {
			return
		}
		if mkErr := os.MkdirAll(*out, 0o755); mkErr != nil {
			fatal(mkErr)
		}
		dest := filepath.Join(*out, name+".yml")
		if werr := os.WriteFile(dest, []byte(yaml), 0o644); werr != nil {
			fatal(werr)
		}
	}

	for _, g := range group(paths, *dir) {
		var compiled []*compiledRule
		for _, path := range g.paths {
			rule, perr := weir.ParseFile(path)
			if perr != nil {
				skipped["parse error"] = append(skipped["parse error"], filepath.Base(path))
				continue
			}

			if handWritten[rule.Name] {
				continue
			}

			c, reason := compile(rule)
			if c == nil || len(c.seqs) > 0 || startsMidWord(c) {
				// What a phrase list cannot say, the matcher can.
				name := rule.Name
				if len(g.paths) > 1 {
					name = g.name + rule.Name
				}
				yaml, serr := renderScript(name, rule)
				if serr != nil {
					if c == nil {
						reason = serr.Error()
					}
					skipped[reason] = append(skipped[reason], g.name+"/"+rule.Name)
					continue
				}
				emit(name, yaml)
				scripts++
				continue
			}
			compiled = append(compiled, c)
		}

		if len(compiled) == 0 {
			continue
		}

		// Harper exposes a directory of rules under the directory's name, so
		// the port keeps that name. Merging needs one message to cover every
		// child, which works when they differ only by the replacement.
		if merged, ok := merge(g.name, compiled); ok {
			emit(g.name, merged)
			continue
		}

		// Otherwise each child becomes its own rule, qualified by the group so
		// the names stay unique.
		for _, c := range compiled {
			name := c.name
			if len(g.paths) > 1 {
				name = g.name + c.name
			}

			// Literal branches become one phrase rule; the rest each need
			// their own sequence.
			if len(c.swaps) > 0 {
				n := name
				if len(c.seqs) > 0 {
					n = name + "Phrases"
				}
				emit(n, render(n, c))
			}

			// A `sequence` is a fixed list of positions, so alternatives of
			// differing length cannot share one rule. Each gets its own,
			// numbered, since they say the same thing about different shapes.
			if len(c.seqs) > 0 {
				for i, seq := range c.seqs {
					n := name
					if len(c.seqs) > 1 {
						n = fmt.Sprintf("%s%d", name, i+1)
					}
					if noisyVariant[n] {
						skipped["variant invents more than it reproduces"] =
							append(skipped["variant invents more than it reproduces"], n)
						continue
					}
					yaml, rerr := renderSequence(n, c, seq)
					if rerr != nil {
						skipped[rerr.Error()] = append(skipped[rerr.Error()], n)
						continue
					}
					emit(n, yaml)
				}
				continue
			}

			// Already emitted above as a phrase rule.
			if len(c.swaps) > 0 {
				continue
			}

			emit(name, render(name, c))
		}
	}

	if !*dry {
		removed, merr := writeManifest(*out, generated)
		if merr != nil {
			fatal(merr)
		}
		if removed > 0 {
			fmt.Printf("removed %d rule(s) no longer generated\n", removed)
		}
	}

	fmt.Printf("%d rules compiled, %d of them scripts, %d skipped\n\n", written, scripts, total(skipped))
	fmt.Println("skipped, by reason:")
	for _, reason := range sortedKeys(skipped) {
		names := skipped[reason]
		sort.Strings(names)
		fmt.Printf("  %-46s %3d\n", reason, len(names))
		if *verbose {
			for _, n := range names {
				fmt.Printf("      %s\n", n)
			}
		}
	}
}

// compiledRule is a weir rule reduced to what a Vale substitution needs.
type compiledRule struct {
	name        string
	message     string
	description string
	level       string
	replacement string
	swaps       [][2]string
	// seqs holds token sequences for rules compiled to `sequence` rather than
	// to a phrase list; swaps is empty for those.
	seqs    [][]token
	becomes []string
	// rawSwaps marks swap keys that are already regexes, built from a
	// sequence rather than escaped from a literal phrase.
	rawSwaps bool
	// matchCase re-cases the replacement to match the text it replaces.
	matchCase bool
}

// group buckets the corpus by directory. A rule at the top level is its own
// group; rules inside a directory share one, which is how Harper exposes them.
type ruleGroup struct {
	name  string
	paths []string
}

func group(paths []string, root string) []*ruleGroup {
	var (
		order  []string
		groups = map[string]*ruleGroup{}
	)

	for _, p := range paths {
		rel, err := filepath.Rel(root, p)
		if err != nil {
			rel = filepath.Base(p)
		}

		name := strings.TrimSuffix(filepath.Base(p), ".weir")
		if dir := filepath.Dir(rel); dir != "." {
			name = filepath.Base(dir)
		}

		if _, ok := groups[name]; !ok {
			groups[name] = &ruleGroup{name: name}
			order = append(order, name)
		}
		groups[name].paths = append(groups[name].paths, p)
	}

	out := make([]*ruleGroup, 0, len(order))
	for _, n := range order {
		out = append(out, groups[n])
	}
	return out
}

// merge combines a group's rules into one check.
//
// It only works when every child says the same thing about its own
// replacement -- "Did you mean `X`?" for varying X. Substituting a placeholder
// for the replacement reveals that: if the templates agree, one message serves
// them all, because Vale fills the placeholder with the replacement it is
// suggesting.
func merge(name string, rules []*compiledRule) (string, bool) {
	if len(rules) < 2 {
		return "", false
	}

	tmpl := templatize(rules[0].message, rules[0])
	if !strings.Contains(tmpl, "%[") {
		return "", false
	}

	combined := &compiledRule{
		name:    name,
		message: tmpl,
		// Left literal: the description becomes a comment in the generated
		// file rather than anything Vale fills in, so a placeholder there
		// would only make it harder to read.
		description: rules[0].description,
		level:       rules[0].level,
		matchCase:   rules[0].matchCase,
	}
	for _, r := range rules {
		if templatize(r.message, r) != tmpl || r.level != combined.level {
			return "", false
		}
		combined.swaps = append(combined.swaps, r.swaps...)
	}

	return render(name, combined), true
}

// templatize rewrites a message into the form Vale fills in, so that messages
// differing only in the words they name can be compared.
//
// Vale hands a `substitution` message two values, in this order: the
// replacement it suggests and the text it matched. Both appear verbatim in
// Harper's messages -- "Use `configuration` instead of `config` or `conf`" --
// and each becomes the indexed verb for its position. Two children of a group
// whose messages reduce to the same template can share one check.
//
// The indices are not decoration. A description reads in the opposite order
// from a message -- "expands `config` into `configuration`" against "use
// `configuration` instead of `config`" -- and a bare %s would fill both
// left to right, reversing one of them.
//
// Any backticks or quotes around a value go too: Vale quotes what it
// substitutes, and leaving the originals behind renders as `'like this'`.
func templatize(text string, r *compiledRule) string {
	const (
		repl  = "%[1]s"
		match = "%[2]s"
	)

	msg := replaceValue(text, r.replacement, repl)

	// The matched text is whichever phrase fired, so a message naming several
	// of them -- "`config` or `conf`" -- collapses to the single value Vale
	// fills with the one it found. Longest first: a short phrase is often a
	// prefix of a longer one, and replacing it first would strand the tail.
	sources := make([]string, 0, len(r.swaps))
	for _, s := range r.swaps {
		sources = append(sources, s[0])
	}
	slices.SortFunc(sources, func(a, b string) int { return len(b) - len(a) })

	for _, src := range sources {
		msg = replaceValue(msg, src, match)
	}
	for _, sep := range []string{", or ", " or ", " and ", ", "} {
		join := match + sep + match
		for strings.Contains(msg, join) {
			msg = strings.Replace(msg, join, match, 1)
		}
	}

	return msg
}

// replaceValue substitutes a placeholder for one value, with or without its
// quoting.
func replaceValue(msg, value, with string) string {
	if value == "" {
		return msg
	}
	for _, wrap := range []string{"`", "'", `"`} {
		msg = strings.ReplaceAll(msg, wrap+value+wrap, with)
	}
	return strings.ReplaceAll(msg, value, with)
}

// compile turns a rule into a Vale check, or returns the reason it cannot.
func compile(r *weir.Rule) (*compiledRule, string) {
	main, ok := r.Main()
	if !ok {
		return nil, "no main expression"
	}

	becomes := r.Becomes()
	if len(becomes) == 0 {
		return nil, "no replacement"
	}

	branches, err := split(r, main)
	if err != nil {
		// The rule needs the tagger, or a shape phrases cannot express. Vale's
		// `sequence` can say those things, so try it before giving up.
		if seq, serr := compileSequence(r, main, becomes); serr == nil {
			return seq, ""
		}
		return nil, err.Error()
	}
	if len(branches) == 0 {
		return nil, "matched no phrases"
	}

	// A rule whose match already equals one of its replacements would fire on
	// correct text.
	var swaps [][2]string
	for _, b := range branches {
		for _, p := range b.phrases {
			opts, ok := replacements(p, b.targets, becomes)
			if !ok {
				continue
			}
			if matchesAny(p, opts) {
				continue
			}
			// Harper often offers several replacements. Vale takes them
			// pipe-separated and presents each as a fix, so all of them
			// survive the port rather than only the first.
			swaps = append(swaps, [2]string{p, joinOptions(opts)})
		}
	}
	if len(swaps) == 0 {
		return nil, "every phrase already matches the replacement"
	}

	return &compiledRule{
		name:        r.Name,
		message:     r.Var("message"),
		description: r.Var("description"),
		level:       level(r.Var("kind")),
		replacement: becomes[0],
		swaps:       swaps,
		// Harper re-cases replacements unless a rule opts out, so the port
		// follows: `Exact` is the exception, not the default.
		matchCase: r.Var("strategy") != "Exact",
	}, ""
}

// compileSequence builds a `sequence` rule for an expression that phrases
// cannot express -- one naming a part of speech, a negation, or any token.
func compileSequence(r *weir.Rule, main *weir.Node, becomes []string) (*compiledRule, error) {
	seqs, err := sequences(r, main, map[string]bool{})
	if err != nil {
		return nil, err
	}

	// A filter tells us which positions to report; without one the whole match
	// is replaced, and the replacement would have to stand in for every word.
	target, isFilter := weir.FilterTarget(main)
	if !isFilter {
		return nil, fmt.Errorf("sequence without a filter would replace the whole match")
	}

	tseqs, err := sequences(r, target, map[string]bool{})
	if err != nil {
		return nil, err
	}

	var out [][]token
	for _, seq := range seqs {
		if len(seq) == 0 {
			continue
		}
		marked, ok := markTarget(seq, tseqs)
		if !ok {
			return nil, fmt.Errorf("cannot locate the filter target in the sequence")
		}
		out = append(out, marked)
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("matched no sequences")
	}

	c := &compiledRule{
		name:        r.Name,
		message:     r.Var("message"),
		description: r.Var("description"),
		level:       level(r.Var("kind")),
		replacement: becomes[0],
		becomes:     becomes,
		seqs:        out,
		matchCase:   r.Var("strategy") != "Exact",
	}

	// A sequence of nothing but literal words is a phrase, and phrases do not
	// need the tagger: `sequence` tags every sentence to match `to wok`, where
	// `existence` finds it with a plain alternation. Expanding those back into
	// swaps routes them through the cheaper check.
	// Branch by branch: one alternative may need the tagger while another is
	// plain words, and there is no reason to make the plain one pay for it.
	var tagged [][]token
	for _, seq := range out {
		if swaps, ok := asPhrases([][]token{seq}, becomes); ok {
			c.swaps = append(c.swaps, swaps...)
			c.rawSwaps = true
			continue
		}
		tagged = append(tagged, seq)
	}
	c.seqs = tagged

	return c, nil
}

// asPhrases turns an all-literal sequence into one `existence` token.
//
// Such a sequence needs no tagger: `sequence` tags every sentence to find
// `been very exited about`, where a regex finds it directly. The words around
// the target become look-around context so the match covers only the word
// being corrected, which keeps the replacement constant even when the
// surrounding positions offer alternatives.
func asPhrases(seqs [][]token, becomes []string) ([][2]string, bool) {
	var out [][2]string

	for _, seq := range seqs {
		for _, t := range seq {
			// A part of speech needs the tagger; anything else a position can
			// say -- a word list, or any token at all -- is a regex.
			if len(t.upos) > 0 || t.negate {
				return nil, false
			}
			if !t.any && len(t.pattern) == 0 {
				return nil, false
			}
		}

		lo := targetIndex(seq)
		if lo < 0 {
			return nil, false
		}
		hi := lo + targetLen(seq)

		// The target has to be one run: look-around can hold what comes before
		// and after it, but not a hole in the middle.
		for i := lo; i < hi; i++ {
			if !seq[i].target {
				return nil, false
			}
		}

		var b strings.Builder
		if lo > 0 {
			fmt.Fprintf(&b, `(?<=\b%s%s)`, joinTokens(seq[:lo]), rx.Gap)
		}
		b.WriteString(joinTokens(seq[lo:hi]))
		if hi < len(seq) {
			fmt.Fprintf(&b, `(?=%s%s\b)`, rx.Gap, joinTokens(seq[hi:]))
		}

		out = append(out, [2]string{b.String(), becomes[0]})
	}

	return out, len(out) > 0
}

// joinTokens renders consecutive positions as a regex, separated by the gap
// between two words of a phrase.
func joinTokens(seq []token) string {
	parts := make([]string, 0, len(seq))
	for _, t := range seq {
		if t.any {
			parts = append(parts, `\S+`)
			continue
		}

		words := make([]string, 0, len(t.pattern))
		for _, w := range t.pattern {
			words = append(words, regexp.QuoteMeta(w))
		}
		sort.Slice(words, func(i, j int) bool {
			if len(words[i]) != len(words[j]) {
				return len(words[i]) > len(words[j])
			}
			return words[i] < words[j]
		})
		parts = append(parts, "(?:"+strings.Join(words, "|")+")")
	}
	return strings.Join(parts, rx.Gap)
}

func targetIndex(seq []token) int {
	for i, t := range seq {
		if t.target {
			return i
		}
	}
	return -1
}

func targetLen(seq []token) int {
	n := 0
	for _, t := range seq {
		if t.target {
			n++
		}
	}
	if n == 0 {
		return 1
	}
	return n
}

// branch is one alternative of a rule: the phrases it matches, and the words
// within them that the replacement stands in for.
type branch struct {
	phrases []string
	targets []string
}

// split breaks an expression into branches that each carry their own filter
// target.
//
// A filter narrows what gets replaced, and rules routinely put filters inside
// an alternation -- `[<(their is), their>, <(their on), their>]`. Expanding
// that as one list loses which words each phrase meant to replace, and the
// generated rule then rewrites the whole match: `their after` -> `there`,
// dropping a word. So alternations are walked branch by branch, and a filter
// nested any deeper is refused rather than silently flattened.
func split(r *weir.Rule, n *weir.Node) ([]branch, error) {
	if n == nil {
		return nil, fmt.Errorf("empty expression")
	}

	switch n.Kind {
	case weir.KArr:
		var out []branch
		for _, c := range n.Children {
			bs, err := split(r, c)
			if err != nil {
				return nil, err
			}
			out = append(out, bs...)
		}
		return out, nil

	case weir.KFilter:
		target, ok := weir.FilterTarget(n)
		if !ok {
			return nil, fmt.Errorf("filter has no target")
		}
		if r.Uses(n.Children[0], weir.KFilter) {
			return nil, fmt.Errorf("filter nested inside a filter")
		}

		phrases, err := r.Phrases(n.Children[0], phraseLimit)
		if err != nil {
			return nil, fmt.Errorf("needs the tagger: %w", err)
		}
		targets, err := r.Phrases(target, phraseLimit)
		if err != nil {
			return nil, fmt.Errorf("needs the tagger: %w", err)
		}
		if len(phrases) == 0 || len(targets) == 0 {
			return nil, fmt.Errorf("filter target matched no phrases")
		}
		return []branch{{phrases: phrases, targets: targets}}, nil
	}

	// Anything else is a plain phrase list -- but only if no filter is hiding
	// below it, since expanding one here would drop its target.
	if r.Uses(n, weir.KFilter) {
		return nil, fmt.Errorf("filter nested below an alternation")
	}

	phrases, err := r.Phrases(n, phraseLimit)
	if err != nil {
		return nil, fmt.Errorf("needs the tagger: %w", err)
	}
	if len(phrases) == 0 {
		return nil, fmt.Errorf("matched no phrases")
	}
	return []branch{{phrases: phrases}}, nil
}

// replacements returns what the phrase should become, one entry per option
// Harper offers.
//
// Without a filter the phrase is replaced outright. With one, only the target
// words are, so each option is spliced into the phrase in place of the first
// target that occurs in it -- which is the sub-match Harper itself reports.
// A phrase containing no target is dropped: the replacement cannot be built
// without guessing, and guessing here rewrites the user's text.
func replacements(phrase string, targets, becomes []string) ([]string, bool) {
	if len(targets) == 0 {
		return becomes, true
	}

	lower := strings.ToLower(phrase)
	for _, t := range targets {
		if t == "" {
			continue
		}

		i := indexWord(lower, strings.ToLower(t))
		if i < 0 {
			continue
		}

		out := make([]string, len(becomes))
		for j, b := range becomes {
			out[j] = phrase[:i] + b + phrase[i+len(t):]
		}
		return out, true
	}

	return nil, false
}

// pattern turns a literal phrase into the regex Vale matches it with.
//
// Two things need care. Regex metacharacters in a phrase -- `e.g.`, `a (b)` --
// would otherwise be read as syntax. And a single space matches exactly one:
// text that wrapped a line or was typed with two spaces would not be found, so
// runs of whitespace become a gap.
func pattern(phrase string) string {
	const meta = `\.+*?()|[]{}^$`

	var b strings.Builder
	for i := 0; i < len(phrase); {
		r, size := utf8.DecodeRuneInString(phrase[i:])

		if unicode.IsSpace(r) {
			for i < len(phrase) {
				n, ns := utf8.DecodeRuneInString(phrase[i:])
				if !unicode.IsSpace(n) {
					break
				}
				i += ns
			}
			b.WriteString(rx.Gap)
			continue
		}

		if strings.ContainsRune(meta, r) {
			b.WriteByte('\\')
		}
		b.WriteRune(r)
		i += size
	}

	// Harper matches tokens, so `Benz's` is one token and never equals `Benz`.
	// A regex word boundary sits happily before the apostrophe, so `\bBenz\b`
	// does match inside it -- and the rule fires on a possessive Harper leaves
	// alone.
	if last, _ := utf8.DecodeLastRuneInString(phrase); isWordRune(last) {
		b.WriteString(`(?!['\x{2019}]s\b)`)
	}

	return b.String()
}

// startsMidWord reports whether one of a rule's phrases opens with the tail
// of a contraction.
//
// Harper matches tokens, and `didn't` is one of them, so its `t he` -- a typo
// for `the` -- is never found in "didn't he". A regex sees a word boundary
// after the apostrophe and finds it there. Such a rule goes to the matcher,
// which reads the same tokens Harper does.
func startsMidWord(c *compiledRule) bool {
	if c.rawSwaps {
		return false
	}
	for _, s := range c.swaps {
		first, _, _ := strings.Cut(s[0], " ")
		switch strings.ToLower(first) {
		case "t", "s", "d", "m", "ll", "re", "ve":
			return true
		}
	}
	return false
}

// nonword reports whether any token starts or ends on something other than a
// word character.
//
// Vale wraps tokens in word boundaries, and `\b` needs a word character beside
// it: `\b°K\b` never matches, because there is no boundary before `°`.
func nonword(tokens []string) bool {
	for _, t := range tokens {
		if t == "" {
			continue
		}
		first, _ := utf8.DecodeRuneInString(t)
		last, _ := utf8.DecodeLastRuneInString(t)
		if !isWordRune(first) || !isWordRune(last) {
			return true
		}
	}
	return false
}

func isWordRune(r rune) bool {
	return unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_'
}

// closeBoundary adds the trailing `\b` a nonword rule has to supply itself.
//
// Vale wraps a token in word boundaries for you, but `nonword: true` turns that
// off -- and it is turned off for the whole rule, because one token needing it
// is enough. The tokens that did not need it then match unanchored, so a
// pattern ending in `threat` also matches inside `threaten`, and one ending in
// `of` matches inside `off`. Both fire on the very word the rule is telling the
// writer to use: `ThreatenVerbPhrases` and `BetterOffPhrasePhrases` were the
// two largest sources of false positives left in the port.
//
// A trailing lookahead is already an assertion about what follows, so it is
// left alone; so is a pattern that ends on punctuation, where `\b` would either
// be redundant or could never match.
func closeBoundary(tok string) string {
	if strings.HasSuffix(tok, `\b`) || endsWithLookaround(tok) {
		return tok
	}

	last, _ := utf8.DecodeLastRuneInString(tok)
	if last == ')' {
		// A group closing the pattern -- `(?:threat)`, `(?:of)`. Its contents
		// decide the boundary: a word means one is needed.
		if i := strings.LastIndex(tok, "("); i >= 0 {
			inner := strings.TrimSuffix(tok[i:], ")")
			inner = strings.TrimPrefix(strings.TrimPrefix(inner, "("), "?:")
			if inner == "" {
				return tok
			}
			for _, r := range inner {
				if !isWordRune(r) && r != '|' {
					return tok
				}
			}
			return tok + `\b`
		}
		return tok
	}

	if isWordRune(last) {
		return tok + `\b`
	}
	return tok
}

// endsWithLookaround reports whether the group closing tok is a lookahead.
//
// It has to be the closing group, not one anywhere in the pattern: the gap
// between two words is itself a lookahead, so a `contains` test reads every
// pattern as already asserting what follows it and no boundary is ever added.
func endsWithLookaround(tok string) bool {
	if !strings.HasSuffix(tok, ")") {
		return false
	}

	// Walk back from the end to the `(` that opens the closing group.
	depth := 0
	for i := len(tok) - 1; i >= 0; i-- {
		if i > 0 && tok[i-1] == '\\' {
			continue // escaped, and so not a group delimiter
		}
		switch tok[i] {
		case ')':
			depth++
		case '(':
			if depth--; depth == 0 {
				return strings.HasPrefix(tok[i:], "(?=") || strings.HasPrefix(tok[i:], "(?!")
			}
		}
	}
	return false
}

// indexWord finds sub in s at a word boundary, or -1.
//
// A plain substring search puts the target inside another word: the target
// `no` in `did not make no` matches the `no` of `not`, and the replacement is
// spliced there -- `did anyt make no`. The target names a word, so only whole
// words count.
func indexWord(s, sub string) int {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] != sub {
			continue
		}
		if i > 0 && isWordByte(s[i-1]) {
			continue
		}
		if end := i + len(sub); end < len(s) && isWordByte(s[end]) {
			continue
		}
		return i
	}
	return -1
}

func isWordByte(b byte) bool {
	return b >= 'a' && b <= 'z' || b >= 'A' && b <= 'Z' ||
		b >= '0' && b <= '9' || b == '\''
}

// joinOptions renders Harper's replacements as Vale's multiple-suggestion
// syntax. A literal pipe inside a replacement is escaped so it is not read as
// a separator.
func joinOptions(becomes []string) string {
	out := make([]string, len(becomes))
	for i, b := range becomes {
		out[i] = strings.ReplaceAll(b, "|", `\|`)
	}
	return strings.Join(out, "|")
}

// matchesAny reports whether the phrase is already one of the replacements.
func matchesAny(phrase string, becomes []string) bool {
	for _, b := range becomes {
		if strings.EqualFold(phrase, b) {
			return true
		}
	}
	return false
}

// renderSequence emits one token sequence as a Vale `sequence` rule.
func renderSequence(name string, c *compiledRule, seq []token) (string, error) {
	var b strings.Builder

	writeHeader(&b, c.name, c.description)
	fmt.Fprintf(&b, "extends: sequence\n")
	fmt.Fprintf(&b, "message: %s\n", yamlString(rx.Message(c.message)))
	fmt.Fprintf(&b, "level: %s\n", c.level)
	fmt.Fprintf(&b, "ignorecase: true\n")
	if taggerModel != "" {
		fmt.Fprintf(&b, "model: %s\n", taggerModel)
	}
	if c.matchCase {
		fmt.Fprintf(&b, "matchcase: true\n")
	}
	fmt.Fprintf(&b, "action:\n  name: replace\n  params:\n")
	for _, opt := range c.becomes {
		fmt.Fprintf(&b, "    - %s\n", yamlString(opt))
	}
	fmt.Fprintf(&b, "tokens:\n")

	for _, t := range seq {
		out, err := t.render()
		if err != nil {
			return "", err
		}
		b.WriteString(out)
	}

	return b.String(), nil
}

// manifestName lists the files weirgen owns.
//
// Rules written by hand live in the same directory, so regenerating cannot
// simply empty it. Recording what was generated last time is what makes a
// rule's removal from Harper propagate here without taking hand-written work
// with it.
const manifestName = ".generated"

// writeManifest records this run's output and deletes files from the previous
// run that are no longer generated. It returns how many it removed.
func writeManifest(dir string, generated []string) (int, error) {
	sort.Strings(generated)

	previous := map[string]bool{}
	if data, err := os.ReadFile(filepath.Join(dir, manifestName)); err == nil {
		for _, line := range strings.Split(string(data), "\n") {
			if line = strings.TrimSpace(line); line != "" && !strings.HasPrefix(line, "#") {
				previous[line] = true
			}
		}
	}

	current := map[string]bool{}
	for _, name := range generated {
		current[name] = true
		delete(previous, name)
	}

	removed := 0
	for stale := range previous {
		// Only ever a name this tool wrote itself.
		if err := os.Remove(filepath.Join(dir, stale)); err == nil {
			removed++
		}
	}

	body := "# Files generated by weirgen. Anything not listed here is kept.\n" +
		strings.Join(generated, "\n") + "\n"

	return removed, os.WriteFile(filepath.Join(dir, manifestName), []byte(body), 0o600)
}

// writeHeader records where a rule came from and under what terms.
//
// The phrases, messages and descriptions are Harper's, so each generated file
// carries its attribution rather than relying on one notice at the repository
// root: these files are meant to be copied into other people's projects.
func writeHeader(b *strings.Builder, name, description string) {
	fmt.Fprintf(b, "---\n")
	fmt.Fprintf(b, "# Generated from Harper's %s rule. Do not edit by hand.\n", name)
	fmt.Fprintf(b, "#\n")
	fmt.Fprintf(b, "# Harper is Copyright (c) Automattic, Inc. and contributors,\n")
	fmt.Fprintf(b, "# licensed under the Apache License 2.0.\n")
	fmt.Fprintf(b, "# https://github.com/Automattic/harper\n")
	if description != "" {
		fmt.Fprintf(b, "#\n# %s\n", description)
	}
}

// uniform reports the single replacement every swap shares, if they do.
//
// Harper's usual shape is several wrong spellings mapping to one correction,
// which does not need a per-match replacement and so does not need
// `substitution`.
func uniform(swaps [][2]string) (string, bool) {
	if len(swaps) == 0 {
		return "", false
	}
	for _, s := range swaps[1:] {
		if s[1] != swaps[0][1] {
			return "", false
		}
	}
	return swaps[0][1], true
}

// renderExistence emits the cheaper check for rules that do not vary their
// replacement.
//
// `substitution` gives every swap its own capture group and then scans all of
// them on each match to learn which one fired; `existence` is a plain
// alternation. The fix survives as a rule-level action.
//
// A message containing %s has to stay a substitution: Vale fills it with the
// replacement there, but with the matched text under `existence`, so the
// wording would change meaning.
func renderExistence(name string, c *compiledRule, replacement string) string {
	var b strings.Builder

	writeHeader(&b, name, c.description)
	fmt.Fprintf(&b, "extends: existence\n")
	fmt.Fprintf(&b, "message: %s\n", yamlString(rx.Message(c.message)))
	fmt.Fprintf(&b, "level: %s\n", c.level)
	fmt.Fprintf(&b, "ignorecase: true\n")
	if c.matchCase {
		fmt.Fprintf(&b, "matchcase: true\n")
	}
	fmt.Fprintf(&b, "action:\n  name: replace\n  params:\n")
	for _, opt := range strings.Split(replacement, "|") {
		fmt.Fprintf(&b, "    - %s\n", yamlString(opt))
	}
	raw := make([]string, 0, len(c.swaps))
	for _, s := range c.swaps {
		raw = append(raw, s[0])
	}
	bare := nonword(raw)
	if bare {
		fmt.Fprintf(&b, "nonword: true\n")
	}
	fmt.Fprintf(&b, "tokens:\n")

	tokens := make([]string, 0, len(raw))
	for _, t := range raw {
		tok := t
		if !c.rawSwaps {
			tok = pattern(t)
		}
		if bare {
			tok = closeBoundary(tok)
		}
		tokens = append(tokens, tok)
	}
	// Longest first. Alternation matches leftmost-first, so listing
	// `somebody's else` before `somebody's else's` would match the shorter one
	// and leave the trailing `'s` behind. This is the order `substitution`
	// uses on its swap keys, for the same reason.
	sort.Slice(tokens, func(i, j int) bool {
		if len(tokens[i]) != len(tokens[j]) {
			return len(tokens[i]) > len(tokens[j])
		}
		return tokens[i] < tokens[j]
	})

	for _, t := range tokens {
		fmt.Fprintf(&b, "  - %s\n", yamlString(t))
	}

	return b.String()
}

func render(name string, c *compiledRule) string {
	if repl, ok := uniform(c.swaps); ok && !strings.Contains(c.message, "%s") {
		return renderExistence(name, c, repl)
	}

	var b strings.Builder

	writeHeader(&b, name, c.description)
	fmt.Fprintf(&b, "extends: substitution\n")
	fmt.Fprintf(&b, "message: %s\n", yamlString(rx.Message(c.message)))
	fmt.Fprintf(&b, "level: %s\n", c.level)
	fmt.Fprintf(&b, "ignorecase: true\n")
	if c.matchCase {
		fmt.Fprintf(&b, "matchcase: true\n")
	}
	// `replace` is what makes a pipe-separated value read as several
	// suggestions rather than one literal string, and it carries them as the
	// alert's Action, which is what editors and the language server apply.
	fmt.Fprintf(&b, "action:\n  name: replace\n")
	keys := make([]string, 0, len(c.swaps))
	for _, s := range c.swaps {
		keys = append(keys, s[0])
	}
	if nonword(keys) {
		fmt.Fprintf(&b, "nonword: true\n")
	}
	fmt.Fprintf(&b, "swap:\n")

	swaps := c.swaps
	sort.Slice(swaps, func(i, j int) bool { return swaps[i][0] < swaps[j][0] })
	for _, s := range swaps {
		key := s[0]
		if !c.rawSwaps {
			key = pattern(key)
		}
		fmt.Fprintf(&b, "  %s: %s\n", yamlString(key), yamlString(s[1]))
	}

	return b.String()
}

// level maps Harper's rule kinds onto Vale's three severities.
//
// Harper treats all of its lints alike; Vale expects the author to say how
// much each one matters. Outright mistakes are errors, things that are
// probably wrong are warnings, and matters of taste are suggestions.
func level(kind string) string {
	switch kind {
	case "Spelling", "Typo", "Malapropism", "Eggcorn", "BoundaryError":
		return "error"
	case "Grammar", "Agreement", "Usage", "Nonstandard", "Punctuation":
		return "warning"
	}
	return "suggestion"
}

// yamlString quotes a scalar so it survives YAML parsing.
func yamlString(s string) string {
	return `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(s) + `"`
}

func collect(dir string) ([]string, error) {
	var out []string
	err := filepath.Walk(dir, func(p string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		if !info.IsDir() && filepath.Ext(p) == ".weir" {
			out = append(out, p)
		}
		return nil
	})
	sort.Strings(out)
	return out, err
}

func total(m map[string][]string) int {
	n := 0
	for _, v := range m {
		n += len(v)
	}
	return n
}

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

func fatal(err error) {
	fmt.Fprintf(os.Stderr, "weirgen: %v\n", err)
	os.Exit(1)
}
