// Package weir parses Harper's rule DSL.
//
// A .weir file declares one rule: an expression to match, a few string
// variables describing it, and test cases. For example:
//
//	expr main (to towards)
//
//	let message "Use `towards` without the preceding `to`."
//	let becomes "towards"
//
//	test "to towards" "towards"
//	allows "towards"
//
// The grammar mirrors harper-core/src/weir. This package parses it; turning
// the result into Vale rules is the generator's job.
package weir

import "fmt"

// Kind identifies an expression node.
type Kind int

const (
	// KWord is a literal word.
	KWord Kind = iota
	// KWhitespace matches a run of spaces between tokens.
	KWhitespace
	// KPunct is a literal punctuation mark.
	KPunct
	// KUPOS matches any of a set of universal part-of-speech tags.
	KUPOS
	// KProgressive matches a verb in its progressive form.
	KProgressive
	// KDerivative matches any morphological derivative of a lemma ($word).
	KDerivative
	// KAnything matches a single token of any kind (*).
	KAnything
	// KSeq matches its children in order.
	KSeq
	// KArr matches whichever child matches, preferring the longest.
	KArr
	// KNot matches when its child does not.
	KNot
	// KFilter matches its first child, then narrows the reported span to the
	// first sub-match of the second.
	KFilter
	// KRef expands to a named expression declared elsewhere in the file.
	KRef
)

func (k Kind) String() string {
	switch k {
	case KWord:
		return "word"
	case KWhitespace:
		return "whitespace"
	case KPunct:
		return "punct"
	case KUPOS:
		return "upos"
	case KProgressive:
		return "progressive"
	case KDerivative:
		return "derivative"
	case KAnything:
		return "anything"
	case KSeq:
		return "seq"
	case KArr:
		return "arr"
	case KNot:
		return "not"
	case KFilter:
		return "filter"
	case KRef:
		return "ref"
	}
	return fmt.Sprintf("kind(%d)", int(k))
}

// Node is one expression in a rule.
type Node struct {
	Kind Kind

	// Text carries the literal for KWord, KPunct, KDerivative and KRef, and
	// the tag names for KUPOS.
	Text string
	Tags []string

	Children []*Node
}

// Rule is a parsed .weir file.
type Rule struct {
	// Name is the rule's identifier, taken from its filename.
	Name string

	// Exprs holds every declared expression, including "main".
	Exprs map[string]*Node

	// Vars holds the `let` declarations. A single-valued one has one entry.
	Vars map[string][]string

	// Tests are the rule's examples. An `allows` line is a test whose input
	// and output are the same.
	Tests []Test
}

// Test is one example: applying the rule to In should produce Out.
type Test struct {
	In  string
	Out string

	// Allows marks a case that must *not* trigger the rule.
	Allows bool
}

// Main returns the rule's entry expression.
func (r *Rule) Main() (*Node, bool) {
	n, ok := r.Exprs["main"]
	return n, ok
}

// Var returns the single value of a `let`, or "" if unset.
func (r *Rule) Var(name string) string {
	if v, ok := r.Vars[name]; ok && len(v) > 0 {
		return v[0]
	}
	return ""
}

// Becomes returns the rule's replacements.
func (r *Rule) Becomes() []string { return r.Vars["becomes"] }

// Walk calls fn for n and every node beneath it.
func Walk(n *Node, fn func(*Node)) {
	if n == nil {
		return
	}
	fn(n)
	for _, c := range n.Children {
		Walk(c, fn)
	}
}

// Uses reports whether the expression tree rooted at n contains a node of the
// given kind, following references through exprs.
func (r *Rule) Uses(n *Node, kind Kind) bool {
	seen := map[string]bool{}

	var walk func(*Node) bool
	walk = func(n *Node) bool {
		if n == nil {
			return false
		}
		if n.Kind == kind {
			return true
		}
		if n.Kind == KRef {
			if seen[n.Text] {
				return false
			}
			seen[n.Text] = true
			return walk(r.Exprs[n.Text])
		}
		for _, c := range n.Children {
			if walk(c) {
				return true
			}
		}
		return false
	}

	return walk(n)
}
