// Command oracle compares this Vale style against Harper itself.
//
// weircheck answers "do the rules we ported reproduce their own examples".
// That is a denominator of our choosing: it says nothing about the rules we did
// not port, and Harper's examples are written to show a rule working rather
// than to be representative prose.
//
// This runs both tools over the same arbitrary text and diffs what they report,
// so coverage is measured against everything Harper does.
//
// Usage:
//
//	oracle -harper path/to/harper-cli -vale path/to/vale -styles . -style Harper doc.md
package main

import (
	"bytes"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"
)

// harperLint mirrors harper-cli's `--format json` output.
type harperFile struct {
	File  string       `json:"file"`
	Lints []harperLint `json:"lints"`
}

type harperLint struct {
	Rule        string   `json:"rule"`
	Line        int      `json:"line"`
	Column      int      `json:"column"`
	Message     string   `json:"message"`
	Suggestions []string `json:"suggestions"`
	MatchedText string   `json:"matched_text"`
}

// valeAlert mirrors the fields of Vale's JSON output this needs.
type valeAlert struct {
	Check string `json:"Check"`
	Line  int    `json:"Line"`
	Span  []int  `json:"Span"`
	Match string `json:"Match"`
}

// finding is one reported problem: the line it sits on and the columns it
// covers.
//
// Two tools rarely agree on the exact span -- Harper flags `GB` where a
// generated rule flags `16GB` -- so findings are matched by overlap rather
// than by equality. Requiring the same span counted one finding as both a
// miss and a false positive, which is doubly wrong.
type finding struct {
	line   int
	lo, hi int
}

// overlaps reports whether two findings cover any of the same text.
func (f finding) overlaps(o finding) bool {
	return f.line == o.line && f.lo <= o.hi && o.lo <= f.hi
}

// matchAny finds a counterpart for f among the findings on its line.
func matchAny(f finding, byLine map[int][]finding) (finding, bool) {
	for _, o := range byLine[f.line] {
		if f.overlaps(o) {
			return o, true
		}
	}
	return finding{}, false
}

// index groups findings by line so a counterpart can be looked up cheaply.
func index[T any](m map[finding]T) map[int][]finding {
	out := map[int][]finding{}
	for k := range m {
		out[k.line] = append(out[k.line], k)
	}
	return out
}

// harperCache is where -cache keeps Harper's output.
var harperCache string

// harperCached is whether Harper's output was read from the cache.
var harperCached bool

func main() {
	harper := flag.String("harper", "harper-cli", "harper-cli binary")
	vale := flag.String("vale", "vale", "vale binary")
	styles := flag.String("styles", ".", "StylesPath")
	style := flag.String("style", "Harper", "style name")
	ported := flag.Bool("ported", false,
		"count only Harper rules this style has a counterpart for")
	verbose := flag.Bool("v", false, "list every difference")
	limit := flag.Int("limit", 20, "how many differences to print without -v")
	only := flag.String("rule", "", "list differences for this rule alone")
	accept := flag.String("accepted", "accepted.tsv",
		"findings this style keeps even though Harper does not make them")
	flag.StringVar(&harperCache, "cache", "",
		"file to keep Harper's output in; delete it when Harper or the corpus changes")
	flag.Parse()

	if flag.NArg() == 0 {
		fmt.Fprintln(os.Stderr, "error: give one or more files to compare on")
		os.Exit(2)
	}

	// A missing file is not an empty one: without this the run reports 0/0/0
	// and reads like a result rather than a mistake.
	for _, f := range flag.Args() {
		if _, err := os.Stat(f); err != nil {
			fatal(err)
		}
	}

	// The style is assembled somewhere temporary: it is two directories plus
	// a dictionary, and leaving that lying in the repo makes it look like a
	// third place rules live.
	stylesPath, cleanup, err := assemble(*styles, *style)
	if err != nil {
		fatal(err)
	}
	defer cleanup()

	hStart := time.Now()
	hs, err := runHarper(*harper, flag.Args())
	hTook := time.Since(hStart)
	if err != nil {
		fatal(err)
	}

	// Harper runs every rule it has; most of what it reports comes from rules
	// this style never claimed. Restricting to the ones with a counterpart
	// measures how faithful the port is, rather than how much of Harper it
	// covers -- two different questions, and mixing them tells you neither.
	//
	// Only recall is restricted. Judging our alerts against the same subset
	// would call one invented whenever Harper files the same text under a
	// rule that has not been ported: `webscrapping` is a real mistake, and
	// Harper reports it as `SplitWords`. It is agreement either way.
	all := hs
	if *ported {
		have, herr := portedRules(filepath.Join(stylesPath, *style))
		if herr != nil {
			fatal(herr)
		}
		hs = map[finding]harperLint{}
		for k, l := range all {
			if have[strings.ToLower(l.Rule)] {
				hs[k] = l
			}
		}
	}

	vStart := time.Now()
	vs, err := runVale(*vale, stylesPath, *style, flag.Args())
	vTook := time.Since(vStart)
	if err != nil {
		fatal(err)
	}

	// Both tools read the same files, so the numbers are comparable even
	// though neither is a benchmark: one run each, process start-up included,
	// because that is what a user waits for.
	var size int64
	for _, f := range flag.Args() {
		if fi, serr := os.Stat(f); serr == nil {
			size += fi.Size()
		}
	}

	harperTime := fmt.Sprintf("%6.2fs", hTook.Seconds())
	if harperCached {
		// Reading the cache is not Harper's time.
		harperTime = "cached"
	}
	fmt.Printf("harper %s   vale %6.2fs   (%s, one run each)\n\n",
		harperTime, vTook.Seconds(), byteCount(size))

	accepted, err := loadAccepted(*accept)
	if err != nil {
		fatal(err)
	}

	report(hs, all, vs, lines(flag.Args()), accepted, *verbose, *limit, *only)
}

