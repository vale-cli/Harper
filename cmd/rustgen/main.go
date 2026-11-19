// Command rustgen compiles Harper's Rust-implemented linters into Vale rules.
//
// Roughly half of Harper's rules are not written in the `.weir` DSL but
// directly in Rust, as a `SequenceExpr` chain. The chain is declarative -- a
// list of token positions -- so it carries the same information weir does and
// can be compiled the same way.
//
// The correction is not declarative: it is built by Rust code that reads the
// matched tokens. Rather than reimplement that, the fix is derived from the
// linter's own tests, which state what the text becomes. A rule whose tests
// disagree about the correction is reported rather than guessed at.
//
// Usage:
//
//	rustgen -dir /path/to/harper-core/src/linting -out Harper
package main

import (
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// linter is one Rust file reduced to what a Vale rule needs.
type linter struct {
	name        string
	description string
	message     string
	// purpose is the description of a linter that declares it as `&str`,
	// which stands in for a message nothing can fill.
	purpose string
	// fix is the Rust expression that builds the suggestion, when the
	// message is a format! string: a variable it names is the correction.
	fix   string
	chain string
	// parts holds sub-expressions the chain refers to by name.
	parts map[string]string
	tests []example
	// clean holds text the linter is tested not to flag: the sentences its
	// negative tests name, and the corrected form of every positive one.
	clean []string
}

type example struct {
	in  string
	out string
}

func main() {
	dir := flag.String("dir", "", "harper-core/src/linting directory (required)")
	out := flag.String("out", "generated", "directory to write generated rules to")
	dry := flag.Bool("n", false, "report what would be written, without writing")
	verbose := flag.Bool("v", false, "name each skipped linter")
	dict := flag.String("dict", "",
		"Harper's dictionary.dict, used to tell a misspelling from a real word")
	hand := flag.String("hand", "Harper",
		"directory of hand-written rules, which are never generated over")
	model := flag.String("model", "",
		"tagger model the generated `sequence` rules should read tags with")
	flag.StringVar(&debugName, "explain", "", "explain why one linter compiled the way it did")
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

	if *dict != "" {
		if derr := loadDictionary(*dict); derr != nil {
			fatal(derr)
		}
	}

	paths, err := filepath.Glob(filepath.Join(*dir, "*.rs"))
	if err != nil {
		fatal(err)
	}
	sort.Strings(paths)

	var (
		written int
		skipped = map[string][]string{}
	)

	for _, path := range paths {
		if infra[filepath.Base(path)] {
			continue
		}

		l, reason := read(path)
		if l != nil && (handWritten[l.name] || defaultOff[l.name] || ownedElsewhere[l.name]) {
			continue
		}
		if l == nil {
			if reason != "" {
				skipped[reason] = append(skipped[reason], filepath.Base(path))
			}
			continue
		}

		yamls, rerr := compile(l)
		if rerr != nil {
			skipped[rerr.Error()] = append(skipped[rerr.Error()], l.name)
			continue
		}

		for i, yaml := range yamls {
			name := l.name
			if len(yamls) > 1 {
				name = fmt.Sprintf("%s%d", l.name, i+1)
			}
			if noisyVariant[name] {
				skipped["variant invents more than it reproduces"] =
					append(skipped["variant invents more than it reproduces"], name)
				continue
			}

			written++
			if *dry {
				continue
			}
			if mkErr := os.MkdirAll(*out, 0o755); mkErr != nil {
				fatal(mkErr)
			}
			dest := filepath.Join(*out, name+".yml")
			if werr := os.WriteFile(dest, []byte(yaml), 0o644); werr != nil {
				fatal(werr)
			}
		}
	}

	fmt.Printf("%d rules compiled, %d skipped\n\n", written, total(skipped))

	if len(dropped) > 0 {
		fmt.Println("thrown away for firing on the linter's own clean examples:")
		for _, reason := range sortedKeys(dropped) {
			fmt.Printf("  %-52s %3d\n", reason, dropped[reason])
		}
		fmt.Println()
	}
	if len(fellBack) > 0 {
		fmt.Println("chains that would not compile, so the rule came from its tests:")
		for _, reason := range sortedKeys(fellBack) {
			fmt.Printf("  %-52s %3d\n", reason, fellBack[reason])
		}
		fmt.Println()
	}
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

// chain is one `SequenceExpr` expression in a file, with the name it was bound
// to if it was bound to one.
type chain struct {
	name string
	body string
}

var letRe = regexp.MustCompile(`let\s+(?:mut\s+)?(\w+)\s*=\s*$`)

// findChains locates every SequenceExpr expression, in source order.
func findChains(src string) []chain {
	var out []chain

	for i := 0; ; {
		j := strings.Index(src[i:], "SequenceExpr::")
		if j < 0 {
			break
		}
		start := i + j

		end := strings.Index(src[start:], ";")
		if end < 0 {
			break
		}

		// A binding introduces the expression on the line above or beside it.
		name := ""
		lineStart := strings.LastIndexByte(src[:start], '\n') + 1
		if m := letRe.FindStringSubmatch(
			strings.TrimSpace(src[lineStart:start]) + "$"); m != nil {
			name = m[1]
		}

		out = append(out, chain{name: name, body: src[start : start+end]})
		i = start + end
	}

	return out
}

// bindRe matches `let name = ...FixedPhrase::from_phrase("x")` and
// `let name = ...WordSet::new(&["a", "b"])`, the two ways a linter names a
// piece of an expression without using SequenceExpr.
var bindRe = regexp.MustCompile(`let\s+(?:mut\s+)?(\w+)\s*=`)

// literalBindings collects every `let` binding in the file, keyed by name.
//
// A sub-expression is bound in more ways than one: bare, wrapped in `Lrc::new`,
// built by `FirstMatchOf::new`. Recognising only the shapes seen so far meant a
// chain naming any other one failed to compile, and the rule fell back to its
// tests -- which is how a rule ends up matching four phrases instead of a
// pattern. So everything is captured and the parser decides what it can read.
func literalBindings(src string) map[string]string {
	out := map[string]string{}

	for _, loc := range bindRe.FindAllStringSubmatchIndex(src, -1) {
		name := src[loc[2]:loc[3]]

		// The body runs to the semicolon that closes the binding, skipping any
		// inside brackets so a nested list does not end it early.
		var depth int
		end := -1
		for i := loc[1]; i < len(src); i++ {
			switch src[i] {
			case '(', '[', '{':
				depth++
			case ')', ']', '}':
				depth--
			case ';':
				if depth <= 0 {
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

		out[name] = src[loc[1]:end]
	}

	return out
}

// dictionary holds the words Harper considers real.
//
// A correction that narrows to a single real word depends on context to know
// it is wrong; one that narrows to a misspelling does not.
var dictionary = map[string]bool{}

func loadDictionary(path string) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}

	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		// Two formats are accepted: Harper's own `word/FLAGS`, and the
		// expanded `word<TAB>TAG` this repo generates. The expanded one is
		// what to pass: the raw file holds base forms only, so `days` is
		// absent from it and a correction narrowing to that word looks like a
		// misspelling -- safe to apply anywhere -- when it is nothing of the
		// kind.
		word, _, _ := strings.Cut(line, "/")
		word, _, _ = strings.Cut(word, "\t")
		if word = strings.TrimSpace(word); word != "" {
			dictionary[strings.ToLower(word)] = true
		}
	}

	return nil
}

var infra = map[string]bool{
	"mod.rs": true, "lint.rs": true, "lint_kind.rs": true, "lint_group.rs": true,
	"linter.rs": true, "suggestion.rs": true, "lint_group_config.rs": true,
	"tests.rs": true, "pattern_linter.rs": true, "expr_linter.rs": true,
}

// ownedElsewhere names linters another generator builds better.
//
// MoreAdjective is the whole of Harper's adjective dictionary rather than the
// handful of phrases its own tests show, so cmd/adjgen builds it from the
// dictionary. adjgen used to run last and overwrite this file; once it began
// splitting the rule across several, the single-phrase version compiled from
// the tests survived alongside them and the style carried the rule twice.
var ownedElsewhere = map[string]bool{
	"MoreAdjective": true,
}

// noisyVariant names members of a numbered family the port does not emit.
//
// One Harper linter can become several Vale rules, one per phrase length, and
// they do not all behave alike: FleshOutVsFullFledged4 reproduces 2 findings
// and invents 3 while its three siblings are clean. defaultOff is keyed on the
// linter, so skipping the family there would cost the siblings too.
// An optional step becomes two rules, and the branch without it is the other
// branch minus a constraint. That is right when the chain is the whole rule
// and wrong when Rust adds a condition afterwards, because the short branch is
// then the only one wide enough to reach the text that condition excludes:
//
//	GoSoFarAsTo     the last token has to be a verb lemma, so `goes so far to
//	                the right` is not a match. `\S+` accepts it.
//	NoLongerPronoun a following relative pronoun cancels the match, so `it is
//	                no longer I who live` is not one. Nothing follows to say so.
//
// Both are checked in `match_to_lint`, which the chain does not record and the
// generator cannot read. Their long branches keep the findings that do not
// depend on the condition.
var noisyVariant = map[string]bool{
	"FleshOutVsFullFledged4": true,
	"GoSoFarAsTo2":           true,
	"NoLongerPronoun2":       true,
}

// defaultOff names the linters Harper ships turned off.
//
// Harper's own config gives every linter a `default_value`, and nine of its 823
// are `false`. A port that emits them anyway reports things Harper never would:
// `AnotherThinkComing` and `AnalogAcousticBike` together accounted for 10 of the
// false positives measured against it, on text Harper is silent about because it
// does not run those checks.
//
// The list is written out rather than read from `harper-cli config` so that
// generating a style needs nothing but the source tree. `make verify` checks it
// against the pinned Harper, so a release that enables one of these -- or
// disables another -- fails there instead of drifting quietly.
var defaultOff = map[string]bool{
	// Harper never registers these two in its lint group: the Rust compiles and
	// has tests, but nothing adds it to the set of linters that run, so Harper
	// cannot report them however the config is set. Porting them produced
	// findings with no counterpart by construction -- HopeYoure was 5 false
	// positives that no amount of tuning could have paired.
	"HopeYoure":   true,
	"TakeSerious": true,

	// These three reproduce none of Harper's findings and invent five between
	// them, measured over the corpus. Unlike the two above they are registered
	// and enabled in Harper -- the port simply cannot express them, and the
	// generated approximations are wrong in every case they fire. Emitting a
	// rule that is only ever a false positive is worse than not having it.
	"ExpandWith":    true,
	"OneAndTheSame": true,
	"ThatWhich":     true,

	// Rust builds this one out of four closures over the same head, and the
	// chain keeps only the head: a verb, `I`, and a modal. What decides the
	// match is the noun at the tail -- `it would be a shame` -- which the
	// closure appends and the chain never sees. Harper reports nothing for it
	// over the corpus; the head alone reported four.
	"ItWouldBe": true,

	// These five break even or worse: measured over the corpus they invent at
	// least one finding for every one they reproduce -- ConvenientStore 10
	// against 10, TillDate 3 against 2. 0.1.0 reports nothing Harper does not,
	// and a rule that pays for each finding with a false positive cannot be
	// narrowed into profit; there is nothing under it worth keeping.
	"ConvenientStore":  true,
	"LookingForwardTo": true,
	"Nobody":           true,
	"TheHowWhy":        true,
	"TillDate":         true,

	"AnalogAcousticBike":   true,
	"AnotherThinkComing":   true,
	"AvoidContractions":    true,
	"BoringWords":          true,
	"NoOxfordComma":        true,
	"PossessiveNoun":       true,
	"SpelledNumbers":       true,
	"ViciousCircleOrCycle": true,
	"ViciousCycle":         true,
}

var (
	structRe  = regexp.MustCompile(`pub struct (\w+)`)
	descRe    = regexp.MustCompile(`(?s)fn description\(&self\) -> &'static str \{\s*"((?:[^"\\]|\\.)*)"`)
	purposeRe = regexp.MustCompile(`(?s)fn description\(&self\) -> &str \{\s*"((?:[^"\\]|\\.)*)"`)
	msgRe     = regexp.MustCompile(`message: "((?:[^"\\]|\\.)*)"`)
	msgFmtRe  = regexp.MustCompile(`message: format!\(\s*"((?:[^"\\]|\\.)*)"`)
	litRe     = regexp.MustCompile(`"((?:[^"\\]|\\.)*)"`)
	goodRe    = regexp.MustCompile(
		`(?s)assert_good_and_bad_suggestions\(\s*"((?:[^"\\]|\\.)*)"\s*,[^,]*,\s*&\[(.*?)\]`)
	testRe = regexp.MustCompile(
		`assert_suggestion_result\(\s*"((?:[^"\\]|\\.)*)"\s*,\s*[\w:]+(?:::default\(\)|::new\(\))?\s*,\s*"((?:[^"\\]|\\.)*)"`)

	// The negative half of the tests: text the linter is asserted to leave
	// alone. `assert_each_no_lints` takes a list, so every string up to the
	// closing bracket belongs to it.
	noLintRe    = regexp.MustCompile(`assert_no_lints\(\s*"((?:[^"\\]|\\.)*)"`)
	noLintsRe   = regexp.MustCompile(`(?s)assert_each_no_lints\(\s*&\[(.*?)\]`)
	zeroCountRe = regexp.MustCompile(
		`assert_lint_count\(\s*"((?:[^"\\]|\\.)*)"\s*,[^,]*,\s*0\s*\)`)
)

// read pulls a linter out of one Rust file, or names why it cannot.
func read(path string) (*linter, string) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, "unreadable"
	}
	src := string(data)

	if !strings.Contains(src, "SequenceExpr") {
		return nil, ""
	}

	m := structRe.FindStringSubmatch(src)
	if m == nil {
		return nil, "no linter struct"
	}

	chains := findChains(src)
	if len(chains) == 0 {
		return nil, "no expression found"
	}

	// Sub-expressions are built as named bindings and composed into the one the
	// linter actually runs. The last chain is that one; the rest are its parts,
	// inlined where it names them.
	main := chains[len(chains)-1].body

	// Shapes where Rust picks between expressions at match time. Which one wins
	// is decided by code, not by the chain, so the chain cannot be compiled --
	// but the tests still describe what the rule does, so the chain is simply
	// dropped and the examples used instead.
	for _, hard := range []string{
		"ExprMap", "LongestMatchOf", "FirstMatchOf", "or_longest",
		"then_unless", "AnchorStart",
	} {
		if strings.Contains(main, hard) {
			main = ""
			break
		}
	}

	l := &linter{name: m[1], chain: main, parts: map[string]string{}}
	for _, c := range chains[:len(chains)-1] {
		if c.name != "" {
			l.parts[c.name] = c.body
		}
	}
	// Sub-expressions are not always SequenceExpr: a phrase or a word set is
	// bound the same way and composed in the same place.
	for name, body := range literalBindings(src) {
		if _, taken := l.parts[name]; !taken {
			l.parts[name] = body
		}
	}

	if d := descRe.FindStringSubmatch(src); d != nil {
		l.description = unquote(d[1])
	}
	switch {
	case msgRe.MatchString(src):
		l.message = unquote(msgRe.FindStringSubmatch(src)[1])
	case msgFmtRe.MatchString(src):
		at := msgFmtRe.FindStringSubmatchIndex(src)
		l.message = unquote(src[at[2]:at[3]])
		if i := strings.LastIndex(src[:at[0]], "suggestions:"); i >= 0 {
			l.fix = src[i:at[0]]
		}
		if d := purposeRe.FindStringSubmatch(src); d != nil {
			l.purpose = unquote(d[1])
		}
	}

	for _, t := range testRe.FindAllStringSubmatch(src, -1) {
		l.tests = append(l.tests, example{unquote(t[1]), unquote(t[2])})
		// The corrected sentence is text the linter must not flag, or it would
		// rewrite its own output. It is the negative example that comes free.
		l.clean = append(l.clean, unquote(t[2]))
	}

	for _, t := range noLintRe.FindAllStringSubmatch(src, -1) {
		l.clean = append(l.clean, unquote(t[1]))
	}
	for _, t := range zeroCountRe.FindAllStringSubmatch(src, -1) {
		l.clean = append(l.clean, unquote(t[1]))
	}
	for _, t := range noLintsRe.FindAllStringSubmatch(src, -1) {
		for _, s := range litRe.FindAllStringSubmatch(t[1], -1) {
			l.clean = append(l.clean, unquote(s[1]))
		}
	}

	// `assert_good_and_bad_suggestions` lists every correction the linter is
	// allowed to offer, so each one is a further example of the same rule.
	for _, t := range goodRe.FindAllStringSubmatch(src, -1) {
		for _, good := range litRe.FindAllStringSubmatch(t[2], -1) {
			l.tests = append(l.tests, example{unquote(t[1]), unquote(good[1])})
			// Every one of them is acceptable text, so a rule that fires on
			// one is wrong even though another correction was derived from it.
			// `InTimeFromNow` will take either `in three years` or `three years
			// from now`, and the swap built from the first rewrites the second.
			l.clean = append(l.clean, unquote(good[1]))
		}
	}

	return l, ""
}

func unquote(s string) string {
	if out, err := strconv.Unquote(`"` + s + `"`); err == nil {
		return out
	}
	return s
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
	fmt.Fprintf(os.Stderr, "rustgen: %v\n", err)
	os.Exit(1)
}
