package main

import (
	"fmt"
	"strings"

	"github.com/errata-ai/harper/internal/rx"
	"github.com/errata-ai/harper/internal/weir"
)

// A rule that names a part of speech, negates, or filters inside an
// alternation is not a phrase list. It becomes a `script` rule instead: the
// expression is handed, as written, to the matcher in Harper/lib, which reads
// Harper's tokens and tags.

// renderScript writes r as a script rule.
func renderScript(name string, r *weir.Rule) (string, error) {
	main, ok := r.Main()
	if !ok {
		return "", fmt.Errorf("no main expression")
	}
	becomes := r.Becomes()
	if len(becomes) == 0 {
		return "", fmt.Errorf("no replacement")
	}
	expr, err := resolve(r, main, map[string]bool{})
	if err != nil {
		return "", err
	}

	// Each replacement Harper offers, in its order.
	fixes := make([]string, len(becomes))
	for i, b := range becomes {
		fixes[i] = tengoString(b)
		if r.Var("strategy") != "Exact" {
			fixes[i] = "h.match_case(" + fixes[i] + ", m.text)"
		}
	}
	fix := fixes[0]
	if len(fixes) > 1 {
		fix = "[" + strings.Join(fixes, ", ") + "]"
	}

	var b strings.Builder
	writeHeader(&b, name, r.Var("description"))
	fmt.Fprintf(&b, "extends: script\n")
	fmt.Fprintf(&b, "message: %s\n", yamlString(rx.Message(r.Var("message"))))
	fmt.Fprintf(&b, "level: %s\n", level(r.Var("kind")))
	fmt.Fprintf(&b, "scope: text\n")
	fmt.Fprintf(&b, "timeout: 120\n")
	// What does not change with the block is made once.
	fmt.Fprintf(&b, "setup: |\n")
	fmt.Fprintf(&b, "  h := import(\"Harper/lib/harper\")\n")
	// W is a word and S is whitespace, wherever the expression asks.
	b.WriteString("  W := [\"is\", \"k\", \"w\"]\n  S := [\"in\", \"k\", [\"s\", \"l\"]]\n")
	fmt.Fprintf(&b, "  x := h.ready(%s)\n", tengoExpr(expr))
	fmt.Fprintf(&b, "  opts := {sentences: %t}\n", r.Var("scope") == "Sentence")
	fmt.Fprintf(&b, "  found := func(m) { return {begin: m.begin, end: m.end, fix: %s} }\n", fix)
	fmt.Fprintf(&b, "script: |\n")
	fmt.Fprintf(&b, "  matches := h.lint(scope, x, opts, found)\n")
	return b.String(), nil
}

// resolve inlines every reference and splits a hyphenated literal into the
// tokens Harper reads it as.
func resolve(r *weir.Rule, n *weir.Node, seen map[string]bool) (*weir.Node, error) {
	switch n.Kind {
	case weir.KRef:
		if seen[n.Text] {
			return nil, fmt.Errorf("@%s refers to itself", n.Text)
		}
		target, ok := r.Exprs[n.Text]
		if !ok {
			return nil, fmt.Errorf("@%s is not declared", n.Text)
		}
		seen[n.Text] = true
		defer delete(seen, n.Text)
		return resolve(r, target, seen)
	case weir.KWord:
		parts := strings.Split(n.Text, "-")
		if len(parts) == 1 {
			return n, nil
		}
		seq := &weir.Node{Kind: weir.KSeq}
		for i, p := range parts {
			if i > 0 {
				seq.Children = append(seq.Children, &weir.Node{Kind: weir.KPunct, Text: "-"})
			}
			if p != "" {
				seq.Children = append(seq.Children, &weir.Node{Kind: weir.KWord, Text: p})
			}
		}
		return seq, nil
	}

	out := &weir.Node{Kind: n.Kind, Text: n.Text, Tags: n.Tags}
	for _, c := range n.Children {
		rc, err := resolve(r, c, seen)
		if err != nil {
			return nil, err
		}
		out.Children = append(out.Children, rc)
	}
	return out, nil
}

// aWord and aSpace name the patterns for a word and for whitespace, which
// the script declares once.
const (
	aWord  = "W"
	aSpace = "S"
)

// progressive is the dictionary's bits for a verb in -ing.
const progressive = 1<<8 | 1<<13

// tengoExpr writes an expression as one of Vale's patterns over the
// module's tokens: a list headed by its kind.
func tengoExpr(n *weir.Node) string {
	switch n.Kind {
	case weir.KWord:
		return fmt.Sprintf(`["all", [%s, ["like", "t", %s]]]`, aWord, tengoString(strings.ToLower(n.Text)))
	case weir.KWhitespace:
		return aSpace
	case weir.KPunct:
		return fmt.Sprintf(`["all", [["is", "k", "p"], ["in", "t", %s]]]`, tengoList(marks(n.Text)))
	case weir.KUPOS:
		return fmt.Sprintf(`["in", "pos", %s]`, tengoList(n.Tags))
	case weir.KProgressive:
		return fmt.Sprintf(`["has", "f", %d]`, progressive)
	case weir.KDerivative:
		w := tengoString(strings.ToLower(n.Text))
		return fmt.Sprintf(`["all", [%s, ["first", [["like", "t", %s], ["is", "m", %s]]]]]`, aWord, w, w)
	case weir.KAnything:
		return `["any"]`
	case weir.KNot:
		return fmt.Sprintf(`["not", %s]`, tengoExpr(n.Children[0]))
	}

	kind := map[weir.Kind]string{weir.KSeq: "seq", weir.KArr: "longest", weir.KFilter: "within"}[n.Kind]
	if n.Kind == weir.KArr {
		if words, ok := allWords(n); ok {
			// Either apostrophe is the word.
			var both []string
			for _, w := range words {
				both = append(both, w)
				if strings.Contains(w, "'") {
					both = append(both, strings.ReplaceAll(w, "'", "’"))
				}
			}
			return fmt.Sprintf(`["all", [%s, ["among", "t", %s]]]`, aWord, tengoList(both))
		}
	}
	parts := make([]string, len(n.Children))
	for i, c := range n.Children {
		parts[i] = tengoExpr(c)
	}
	return fmt.Sprintf(`[%q, [%s]]`, kind, strings.Join(parts, ", "))
}

// marks is the marks Harper holds to be the one c is.
func marks(c string) []string {
	for _, kind := range []string{"'’", "\"“”", ",、，"} {
		if strings.Contains(kind, c) {
			return strings.Split(kind, "")
		}
	}
	return []string{c}
}

// tengoList writes a list of strings.
func tengoList(items []string) string {
	parts := make([]string, len(items))
	for i, s := range items {
		parts[i] = tengoString(s)
	}
	return "[" + strings.Join(parts, ", ") + "]"
}

// allWords returns an alternation's words when it holds nothing else.
func allWords(n *weir.Node) ([]string, bool) {
	words := make([]string, 0, len(n.Children))
	for _, c := range n.Children {
		if c.Kind != weir.KWord {
			return nil, false
		}
		words = append(words, strings.ToLower(c.Text))
	}
	return words, len(words) > 0
}

// tengoString quotes s as a Tengo string.
func tengoString(s string) string {
	return `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`, "\n", `\n`).Replace(s) + `"`
}
