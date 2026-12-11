// Command weircheck runs Harper's own test cases against the generated Vale
// style.
//
// Each `test` line in a .weir file is an input and the text Harper produces
// from it. The port is only faithful if Vale, given the generated rule, offers
// a fix that turns the one into the other -- so that is what this checks,
// by running Vale itself rather than by reimplementing the matching.
//
// Usage:
//
//	weircheck -dir /path/to/weir_rules -styles /path/to/styles -style Harper
package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"

	"github.com/errata-ai/harper/internal/weir"
)

// alert mirrors the fields of Vale's JSON output that a fix needs.
type alert struct {
	Check  string `json:"Check"`
	Line   int    `json:"Line"`
	Span   []int  `json:"Span"`
	Match  string `json:"Match"`
	Action struct {
		Name   string   `json:"Name"`
		Params []string `json:"Params"`
	} `json:"Action"`
}

// testCase is one weir example, tied to the line it occupies in the document
// handed to Vale.
type testCase struct {
	rule string
	// check is the Vale rule the example belongs to, which is the group's
	// name when several weir rules were merged into one file.
	check string
	in    string
	out   string
	// cur is the example with the corrections of earlier rounds applied.
	cur string
	// allows marks a case that must not trigger the rule at all.
	allows bool
	line   int
}

func main() {
	dir := flag.String("dir", "", "directory of .weir files (required)")
	styles := flag.String("styles", "", "StylesPath to lint with (required)")
	style := flag.String("style", "Harper", "style name within StylesPath")
	bin := flag.String("vale", "vale", "vale binary to run")
	verbose := flag.Bool("v", false, "print every failing case")
	limit := flag.Int("limit", 25, "how many failures to print without -v")
	flag.Parse()

	if *dir == "" || *styles == "" {
		fmt.Fprintln(os.Stderr, "error: -dir and -styles are required")
		os.Exit(2)
	}

	// The config is written into a temporary directory, so a relative
	// StylesPath there would point somewhere else entirely.
	stylesPath, err := filepath.Abs(*styles)
	if err != nil {
		fatal(err)
	}

	cases, err := collect(*dir, filepath.Join(stylesPath, *style))
	if err != nil {
		fatal(err)
	}
	if len(cases) == 0 {
		fatal(fmt.Errorf("no test cases found; was the style generated?"))
	}

	work, err := os.MkdirTemp("", "weircheck")
	if err != nil {
		fatal(err)
	}
	defer func() { _ = os.RemoveAll(work) }()

	doc, err := write(work, stylesPath, *style, cases)
	if err != nil {
		fatal(err)
	}

	alerts, err := lint(*bin, work, doc)
	if err != nil {
		fatal(err)
	}

	// Harper applies a correction and lints again until nothing is left, so
	// an example can need more than one round.
	for round := 1; round < maxRounds && advance(cases, alerts); round++ {
		if doc, err = write(work, stylesPath, *style, cases); err != nil {
			fatal(err)
		}
		if alerts, err = lint(*bin, work, doc); err != nil {
			fatal(err)
		}
	}

	report(cases, alerts, *verbose, *limit)
}

// maxRounds caps how many times an example is corrected and linted again.
const maxRounds = 4

// advance applies a round's corrections to the examples it does not yet
// settle, and reports whether any moved.
func advance(cases []*testCase, alerts []alert) bool {
	byLine := map[int][]alert{}
	for _, a := range alerts {
		byLine[a.Line] = append(byLine[a.Line], a)
	}

	moved := false
	for _, c := range cases {
		hits := forRule(byLine[c.line], c.rule, c.check)
		if c.allows || len(hits) == 0 || settles(c, hits) {
			continue
		}
		if got := apply(c.cur, hits, 0); got != c.cur {
			c.cur = got
			moved = true
		}
	}
	return moved
}

// settles reports whether one of the corrections offered gives Harper's
// output.
func settles(c *testCase, hits []alert) bool {
	most := maxParams(hits)
	for opt := 0; opt < most; opt++ {
		if apply(c.cur, hits, opt) == c.out {
			return true
		}
	}

	// Two findings on a line can each want a different one of their
	// corrections; a few are few enough to try every pairing.
	combos := 1
	for range hits {
		if combos *= most; combos > maxCombos {
			return false
		}
	}
	for n := 0; n < combos; n++ {
		choose := func(i int) int {
			pick := n
			for ; i > 0; i-- {
				pick /= most
			}
			return pick % most
		}
		if applyEach(c.cur, hits, choose) == c.out {
			return true
		}
	}
	return false
}