// portedRules names every Harper rule the style has a counterpart for.
//
// One Harper rule can become several Vale rules -- numbered branches, or a
// separate phrase rule -- so the suffixes the generators add are stripped back
// off to recover the original name.
func portedRules(style string) (map[string]bool, error) {
	files, err := filepath.Glob(filepath.Join(style, "*.yml"))
	if err != nil {
		return nil, err
	}

	out := map[string]bool{}
	for _, f := range files {
		name := strings.TrimSuffix(filepath.Base(f), ".yml")
		name = strings.TrimSuffix(name, "Phrases")
		name = strings.TrimRight(name, "0123456789")
		out[strings.ToLower(name)] = true
	}

	if len(out) == 0 {
		return nil, fmt.Errorf("no rules found in %s", style)
	}

	return out, nil
}

// assemble builds a StylesPath from the repository's two rule directories and
// the tagger dictionary, in a temporary place.
//
// Hand-written rules win over generated ones, the same precedence the package
// uses -- a hand-written rule exists because the generated one was wrong.
func assemble(root, style string) (string, func(), error) {
	abs, err := filepath.Abs(root)
	if err != nil {
		return "", func() {}, err
	}

	// Already a StylesPath: use it as it is.
	if _, serr := os.Stat(filepath.Join(abs, style)); serr == nil {
		if _, gerr := os.Stat(filepath.Join(abs, "generated")); gerr != nil {
			return abs, func() {}, nil
		}
	}

	dir, err := os.MkdirTemp("", "oracle-styles")
	if err != nil {
		return "", func() {}, err
	}
	cleanup := func() { _ = os.RemoveAll(dir) }

	dest := filepath.Join(dir, style)
	if err = os.MkdirAll(dest, 0o755); err != nil {
		cleanup()
		return "", func() {}, err
	}

	for _, src := range []string{"generated", style} {
		matches, _ := filepath.Glob(filepath.Join(abs, src, "*.yml"))
		for _, m := range matches {
			data, rerr := os.ReadFile(m)
			if rerr != nil {
				cleanup()
				return "", func() {}, rerr
			}
			if werr := os.WriteFile(
				filepath.Join(dest, filepath.Base(m)), data, 0o600); werr != nil {
				cleanup()
				return "", func() {}, werr
			}
		}
	}

	// The modules the script rules import, generated and hand-written.
	lib := filepath.Join(dest, "lib")
	if err = os.MkdirAll(lib, 0o755); err != nil {
		cleanup()
		return "", func() {}, err
	}
	for _, src := range []string{"generated", style} {
		matches, _ := filepath.Glob(filepath.Join(abs, src, "lib", "*.tengo"))
		for _, m := range matches {
			data, rerr := os.ReadFile(m)
			if rerr != nil {
				cleanup()
				return "", func() {}, rerr
			}
			if werr := os.WriteFile(
				filepath.Join(lib, filepath.Base(m)), data, 0o600); werr != nil {
				cleanup()
				return "", func() {}, werr
			}
		}
	}

	// The tagger dictionary, where Vale looks for one.
	dict := filepath.Join(abs, "generated", "harper.dict")
	if data, rerr := os.ReadFile(dict); rerr == nil {
		dicts := filepath.Join(dir, "config", "dictionaries")
		if err = os.MkdirAll(dicts, 0o755); err != nil {
			cleanup()
			return "", func() {}, err
		}
		if err = os.WriteFile(
			filepath.Join(dicts, "harper.dict"), data, 0o600); err != nil {
			cleanup()
			return "", func() {}, err
		}
	}

	return dir, cleanup, nil
}

