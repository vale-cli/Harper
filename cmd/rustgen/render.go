package main

import (
	"fmt"
	"regexp"
	"sort"
	"strings"

	"github.com/errata-ai/harper/internal/rx"
)

// token is one position in a Vale `sequence`.
type token struct {
	pattern []string
	upos    []string
	any     bool
	target  bool
}

func render(l *linter, toks []token, replacement string) string {
	var b strings.Builder

	fmt.Fprintf(&b, "---\n")
	fmt.Fprintf(&b, "# Generated from Harper's %s linter. Do not edit by hand.\n", l.name)
	fmt.Fprintf(&b, "#\n")
	fmt.Fprintf(&b, "# Harper is Copyright (c) Automattic, Inc. and contributors,\n")
	fmt.Fprintf(&b, "# licensed under the Apache License 2.0.\n")
	fmt.Fprintf(&b, "# https://github.com/Automattic/harper\n")
	if l.description != "" {
		fmt.Fprintf(&b, "#\n# %s\n", wrap(l.description, 74))
	}
	fmt.Fprintf(&b, "extends: sequence\n")
	fmt.Fprintf(&b, "message: %s\n", yamlString(l.message))
	fmt.Fprintf(&b, "level: warning\n")
	fmt.Fprintf(&b, "ignorecase: true\n")
	if taggerModel != "" {
		fmt.Fprintf(&b, "model: %s\n", taggerModel)
	}
	fmt.Fprintf(&b, "matchcase: true\n")
	fmt.Fprintf(&b, "action:\n  name: replace\n  params:\n")
	fmt.Fprintf(&b, "    - %s\n", yamlString(replacement))
	fmt.Fprintf(&b, "tokens:\n")

	for _, t := range toks {
		writeToken(&b, t)
	}

	return b.String()
}

// writeToken renders one position.
func writeToken(b *strings.Builder, t token) {
	if t.any {
		fmt.Fprintf(b, "  - pattern: '\\S+'\n")
		writeTarget(b, t)
		return
	}
	if len(t.upos) > 0 {
		fmt.Fprintf(b, "  - upos: %s\n", strings.Join(t.upos, "|"))
		writeTarget(b, t)
		return
	}

	words := make([]string, 0, len(t.pattern))
	for _, w := range t.pattern {
		words = append(words, regexp.QuoteMeta(w))
	}
	// Longest first: alternation matches leftmost-first, so a shorter word
	// that prefixes a longer one would win and cut the match short.
	sort.Slice(words, func(i, j int) bool {
		if len(words[i]) != len(words[j]) {
			return len(words[i]) > len(words[j])
		}
		return words[i] < words[j]
	})

	fmt.Fprintf(b, "  - pattern: '%s'\n",
		strings.ReplaceAll(strings.Join(words, "|"), "'", "''"))
	writeTarget(b, t)
}

func writeTarget(b *strings.Builder, t token) {
	if t.target {
		fmt.Fprintf(b, "    target: true\n")
	}
}

// phrasePattern escapes a phrase taken from prose so it matches literally.
//
// Test sentences contain punctuation -- `e.g.`, `(sic)` -- which would
// otherwise be read as regex syntax. Runs of whitespace become a gap so a
// wrapped line still matches.
func phrasePattern(phrase string) string {
	parts := strings.Fields(phrase)
	for i, p := range parts {
		parts[i] = regexp.QuoteMeta(p)
	}
	return strings.Join(parts, rx.Gap)
}

// wrap folds a description onto continuation comment lines.
func wrap(s string, width int) string {
	var (
		out  []string
		line string
	)
	for _, w := range strings.Fields(s) {
		if line != "" && len(line)+1+len(w) > width {
			out = append(out, line)
			line = w
			continue
		}
		if line == "" {
			line = w
		} else {
			line += " " + w
		}
	}
	if line != "" {
		out = append(out, line)
	}
	return strings.Join(out, "\n# ")
}

func yamlString(s string) string {
	return `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(s) + `"`
}