// maxCombos caps how many pairings of corrections are tried on one line.
const maxCombos = 256

// collect reads every rule that produced a Vale rule and returns its examples.
//
// Rules that weirgen skipped are left out rather than counted as failures:
// they are a known gap, and folding them in here would hide movement in the
// cases that the port actually claims to handle.
func collect(dir, style string) ([]*testCase, error) {
	var out []*testCase

	err := filepath.Walk(dir, func(p string, info os.FileInfo, werr error) error {
		if werr != nil || info.IsDir() || filepath.Ext(p) != ".weir" {
			return werr
		}

		rule, perr := weir.ParseFile(p)
		if perr != nil {
			return nil //nolint:nilerr // a parse failure is weirgen's to report
		}
		if !generated(style, rule.Name) {
			return nil
		}

		// Rules inside a directory are merged and published under that
		// directory's name, so that is the check that fires for them.
		check := rule.Name
		if parent := filepath.Base(filepath.Dir(p)); parent != filepath.Base(dir) {
			check = parent
		}

		for _, t := range rule.Tests {
			out = append(out, &testCase{
				rule: rule.Name, check: check,
				in: t.In, out: t.Out, allows: t.Allows,
			})
		}
		return nil
	})

	return out, err
}

// generated reports whether a rule made it into the style, under either its own
// name or its directory's.
func generated(style, name string) bool {
	if _, err := os.Stat(filepath.Join(style, name+".yml")); err == nil {
		return true
	}

	// Grouped rules are merged into one file named for the directory, so the
	// rule's own name will not be found. Fall back to any file mentioning it.
	matches, _ := filepath.Glob(filepath.Join(style, "*.yml"))
	for _, m := range matches {
		if strings.EqualFold(filepath.Base(m), name+".yml") {
			return true
		}
	}
	return false
}

// write lays out the config and the document, one case per paragraph so that
// line numbers map back to cases and no rule sees two cases as one sentence.
func write(work, styles, style string, cases []*testCase) (string, error) {
	ini := fmt.Sprintf(
		"StylesPath = %s\nMinAlertLevel = suggestion\n\n[*.md]\nBasedOnStyles = %s\n",
		styles, style)

	if err := os.WriteFile(
		filepath.Join(work, ".vale.ini"), []byte(ini), 0o600); err != nil {
		return "", err
	}

	var b strings.Builder
	line := 1
	for _, c := range cases {
		// Newlines inside a case would break the line mapping.
		c.in = strings.ReplaceAll(c.in, "\n", " ")
		c.out = strings.ReplaceAll(c.out, "\n", " ")

		if c.cur == "" {
			c.cur = c.in
		}

		c.line = line
		b.WriteString(c.cur)
		b.WriteString("\n\n")
		line += 2
	}

	doc := filepath.Join(work, "cases.md")

	return doc, os.WriteFile(doc, []byte(b.String()), 0o600)
}

func lint(bin, work, doc string) ([]alert, error) {
	cmd := exec.Command(bin, "--output=JSON", "--no-exit", doc)
	cmd.Dir = work

	out, err := cmd.Output()
	if err != nil {
		var ee *exec.ExitError
		if errors.As(err, &ee) && len(ee.Stderr) > 0 {
			return nil, fmt.Errorf("running vale: %w: %s",
				err, strings.TrimSpace(string(ee.Stderr)))
		}
		return nil, fmt.Errorf("running vale: %w", err)
	}

	var byFile map[string][]alert
	if err = json.Unmarshal(out, &byFile); err != nil {
		return nil, fmt.Errorf("parsing vale output: %w", err)
	}

	var all []alert
	for _, v := range byFile {
		all = append(all, v...)
	}
	return all, nil
}

// apply rewrites a line using the alerts that landed on it.
//
// Spans are 1-based rune columns, so the work is done in runes; alerts are
// applied right to left so that earlier spans stay valid.
func apply(text string, alerts []alert, opt int) string {
	return applyEach(text, alerts, func(int) int { return opt })
}

