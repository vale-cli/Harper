// Command corpusgen builds the text the port is measured on.
//
// The corpus is Harper's own examples: every sentence its rules are tested
// against, right and wrong alike. Nothing else would do. A rule's examples are
// the cases its author thought mattered, so a port that reproduces Harper's
// findings on them reproduces the rule; and the wrong sentences are the only
// text where a grammar rule does anything at all, which ordinary prose corpora
// have almost none of.
//
// Each example goes on a line of its own, separated by blank lines, and each
// is given a full stop if it has none. A blank line does not end a sentence in
// plain text -- Vale scopes the whole file and segments across the gap -- so an
// example ending on a bare word ran into its neighbour and matched tokens from
// it. Line numbers stay put as rules are added.
//
// Usage:
//
//	corpusgen -harper path/to/harper -out corpus.txt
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
	"unicode"
)

// literal matches a Rust or weir double-quoted string, escapes included.
var literal = regexp.MustCompile(`"(?:[^"\\]|\\.)*"`)

func main() {
	harper := flag.String("harper", "../harper", "harper checkout to read examples from")
	out := flag.String("out", "corpus.txt", "file to write")
	flag.Parse()

	root := filepath.Join(*harper, "harper-core", "src", "linting")
	if _, err := os.Stat(root); err != nil {
		fmt.Fprintln(os.Stderr, "corpusgen:", err)
		os.Exit(1)
	}

	examples, err := collect(root)
	if err != nil {
		fmt.Fprintln(os.Stderr, "corpusgen:", err)
		os.Exit(1)
	}
	if len(examples) == 0 {
		fmt.Fprintln(os.Stderr, "corpusgen: no examples found under", root)
		os.Exit(1)
	}

	for i, ex := range examples {
		examples[i] = terminate(ex)
	}

	if err = os.WriteFile(*out, []byte(strings.Join(examples, "\n\n")+"\n"), 0o644); err != nil {
		fmt.Fprintln(os.Stderr, "corpusgen:", err)
		os.Exit(1)
	}

	fmt.Printf("%s: %d examples\n", *out, len(examples))
}

// collect gathers every example under root, in a stable order.
//
// Files are visited in sorted order and examples keep the order they appear
// in, so the corpus only changes when Harper's tests do. That matters more
// than it looks: the oracle compares two tools line by line, and a corpus that
// reshuffled itself would make every measurement incomparable to the last.
func collect(root string) ([]string, error) {
	var paths []string

	err := filepath.Walk(root, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		if ext := filepath.Ext(path); ext == ".rs" || ext == ".weir" {
			paths = append(paths, path)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	sort.Strings(paths)

	var (
		examples []string
		seen     = map[string]bool{}
	)
	for _, path := range paths {
		data, rerr := os.ReadFile(path)
		if rerr != nil {
			return nil, rerr
		}
		for _, ex := range extract(string(data), filepath.Ext(path)) {
			if seen[ex] {
				continue
			}
			seen[ex] = true
			examples = append(examples, ex)
		}
	}

	return examples, nil
}

// extract pulls the examples out of one file.
//
// A .weir rule states them outright, on lines that begin with `test`. A Rust
// linter states them as arguments to its assertions, which is why the whole
// test module is scanned rather than any one call: `assert_lint_count`,
// `assert_suggestion_result` and their siblings all take the sentence first,
// and new ones keep appearing.
func extract(src, ext string) []string {
	var found []string

	if ext == ".weir" {
		for _, line := range strings.Split(src, "\n") {
			if !strings.HasPrefix(strings.TrimSpace(line), "test ") {
				continue
			}
			for _, s := range literal.FindAllString(line, -1) {
				found = append(found, s)
			}
		}
	} else {
		tests := strings.Index(src, "mod tests")
		if tests < 0 {
			return nil
		}
		for _, s := range literal.FindAllString(src[tests:], -1) {
			found = append(found, s)
		}
	}

	var out []string
	for _, raw := range found {
		if ex, ok := prose(raw); ok {
			out = append(out, ex)
		}
	}

	return out
}

// prose unquotes a literal and reports whether it is a sentence to lint.
//
// Test modules are full of strings that are not examples: rule names, tags,
// single words used as flags. A literal has to hold a letter and survive
// unquoting on one line to count -- an embedded newline would split one
// example across two lines of the corpus and put the two tools' line numbers
// permanently out of step.
func prose(raw string) (string, bool) {
	s, err := strconv.Unquote(raw)
	if err != nil || strings.ContainsAny(s, "\n\r") {
		return "", false
	}

	s = strings.TrimSpace(s)
	if len(s) < 4 {
		return "", false
	}

	letters := 0
	for _, r := range s {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') {
			letters++
		}
	}

	return s, letters >= 3
}

// terminate gives an example a full stop when it ends on a bare word.
//
// Without one, Vale's segmentation carries the sentence past the blank line
// into the next example and matches tokens from it -- a sequence ending in a
// negated token was satisfied by the neighbour's first word. Harper reads the
// two as separate sentences either way, so the disagreement was the harness's,
// not the port's.
func terminate(s string) string {
	t := strings.TrimRight(s, " \t")

	// Look past a closing quote or bracket: `she said "no thanks"`.
	r := []rune(t)
	i := len(r) - 1
	for i >= 0 && strings.ContainsRune(`"')]}`+"’”", r[i]) {
		i--
	}
	if i < 0 || !unicode.IsLetter(r[i]) && !unicode.IsDigit(r[i]) {
		return t
	}
	return t + "."
}
