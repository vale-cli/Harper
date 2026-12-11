// Command mapgen compiles Harper's table-driven linters into Vale rules.
//
// About a quarter of Harper's linters are not chains or weir expressions but
// rows in a table: a wrong phrase and the right one. Four files hold them --
// closed compounds, initialisms, phrase sets and proper nouns -- and each row
// names its own rule. A row is already a `substitution`, so nothing here
// needs the tagger or the linter's tests.
//
// Usage:
//
//	mapgen -dir /path/to/harper-core/src/linting -out generated
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/errata-ai/harper/internal/rx"
)

// rule is one table row reduced to what a Vale rule needs.
type rule struct {
	name        string
	source      string
	description string
	message     string
	// swaps maps a wrong phrase to its corrections, in table order.
	swaps [][2]string
	// matchCase carries the case of the matched text onto the correction.
	// Proper nouns turn it off: their correction is the canonical case.
	matchCase bool
}

func main() {
	dir := flag.String("dir", "", "harper-core/src/linting directory (required)")
	out := flag.String("out", "generated", "directory to write generated rules to")
	hand := flag.String("hand", "Harper",
		"directory of hand-written rules, which are never generated over")
	dry := flag.Bool("n", false, "report what would be written, without writing")
	flag.Parse()

	if *dir == "" {
		fmt.Fprintln(os.Stderr, "error: -dir is required")
		os.Exit(2)
	}

	var rules []rule
	for _, load := range []func(string) ([]rule, error){
		closedCompounds, initialisms, phraseSets, properNouns,
	} {
		got, err := load(*dir)
		if err != nil {
			fatal(err)
		}
		rules = append(rules, got...)
	}

	written := 0
	for _, r := range rules {
		if _, err := os.Stat(filepath.Join(*hand, r.name+".yml")); err == nil {
			continue
		}
		written++
		if *dry {
			continue
		}
		dest := filepath.Join(*out, r.name+".yml")
		if err := os.WriteFile(dest, []byte(render(r)), 0o644); err != nil {
			fatal(err)
		}
	}

	fmt.Printf("%d table rules compiled\n", written)
}

var (
	compoundRe = regexp.MustCompile(
		`(?m)^\s*"(\w+)"\s*=>\s*\(&\[((?:[^\]"]|"(?:[^"\\]|\\.)*")*)\]\[\.\.\],\s*"((?:[^"\\]|\\.)*)"\)`)
	initialismRe = regexp.MustCompile(
		`(?m)^\s*"(\w+)"\s*=>\s*\("((?:[^"\\]|\\.)*)",\s*&\[((?:[^\]"]|"(?:[^"\\]|\\.)*")*)\]\)`)
	entryRe   = regexp.MustCompile(`(?m)^\s*"(\w+)"\s*=>\s*\(\s*$`)
	literalRe = regexp.MustCompile(`"((?:[^"\\]|\\.)*)"`)
	manyRe    = regexp.MustCompile(
		`(?s)\(\s*&\[((?:[^\]"]|"(?:[^"\\]|\\.)*")*)\],\s*&\[((?:[^\]"]|"(?:[^"\\]|\\.)*")*)\]\s*\)`)
)

// closedCompounds reads `"Name" => (&["bad", ...][..], "good")` rows.
func closedCompounds(dir string) ([]rule, error) {
	src, err := os.ReadFile(filepath.Join(dir, "closed_compounds.rs"))
	if err != nil {
		return nil, err
	}

	var out []rule
	for _, m := range compoundRe.FindAllStringSubmatch(tableOf(string(src)), -1) {
		good := unquote(m[3])
		r := rule{
			name:        m[1],
			source:      "closed compound",
			message:     fmt.Sprintf("Did you mean the closed compound `%s`?", good),
			description: fmt.Sprintf("Looks for incorrect spacing inside the closed compound `%s`.", good),
			matchCase:   true,
		}
		for _, bad := range literals(m[2]) {
			r.swaps = append(r.swaps, [2]string{bad, good})
		}
		out = append(out, r)
	}
	return out, nonEmpty(out, "closed_compounds.rs")
}