// applyEach is apply with a correction chosen for each alert, counted from
// the right.
func applyEach(text string, alerts []alert, choose func(i int) int) string {
	sort.Slice(alerts, func(i, j int) bool {
		return alerts[i].Span[0] > alerts[j].Span[0]
	})

	runes := []rune(text)

	// Two rules can flag overlapping text. Applying both splices one
	// replacement into the middle of the other and produces a string neither
	// rule proposed, so later overlaps are dropped.
	last := len(runes) + 1
	for i, a := range alerts {
		if a.Action.Name != "replace" || len(a.Action.Params) == 0 {
			continue
		}
		if len(a.Span) != 2 || a.Span[0] < 1 || a.Span[1] > len(runes) {
			continue
		}
		if a.Span[1] >= last {
			continue
		}
		last = a.Span[0]

		// A rule can offer several corrections and Harper's example shows one
		// of them, not necessarily the first, so the caller sweeps the options.
		pick := choose(i)
		if pick >= len(a.Action.Params) {
			pick = 0
		}
		runes = append(runes[:a.Span[0]-1],
			append([]rune(a.Action.Params[pick]), runes[a.Span[1]:]...)...)
	}

	return string(runes)
}

func report(cases []*testCase, alerts []alert, verbose bool, limit int) {
	byLine := map[int][]alert{}
	for _, a := range alerts {
		byLine[a.Line] = append(byLine[a.Line], a)
	}

	var (
		pass, fail int
		failures   []string
		byRule     = map[string]int{}
	)

	for _, c := range cases {
		// Judge only the rule the example belongs to. A sentence written to
		// exercise one rule routinely trips others, and blaming this rule for
		// their output measures rule interaction rather than the port.
		hits := forRule(byLine[c.line], c.rule, c.check)

		var got string
		switch {
		case c.allows:
			// An `allows` case must not be flagged at all; the text is beside
			// the point.
			if len(hits) == 0 {
				pass++
				continue
			}
			got = fmt.Sprintf("flagged by %s", hits[0].Check)
		default:
			// Any offered correction that reproduces Harper's output counts:
			// Vale presents them all, and the example names just one.
			if settles(c, hits) {
				pass++
				continue
			}
			got = apply(c.cur, hits, 0)
		}

		fail++
		byRule[c.rule]++
		failures = append(failures, fmt.Sprintf(
			"  %s\n    in:   %q\n    want: %q\n    got:  %q", c.rule, c.in, c.out, got))
	}

	total := pass + fail
	fmt.Printf("%d/%d cases pass (%.1f%%), %d fail\n\n",
		pass, total, float64(pass)/float64(total)*100, fail)

	if fail == 0 {
		return
	}

	shown := failures
	if !verbose && len(shown) > limit {
		shown = shown[:limit]
	}
	for _, f := range shown {
		fmt.Println(f)
	}
	if len(shown) < len(failures) {
		fmt.Printf("\n... and %d more (-v for all)\n", len(failures)-len(shown))
	}

	fmt.Println("\nfailures by rule:")
	for _, r := range topRules(byRule, 15) {
		fmt.Printf("  %-40s %3d\n", r, byRule[r])
	}
}

// forRule narrows a line's alerts to the rule under test.
//
// Harper's examples assert one rule's behaviour, but a sentence chosen to
// exercise it often trips others too -- "a ok" draws both AOkHyphen and a rule
// expanding "ok" to "okay". Judging the case on whichever alert happened to
// win would measure rule interaction, not the port.
//
// Grouped rules are published under their directory's name, so when nothing
// matches by name the line's alerts are used as they are.
func forRule(alerts []alert, rule, check string) []alert {
	var out []alert
	for _, a := range alerts {
		name := base(a.Check[strings.LastIndex(a.Check, ".")+1:])
		if strings.EqualFold(name, rule) || strings.EqualFold(name, check) {
			out = append(out, a)
		}
	}
	return out
}

// base strips the suffix the generator adds when one weir rule produces
// several Vale rules -- a numbered sequence branch, or the phrase branch --
// so an alert can still be traced back to the rule it came from.
func base(name string) string {
	name = strings.TrimSuffix(name, "Phrases")
	return strings.TrimRight(name, "0123456789")
}

// maxParams is how many suggestions the widest alert on the line offers, and
// so how many alternatives are worth trying. Always at least one, so a line
// with no alerts is still compared.
func maxParams(alerts []alert) int {
	most := 1
	for _, a := range alerts {
		if n := len(a.Action.Params); n > most {
			most = n
		}
	}
	return most
}

func topRules(m map[string]int, n int) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool {
		if m[keys[i]] != m[keys[j]] {
			return m[keys[i]] > m[keys[j]]
		}
		return keys[i] < keys[j]
	})
	if len(keys) > n {
		keys = keys[:n]
	}
	return keys
}

func fatal(err error) {
	fmt.Fprintf(os.Stderr, "weircheck: %v\n", err)
	os.Exit(1)
}
