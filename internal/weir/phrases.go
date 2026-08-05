package weir

import (
	"fmt"
	"strings"
)

// Phrases expands an expression into every literal phrase it can match.
//
// It succeeds only for expressions built from words, punctuation, whitespace,
// sequences and alternations -- the shape that maps onto a Vale
// `substitution`. Anything needing the tagger (a UPOS tag, a derivation, a
// negation) returns an error, because the resulting phrase list would silently
// drop the condition and the rule would over-match.
//
// Alternations multiply out, so `[(a b), (c)] d` yields "a b d" and "c d". The
// expansion is capped: a few rules alternate deeply enough to produce
// thousands of phrases, which is a signal to compile them as a `sequence`
// instead.
func (r *Rule) Phrases(n *Node, limit int) ([]string, error) {
	seen := map[string]bool{}

	phrases, err := r.expand(n, seen, limit)
	if err != nil {
		return nil, err
	}

	out := make([]string, 0, len(phrases))
	for _, p := range phrases {
		if p = normalizeSpaces(p); p != "" {
			out = append(out, p)
		}
	}
	return dedupe(out), nil
}

func (r *Rule) expand(n *Node, seen map[string]bool, limit int) ([]string, error) {
	if n == nil {
		return []string{""}, nil
	}

	switch n.Kind {
	case KWord:
		return []string{n.Text}, nil
	case KPunct:
		return []string{n.Text}, nil
	case KWhitespace:
		return []string{" "}, nil

	case KRef:
		if seen[n.Text] {
			return nil, fmt.Errorf("expression @%s refers to itself", n.Text)
		}
		target, ok := r.Exprs[n.Text]
		if !ok {
			return nil, fmt.Errorf("undefined expression @%s", n.Text)
		}
		seen[n.Text] = true
		defer delete(seen, n.Text)
		return r.expand(target, seen, limit)

	case KSeq:
		acc := []string{""}
		for _, c := range n.Children {
			parts, err := r.expand(c, seen, limit)
			if err != nil {
				return nil, err
			}

			if len(acc)*len(parts) > limit {
				return nil, fmt.Errorf("expands past %d phrases", limit)
			}

			next := make([]string, 0, len(acc)*len(parts))
			for _, a := range acc {
				for _, p := range parts {
					next = append(next, a+p)
				}
			}
			acc = next
		}
		return acc, nil

	case KArr:
		var out []string
		for _, c := range n.Children {
			parts, err := r.expand(c, seen, limit)
			if err != nil {
				return nil, err
			}
			out = append(out, parts...)
			if len(out) > limit {
				return nil, fmt.Errorf("expands past %d phrases", limit)
			}
		}
		return out, nil

	case KFilter:
		// A filter matches its first child and narrows the *reported span* to
		// the second. The text matched is the first child either way, so the
		// phrase list comes from it alone; callers that care about the narrower
		// span read it from FilterTarget.
		if len(n.Children) == 0 {
			return nil, fmt.Errorf("filter has no expression")
		}
		return r.expand(n.Children[0], seen, limit)
	}

	return nil, fmt.Errorf("%s cannot be expressed as a literal phrase", n.Kind)
}

// normalizeSpaces collapses runs of whitespace and trims the ends.
//
// Weir writes the space between two words as its own node, and nesting can
// leave doubled or trailing spaces behind; a phrase is meant to read as
// ordinary text.
func normalizeSpaces(s string) string {
	return strings.Join(strings.Fields(s), " ")
}

func dedupe(in []string) []string {
	seen := make(map[string]bool, len(in))
	out := make([]string, 0, len(in))
	for _, s := range in {
		if !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	return out
}

// FilterTarget returns the expression a filter narrows to, and whether n is a
// filter at all.
//
// Harper reports only this part of the match, so a port has to know which words
// the replacement actually stands in for.
func FilterTarget(n *Node) (*Node, bool) {
	if n == nil || n.Kind != KFilter || len(n.Children) < 2 {
		return nil, false
	}
	return n.Children[1], true
}
