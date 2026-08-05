package main

import (
	"fmt"
	"regexp"
	"sort"
	"strings"

	"github.com/errata-ai/harper/internal/weir"
)

// A token is one position in a Vale `sequence`.
//
// Exactly one of pattern and upos is set: a position either names the words it
// accepts or the part of speech it accepts, never both.
type token struct {
	pattern []string
	upos    []string
	negate  bool
	any     bool
	target  bool
}

// seqLimit caps how many sequences one rule may expand to. Alternations
// multiply, and a rule past this is better left to Harper.
const seqLimit = 64

// sequences expands an expression into every token sequence it can match.
//
// Vale's `sequence` is a fixed list of positions, so an alternation of
// different lengths -- `[(has shutdown), (has not shutdown)]` -- has to become
// several rules. Alternations that vary only within one position stay as one.
func sequences(r *weir.Rule, n *weir.Node, seen map[string]bool) ([][]token, error) {
	if n == nil {
		return nil, fmt.Errorf("empty expression")
	}

	switch n.Kind {
	case weir.KWord, weir.KPunct:
		return [][]token{{{pattern: []string{n.Text}}}}, nil

	case weir.KWhitespace:
		// Vale matches a sequence of tokens; the space between them is
		// implied and has no position of its own.
		return [][]token{{}}, nil

	case weir.KUPOS:
		return [][]token{{{upos: n.Tags}}}, nil

	case weir.KAnything:
		return [][]token{{{any: true}}}, nil

	case weir.KRef:
		if seen[n.Text] {
			return nil, fmt.Errorf("expression @%s refers to itself", n.Text)
		}
		target, ok := r.Exprs[n.Text]
		if !ok {
			return nil, fmt.Errorf("undefined expression @%s", n.Text)
		}
		seen[n.Text] = true
		defer delete(seen, n.Text)

		return sequences(r, target, seen)

	case weir.KNot:
		return negated(r, n, seen)

	case weir.KSeq:
		return concat(r, n, seen)

	case weir.KArr:
		return union(r, n, seen)

	case weir.KFilter:
		// The filter's target says what to report, not what to match; the
		// caller marks those positions once the sequence is expanded.
		if len(n.Children) == 0 {
			return nil, fmt.Errorf("filter has no expression")
		}
		return sequences(r, n.Children[0], seen)
	}

	return nil, fmt.Errorf("%s cannot be expressed as a sequence", n.Kind)
}

// negated turns `![a, b, c]` into one position that matches anything but those
// words.
//
// Vale negates a single position, so this only works when the alternatives are
// all single words. `!(a b)` would need to negate a span.
func negated(r *weir.Rule, n *weir.Node, seen map[string]bool) ([][]token, error) {
	if len(n.Children) == 0 {
		return nil, fmt.Errorf("negation has no expression")
	}

	inner, err := sequences(r, n.Children[0], seen)
	if err != nil {
		return nil, err
	}

	var words []string
	for _, seq := range inner {
		if len(seq) != 1 || len(seq[0].pattern) == 0 {
			return nil, fmt.Errorf("negation of more than a word")
		}
		words = append(words, seq[0].pattern...)
	}

	return [][]token{{{pattern: words, negate: true}}}, nil
}

func concat(r *weir.Rule, n *weir.Node, seen map[string]bool) ([][]token, error) {
	acc := [][]token{{}}

	for _, c := range n.Children {
		parts, err := sequences(r, c, seen)
		if err != nil {
			return nil, err
		}

		if len(acc)*len(parts) > seqLimit {
			return nil, fmt.Errorf("expands past %d sequences", seqLimit)
		}

		next := make([][]token, 0, len(acc)*len(parts))
		for _, a := range acc {
			for _, p := range parts {
				joined := make([]token, 0, len(a)+len(p))
				joined = append(joined, a...)
				joined = append(joined, p...)
				next = append(next, joined)
			}
		}
		acc = next
	}

	return acc, nil
}

// union merges alternatives, collapsing those that differ only in the words
// one position accepts.
//
// `[laugh, laughs, laughed]` is one position, not three rules.
func union(r *weir.Rule, n *weir.Node, seen map[string]bool) ([][]token, error) {
	var out [][]token

	for _, c := range n.Children {
		parts, err := sequences(r, c, seen)
		if err != nil {
			return nil, err
		}
		out = append(out, parts...)
		if len(out) > seqLimit {
			return nil, fmt.Errorf("expands past %d sequences", seqLimit)
		}
	}

	return collapse(out), nil
}

// collapse merges single-position sequences into one, so a list of words
// becomes one position rather than one rule each.
func collapse(seqs [][]token) [][]token {
	var (
		words []string
		rest  [][]token
	)

	for _, s := range seqs {
		if len(s) == 1 && len(s[0].pattern) > 0 && !s[0].negate && !s[0].target {
			words = append(words, s[0].pattern...)
			continue
		}
		rest = append(rest, s)
	}

	if len(words) == 0 {
		return rest
	}

	merged := [][]token{{{pattern: words}}}

	return append(merged, rest...)
}

// markTarget flags the positions a filter narrows to.
//
// Harper reports only the filter's target; Vale does the same when those
// positions are marked. The target is matched by its words, which is what
// makes it findable in the expanded sequence.
func markTarget(seq []token, target [][]token) ([]token, bool) {
	if len(target) != 1 {
		return seq, false
	}

	want := target[0]
	if len(want) == 0 {
		return seq, false
	}

	for i := 0; i+len(want) <= len(seq); i++ {
		if !alignsAt(seq, want, i) {
			continue
		}

		out := make([]token, len(seq))
		copy(out, seq)
		for j := range want {
			out[i+j].target = true
		}
		return out, true
	}

	return seq, false
}

func alignsAt(seq, want []token, at int) bool {
	for j, w := range want {
		if !sameToken(seq[at+j], w) {
			return false
		}
	}
	return true
}

func sameToken(a, b token) bool {
	if a.negate != b.negate || a.any != b.any {
		return false
	}
	return equalFoldAll(a.pattern, b.pattern) && equalFoldAll(a.upos, b.upos)
}

func equalFoldAll(a, b []string) bool {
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

// render writes one sequence as Vale YAML tokens.
func (t token) render() (string, error) {
	var b strings.Builder

	switch {
	case t.any:
		// Vale has no "any token", but a pattern that matches any word is the
		// same thing.
		fmt.Fprintf(&b, "  - pattern: '\\S+'\n")

	case len(t.upos) > 0:
		fmt.Fprintf(&b, "  - upos: %s\n", strings.Join(t.upos, "|"))

	case len(t.pattern) > 0:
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

		joined := strings.ReplaceAll(strings.Join(words, "|"), "'", "''")

		// An exclusion has to land on a word, not merely on something that is
		// not those words. Harper matches inside a chunk and a chunk ends at
		// punctuation, so `think off, at least in theory` is a match it never
		// makes -- but `negate` alone is satisfied by the comma.
		//
		// Vale matches a token pattern in full, so the trailing `.*` is what
		// makes this a word rather than a single character.
		if t.negate {
			fmt.Fprintf(&b, "  - pattern: '^(?!(?:%s)$)[\\p{L}\\p{N}].*$'\n", joined)
			break
		}

		fmt.Fprintf(&b, "  - pattern: '%s'\n", joined)

	default:
		return "", fmt.Errorf("empty token")
	}

	if t.target {
		fmt.Fprintf(&b, "    target: true\n")
	}

	return b.String(), nil
}