// renderSubstitution emits a swap table derived from a linter's examples.
func renderSubstitution(l *linter, swaps [][2]string, matchCase bool) string {
	var b strings.Builder

	fmt.Fprintf(&b, "---\n")
	fmt.Fprintf(&b, "# Generated from Harper's %s linter. Do not edit by hand.\n", l.name)
	fmt.Fprintf(&b, "#\n")
	fmt.Fprintf(&b, "# Harper is Copyright (c) Automattic, Inc. and contributors,\n")
	fmt.Fprintf(&b, "# licensed under the Apache License 2.0.\n")
	fmt.Fprintf(&b, "# https://github.com/Automattic/harper\n")
	fmt.Fprintf(&b, "#\n")
	fmt.Fprintf(&b, "# Built from the phrases the linter's own tests demonstrate, so it\n")
	fmt.Fprintf(&b, "# catches those rather than everything the Rust rule matches.\n")
	if l.description != "" {
		fmt.Fprintf(&b, "#\n# %s\n", wrap(l.description, 74))
	}
	fmt.Fprintf(&b, "extends: substitution\n")
	fmt.Fprintf(&b, "message: %s\n", yamlString(l.message))
	fmt.Fprintf(&b, "level: warning\n")
	fmt.Fprintf(&b, "ignorecase: true\n")
	if matchCase {
		fmt.Fprintf(&b, "matchcase: true\n")
	}
	fmt.Fprintf(&b, "action:\n  name: replace\n")
	fmt.Fprintf(&b, "swap:\n")
	for _, s := range swaps {
		fmt.Fprintf(&b, "  %s: %s\n", yamlString(phrasePattern(s[0])), yamlString(s[1]))
	}

	return b.String()
}

// renderDetect emits a rule that reports a match without suggesting a fix.
func renderDetect(l *linter, toks []token) string {
	var b strings.Builder

	fmt.Fprintf(&b, "---\n")
	fmt.Fprintf(&b, "# Generated from Harper's %s linter. Do not edit by hand.\n", l.name)
	fmt.Fprintf(&b, "#\n")
	fmt.Fprintf(&b, "# Harper is Copyright (c) Automattic, Inc. and contributors,\n")
	fmt.Fprintf(&b, "# licensed under the Apache License 2.0.\n")
	fmt.Fprintf(&b, "# https://github.com/Automattic/harper\n")
	fmt.Fprintf(&b, "#\n")
	fmt.Fprintf(&b, "# Reports the problem without a fix: Harper builds this correction in\n")
	fmt.Fprintf(&b, "# code, from the text it matched, which the rule itself does not record.\n")
	if l.description != "" {
		fmt.Fprintf(&b, "#\n# %s\n", wrap(l.description, 74))
	}
	fmt.Fprintf(&b, "extends: sequence\n")
	fmt.Fprintf(&b, "message: %s\n", yamlString(l.message))
	fmt.Fprintf(&b, "level: warning\n")
	fmt.Fprintf(&b, "ignorecase: true\n")
	if taggerModel != "" {
		fmt.Fprintf(&b, "model: %s\n", taggerModel)
	}
	fmt.Fprintf(&b, "tokens:\n")

	for _, t := range toks {
		writeToken(&b, t)
	}

	return b.String()
}

// holeRe finds a variable a Rust format! string prints, with the backticks
// around it when it has them to itself.
var holeRe = regexp.MustCompile("`\\{([a-z_][a-z0-9_]*)\\}`|\\{([a-z_][a-z0-9_]*)\\}")

// hasHole reports whether a message still names a Rust variable. Vale would
// print the name as written.
func hasHole(msg string) bool {
	return holeRe.MatchString(msg)
}

// fillSwap rewrites the variables in a substitution rule's message as the
// two values Vale has for it: the correction, when the variable is one the
// suggestion is built from, and otherwise the text that matched. Vale quotes
// the correction itself, so that one loses its backticks.
func fillSwap(l *linter) string {
	return holeRe.ReplaceAllStringFunc(l.message, func(hole string) string {
		m := holeRe.FindStringSubmatch(hole)
		name, ticked := m[1], true
		if name == "" {
			name, ticked = m[2], false
		}

		if !regexp.MustCompile(`\b` + name).MatchString(l.fix) {
			return strings.Replace(hole, "{"+name+"}", "%[2]s", 1)
		}
		if ticked {
			return "%[1]s"
		}
		// Part of a longer phrase, which Vale cannot quote around.
		return hole
	})
}