func runHarper(bin string, files []string) (map[finding]harperLint, error) {
	// Spelling is left to Vale's own check, so Harper's is switched off.
	args := append([]string{"lint", "--format", "json", "--ignore", "SpellCheck"}, files...)

	// Harper's answer only changes with Harper or the corpus, and asking for
	// it is most of a run. -cache keeps it between runs.
	out, err := os.ReadFile(harperCache)
	harperCached = harperCache != "" && err == nil
	if !harperCached {
		out, err = exec.Command(bin, args...).Output()
		if err != nil {
			// harper-cli exits non-zero when it finds lints, which is the
			// normal case here; only an empty result means it truly failed.
			if len(out) == 0 {
				return nil, fmt.Errorf("running harper: %w%s", err, stderrOf(err))
			}
		}
		if harperCache != "" {
			if werr := os.WriteFile(harperCache, out, 0o600); werr != nil {
				return nil, werr
			}
		}
	}

	// harper-cli prints diagnostics on stdout ahead of the report, so the JSON
	// starts at the first array bracket rather than at byte zero.
	if i := bytes.IndexByte(out, '['); i > 0 {
		out = out[i:]
	}

	var results []harperFile
	if jerr := json.Unmarshal(out, &results); jerr != nil {
		return nil, fmt.Errorf("parsing harper output: %w", jerr)
	}

	found := map[finding]harperLint{}
	for _, f := range results {
		for _, l := range f.Lints {
			lo := l.Column
			found[finding{l.Line, lo, lo + len([]rune(l.MatchedText)) - 1}] = l
		}
	}
	return found, nil
}

func runVale(bin, styles, style string, files []string) (map[finding]valeAlert, error) {
	work, err := os.MkdirTemp("", "oracle")
	if err != nil {
		return nil, err
	}
	defer func() { _ = os.RemoveAll(work) }()

	ini := fmt.Sprintf(
		"StylesPath = %s\nMinAlertLevel = suggestion\n\n[*]\nBasedOnStyles = %s\n",
		styles, style)
	if werr := os.WriteFile(
		filepath.Join(work, ".vale.ini"), []byte(ini), 0o600); werr != nil {
		return nil, werr
	}

	args := append([]string{"--output=JSON", "--no-exit",
		"--config", filepath.Join(work, ".vale.ini")}, files...)

	out, err := exec.Command(bin, args...).Output()
	if err != nil {
		return nil, fmt.Errorf("running vale: %w%s", err, stderrOf(err))
	}

	var byFile map[string][]valeAlert
	if jerr := json.Unmarshal(out, &byFile); jerr != nil {
		return nil, fmt.Errorf("parsing vale output: %w", jerr)
	}

	found := map[finding]valeAlert{}
	for _, alerts := range byFile {
		for _, a := range alerts {
			// Vale's own checks run beside any style; they are not the port.
			if !strings.HasPrefix(a.Check, style+".") {
				continue
			}
			lo, hi := 0, 0
			if len(a.Span) > 1 {
				lo, hi = a.Span[0], a.Span[1]
			}
			found[finding{a.Line, lo, hi}] = a
		}
	}
	return found, nil
}

// report prints the comparison.
//
// `hs` is what we are held to for recall, `all` is everything Harper said. The
// two differ only under -ported, and only the second decides whether one of
// our alerts is an invention.
// base strips the trailing digit a numbered sibling carries: the port splits
// one Harper linter into ThenThan1, ThenThan2 where a sequence cannot express
// alternatives of different lengths, but Harper still calls them all ThenThan.
// base resolves one of this style's rule names to the Harper rule it was
// ported from, so the ledger can put what a rule reproduces next to what it
// invents. The two sides are counted under different names: Harper's findings
// arrive under Harper's rule name, ours under the file we wrote.
//
// A rule here is its Harper linter's name plus a suffix -- a family number
// where one Harper rule became several, or a word naming the branch it covers,
// as in `ThereIsAgreementContracted`. So the Harper name is the longest of
// Harper's own rule names that this one starts with.
//
// Trimming digits alone was the old rule, and it silently scored every
// word-suffixed rule as reproducing nothing: `ThereIsAgreementPluralBe`
// reported 0 kept against 1 invented, a net -1 on a rule whose family
// reproduces 52 of Harper's findings. That reads as a rule to delete, which is
// the mistake the ledger exists to prevent.
//
// Where a Harper rule became several rules here, the family's whole count is
// attributed to each member that invents something. That overstates a single
// member, but the alternative is the -1 above: Harper does not report which of
// our rules its finding corresponds to, so there is nothing finer to divide.
func base(name string, matched map[string]int) string {
	if _, ok := matched[name]; ok {
		return name
	}
	best := ""
	for rule := range matched {
		if strings.HasPrefix(name, rule) && len(rule) > len(best) {
			best = rule
		}
	}
	if best != "" {
		return best
	}
	return strings.TrimRight(name, "0123456789")
}