// initialisms reads `"Name" => ("abbr", &["expansion", ...])` rows.
func initialisms(dir string) ([]rule, error) {
	src, err := os.ReadFile(filepath.Join(dir, "initialisms.rs"))
	if err != nil {
		return nil, err
	}

	var out []rule
	for _, m := range initialismRe.FindAllStringSubmatch(tableOf(string(src)), -1) {
		// Harper lowers the expansion and re-cases only its first letter.
		expansions := literals(m[3])
		for i, e := range expansions {
			expansions[i] = strings.ToLower(e)
		}
		out = append(out, rule{
			name:        m[1],
			source:      "initialism",
			message:     "Try expanding this initialism.",
			description: "Expands an initialism into the phrase it stands for.",
			swaps:       [][2]string{{unquote(m[2]), strings.Join(expansions, "|")}},
			matchCase:   true,
		})
	}
	return out, nonEmpty(out, "initialisms.rs")
}

// phraseSets reads the two tables in phrase_set_corrections: one wrong form to
// one right form, and several of each.
func phraseSets(dir string) ([]rule, error) {
	raw, err := os.ReadFile(filepath.Join(dir, "phrase_set_corrections", "mod.rs"))
	if err != nil {
		return nil, err
	}
	src := tableOf(string(raw))

	split := strings.Index(src, "add_many_to_many_mappings!(group")
	if split < 0 {
		return nil, fmt.Errorf("phrase_set_corrections: no many-to-many table")
	}

	var out []rule
	for i, table := range []string{src[:split], src[split:]} {
		locs := entryRe.FindAllStringSubmatchIndex(table, -1)
		for j, loc := range locs {
			end := len(table)
			if j+1 < len(locs) {
				end = locs[j+1][0]
			}
			body := table[loc[1]:end]

			// The pairs sit in the entry's first bracket; the message and
			// description are the two literals after it closes.
			closeAt := closing(body)
			if closeAt < 0 {
				return nil, fmt.Errorf("phrase_set_corrections: %s has no pair list",
					table[loc[2]:loc[3]])
			}
			pairs, rest := body[:closeAt], literals(body[closeAt:])
			if len(rest) < 2 {
				return nil, fmt.Errorf("phrase_set_corrections: %s has no message",
					table[loc[2]:loc[3]])
			}

			r := rule{
				name:        table[loc[2]:loc[3]],
				source:      "phrase set",
				message:     rest[0],
				description: rest[1],
				matchCase:   true,
			}
			if i == 0 {
				lits := literals(pairs)
				for k := 0; k+1 < len(lits); k += 2 {
					r.swaps = append(r.swaps, [2]string{lits[k], lits[k+1]})
				}
			} else {
				for _, m := range manyRe.FindAllStringSubmatch(pairs, -1) {
					good := strings.Join(literals(m[2]), "|")
					for _, bad := range literals(m[1]) {
						r.swaps = append(r.swaps, [2]string{bad, good})
					}
				}
			}
			if len(r.swaps) == 0 {
				return nil, fmt.Errorf("phrase_set_corrections: %s has no pairs", r.name)
			}
			out = append(out, r)
		}
	}
	return out, nonEmpty(out, "phrase_set_corrections")
}

// properNouns reads proper_noun_rules.json: each rule is a list of canonical
// spellings, flagged when their case differs.
func properNouns(dir string) ([]rule, error) {
	raw, err := os.ReadFile(filepath.Join(dir, "..", "..", "proper_noun_rules.json"))
	if err != nil {
		return nil, err
	}

	var table map[string]struct {
		Canonical   []string `json:"canonical"`
		Description string   `json:"description"`
	}
	if err = json.Unmarshal(raw, &table); err != nil {
		return nil, err
	}

	var out []rule
	for name, entry := range table {
		r := rule{
			name:        name,
			source:      "proper noun",
			message:     entry.Description,
			description: entry.Description,
		}
		for _, c := range entry.Canonical {
			r.swaps = append(r.swaps, [2]string{c, c})
		}
		out = append(out, r)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].name < out[j].name })
	return out, nonEmpty(out, "proper_noun_rules.json")
}

var commentRe = regexp.MustCompile(`(?m)(^|[\s,])//.*$`)

// tableOf drops a file's tests and comments, whose strings would read as rows.
func tableOf(src string) string {
	// phrase_set_corrections keeps its tests in another file, and says so
	// with the same attribute at the top of this one.
	if i := strings.Index(src, "#[cfg(test)]\nmod tests {"); i >= 0 {
		src = src[:i]
	}
	return commentRe.ReplaceAllString(src, "$1")
}

// closing finds the `]` that ends the first top-level `&[` in s, skipping
// string literals.
func closing(s string) int {
	depth, inStr := 0, false
	for i := 0; i < len(s); i++ {
		switch c := s[i]; {
		case inStr:
			switch c {
			case '\\':
				i++
			case '"':
				inStr = false
			}
		case c == '"':
			inStr = true
		case c == '[':
			depth++
		case c == ']':
			depth--
			if depth == 0 {
				return i
			}
		}
	}
	return -1
}