func report(hs, all map[finding]harperLint, vs map[finding]valeAlert, src []string, accepted map[acceptKey]string, verbose bool, limit int, only string) {
	var (
		both    int
		missed  []harperLint
		extra   []valeAlert
		byRule  = map[string]int{}
		matched = map[string]int{}
	)

	vIdx, hIdx := index(vs), index(all)

	for k, l := range hs {
		if _, ok := matchAny(k, vIdx); ok {
			both++
			matched[l.Rule]++
			continue
		}
		missed = append(missed, l)
		byRule[l.Rule]++
	}
	noisy := map[string]int{}
	var kept []valeAlert
	for k, a := range vs {
		if _, ok := matchAny(k, hIdx); ok {
			continue
		}
		if _, ok := accepted[acceptKey{a.Check, exampleAt(src, a.Line)}]; ok {
			kept = append(kept, a)
			continue
		}
		extra = append(extra, a)
		noisy[a.Check]++
	}

	// Recall is how much of Harper we find; precision is how much of what we
	// report Harper agrees with. Recall alone hides a style that flags
	// everything, which scores perfectly on recall and is unusable.
	recall, precision := 0.0, 0.0
	if len(hs) > 0 {
		recall = float64(both) / float64(len(hs)) * 100
	}
	// Accepted findings count against precision like any other: Harper does
	// not agree with them, which is the whole reason they are written down.
	// They are kept out of `invented` because that is the number the port is
	// working to zero, not out of the score.
	if reported := both + len(extra) + len(kept); reported > 0 {
		precision = float64(both) / float64(reported) * 100
	}

	f1 := 0.0
	if precision+recall > 0 {
		f1 = 2 * precision * recall / (precision + recall)
	}

	fmt.Printf("harper findings : %d\n", len(hs))
	fmt.Printf("we reproduced   : %d\n", both)
	fmt.Printf("we missed       : %d\n", len(missed))
	fmt.Printf("we invented     : %d\n", len(extra))
	if len(kept) > 0 {
		fmt.Printf("accepted        : %d  (in %s -- ours to keep, not Harper's to agree with)\n", len(kept), acceptedFile)
	}
	fmt.Println()
	fmt.Printf("recall    %5.1f%%   (of Harper's findings, how many we make)\n", recall)
	fmt.Printf("precision %5.1f%%   (of our findings, how many Harper agrees with)\n", precision)
	fmt.Printf("F1        %5.1f%%\n\n", f1)

	if len(byRule) > 0 {
		fmt.Println("most-missed Harper rules:")
		for _, r := range top(byRule, 12) {
			fmt.Printf("  %-44s %5d\n", r, byRule[r])
		}
	}

	if len(noisy) > 0 {
		fmt.Println("\nour rules Harper never agrees with:")
		for _, r := range top(noisy, 12) {
			fmt.Printf("  %-44s %5d\n", r, noisy[r])
		}
	}

	// A rule's false positives say nothing about its worth on their own. One
	// that invents five findings while reproducing four of Harper's is barely
	// worth having; one that invents five while reproducing eighty is worth
	// keeping and narrowing. Removing a rule judged on its false positives
	// alone is how recall gets traded away by accident, so the two numbers are
	// printed together.
	if len(noisy) > 0 {
		type ledger struct {
			rule           string
			kept, invented int
		}
		var rows []ledger
		for r, n := range noisy {
			_, name, found := strings.Cut(r, ".")
			if !found {
				name = r
			}
			rows = append(rows, ledger{rule: name, kept: matched[base(name, matched)], invented: n})
		}
		slices.SortFunc(rows, func(a, b ledger) int {
			if d := (b.invented - b.kept) - (a.invented - a.kept); d != 0 {
				return d
			}
			return strings.Compare(a.rule, b.rule)
		})

		fmt.Println("\nworst value for money (invented minus reproduced):")
		fmt.Printf("  %-40s %8s %9s %6s\n", "rule", "kept", "invented", "net")
		for i, r := range rows {
			if i >= 12 {
				break
			}
			fmt.Printf("  %-40s %8d %9d %+6d\n",
				r.rule, r.kept, r.invented, r.kept-r.invented)
		}
	}

	// Naming a rule is itself a request to see it, so it implies -v. Working
	// on one rule is the common case, and the whole listing buries it.
	if only != "" {
		verbose = true
		missed = slices.DeleteFunc(missed, func(l harperLint) bool {
			return !strings.EqualFold(l.Rule, only)
		})
		extra = slices.DeleteFunc(extra, func(a valeAlert) bool {
			_, name, _ := strings.Cut(a.Check, ".")
			return !strings.EqualFold(name, only)
		})
	}

	if !verbose {
		return
	}

	fmt.Println("\nmissed findings:")
	shown := missed
	if len(shown) > limit {
		shown = shown[:limit]
	}
	for _, l := range shown {
		fmt.Printf("  %s:%d:%d %q -> %v\n", l.Rule, l.Line, l.Column,
			l.MatchedText, l.Suggestions)
	}

	// The inventions matter as much as the misses: a rule ported from a name
	// rather than from its source fires on text Harper leaves alone, and the
	// text it fired on is the only way to see why.
	fmt.Println("\ninvented findings:")
	sort.Slice(extra, func(i, j int) bool {
		if extra[i].Check != extra[j].Check {
			return extra[i].Check < extra[j].Check
		}
		return extra[i].Line < extra[j].Line
	})
	if len(extra) > limit {
		extra = extra[:limit]
	}
	for _, a := range extra {
		fmt.Printf("  %s:%d %q\n", a.Check, a.Line, a.Match)
	}
}

// byteCount renders a size the way a person would say it.
func byteCount(n int64) string {
	switch {
	case n >= 1<<20:
		return fmt.Sprintf("%.1f MB", float64(n)/(1<<20))
	case n >= 1<<10:
		return fmt.Sprintf("%.0f KB", float64(n)/(1<<10))
	}
	return fmt.Sprintf("%d B", n)
}

func top(m map[string]int, n int) []string {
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

func stderrOf(err error) string {
	var ee *exec.ExitError
	if ok := asExitError(err, &ee); ok && len(ee.Stderr) > 0 {
		return ": " + strings.TrimSpace(string(ee.Stderr))
	}
	return ""
}

func asExitError(err error, target **exec.ExitError) bool {
	if ee, ok := err.(*exec.ExitError); ok { //nolint:errorlint // exact type wanted
		*target = ee
		return true
	}
	return false
}

func fatal(err error) {
	fmt.Fprintf(os.Stderr, "oracle: %v\n", err)
	os.Exit(1)
}

// acceptKey names one accepted divergence: the rule, and the example it fires
// on. The example rather than a line number, which moves when Harper's tests
// change and corpus.txt is regenerated.
type acceptKey struct {
	rule    string
	example string
}

// acceptedFile is only for the report line; the path itself comes from -accepted.
var acceptedFile = "accepted.tsv"

// loadAccepted reads the findings this style makes and keeps.
//
// A missing file is not an error: a port with nothing to declare should not
// have to carry an empty one.
func loadAccepted(path string) (map[acceptKey]string, error) {
	acceptedFile = filepath.Base(path)

	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}

	out := map[acceptKey]string{}
	for i, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		parts := strings.Split(line, "\t")
		if len(parts) < 3 {
			return nil, fmt.Errorf("%s:%d: want rule<TAB>example<TAB>why", path, i+1)
		}
		out[acceptKey{parts[0], strings.TrimSpace(parts[1])}] = parts[2]
	}

	return out, nil
}

// lines reads the text the tools were run over, so a finding can be matched to
// the example it fired on.
func lines(paths []string) []string {
	var out []string
	for _, p := range paths {
		data, err := os.ReadFile(p)
		if err != nil {
			return out
		}
		out = append(out, strings.Split(string(data), "\n")...)
	}
	return out
}

// exampleAt returns the text of a 1-indexed line.
func exampleAt(src []string, line int) string {
	if line < 1 || line > len(src) {
		return ""
	}
	return strings.TrimSpace(src[line-1])
}