func literals(s string) []string {
	var out []string
	for _, m := range literalRe.FindAllStringSubmatch(s, -1) {
		out = append(out, unquote(m[1]))
	}
	return out
}

// unquote resolves the escapes a Rust string literal uses in these tables.
func unquote(s string) string {
	return strings.NewReplacer(`\"`, `"`, `\'`, `'`, `\\`, `\`).Replace(s)
}

func nonEmpty(rules []rule, file string) error {
	if len(rules) == 0 {
		return fmt.Errorf("%s: no rows found", file)
	}
	return nil
}

// pattern turns a wrong phrase into the regex Vale matches it with.
//
// Harper matches tokens, so a phrase never matches inside a longer word or
// ahead of a possessive; the lookarounds say the same to a regex.
//
// `bare` is set for a `nonword` rule, where Vale adds no boundaries of its own.
func pattern(phrase string, bare bool) string {
	var b strings.Builder

	if first, _ := utf8.DecodeRuneInString(phrase); bare && isWordRune(first) {
		b.WriteString(`\b`)
	}
	for i, word := range strings.Fields(phrase) {
		if i > 0 {
			b.WriteString(rx.Gap)
		}
		b.WriteString(regexp.QuoteMeta(word))
	}
	if last, _ := utf8.DecodeLastRuneInString(phrase); isWordRune(last) {
		if bare {
			b.WriteString(`\b`)
		}
		b.WriteString(`(?!['\x{2019}]s\b|-\w)`)
	}
	return b.String()
}

func isWordRune(r rune) bool {
	return r == '_' || unicode.IsLetter(r) || unicode.IsDigit(r)
}

// nonword reports whether a phrase starts or ends off a word character, where
// the `\b` Vale wraps a token in never matches.
func nonword(swaps [][2]string) bool {
	for _, s := range swaps {
		first, _ := utf8.DecodeRuneInString(s[0])
		last, _ := utf8.DecodeLastRuneInString(s[0])
		if !isWordRune(first) || !isWordRune(last) {
			return true
		}
	}
	return false
}

func render(r rule) string {
	var b strings.Builder

	fmt.Fprintf(&b, "---\n")
	fmt.Fprintf(&b, "# Generated from Harper's %s %s. Do not edit by hand.\n", r.name, r.source)
	fmt.Fprintf(&b, "#\n")
	fmt.Fprintf(&b, "# Harper is Copyright (c) Automattic, Inc. and contributors,\n")
	fmt.Fprintf(&b, "# licensed under the Apache License 2.0.\n")
	fmt.Fprintf(&b, "# https://github.com/Automattic/harper\n")
	if r.description != "" {
		fmt.Fprintf(&b, "#\n# %s\n", strings.ReplaceAll(r.description, "\n", " "))
	}
	fmt.Fprintf(&b, "extends: substitution\n")
	fmt.Fprintf(&b, "message: %s\n", yamlString(rx.Message(r.message)))
	fmt.Fprintf(&b, "level: warning\n")
	fmt.Fprintf(&b, "ignorecase: true\n")
	if r.matchCase {
		fmt.Fprintf(&b, "matchcase: true\n")
	}
	bare := nonword(r.swaps)
	if bare {
		fmt.Fprintf(&b, "nonword: true\n")
	}
	fmt.Fprintf(&b, "action:\n  name: replace\n")
	fmt.Fprintf(&b, "swap:\n")
	for _, s := range mergeSwaps(r.swaps) {
		fmt.Fprintf(&b, "  %s: %s\n", yamlString(pattern(s[0], bare)), yamlString(s[1]))
	}

	return b.String()
}

// mergeSwaps joins the corrections of a wrong form the table lists twice:
// Harper offers both, and a YAML mapping cannot repeat a key.
func mergeSwaps(swaps [][2]string) [][2]string {
	at := map[string]int{}
	var out [][2]string
	for _, s := range swaps {
		key := strings.ToLower(s[0])
		if i, ok := at[key]; ok {
			if !strings.Contains("|"+out[i][1]+"|", "|"+s[1]+"|") {
				out[i][1] += "|" + s[1]
			}
			continue
		}
		at[key] = len(out)
		out = append(out, s)
	}
	return out
}

func yamlString(s string) string {
	return `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(s) + `"`
}

func fatal(err error) {
	fmt.Fprintf(os.Stderr, "mapgen: %v\n", err)
	os.Exit(1)
}
