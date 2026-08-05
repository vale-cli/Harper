package weir

import (
	"fmt"
	"strings"
	"unicode"
)

// parseExprString parses an expression body.
//
// The grammar, following harper-core/src/weir/parsing/expr.rs:
//
//	word          a literal, unless it names a UPOS tag or is PROG
//	ADJ NOUN ...  a universal part-of-speech tag
//	PROG          a progressive verb form
//	$word         any morphological derivative of a lemma
//	@name         another expression declared in the same file
//	*             any single token
//	!x            matches where x does not
//	(a b c)       a sequence
//	[a, b, c]     an alternation
//	<a, b>        match a, then narrow to the first sub-match of b
//
// Adjacent items are a sequence, and the spaces between them are significant:
// a space is a whitespace node, not a separator.
func parseExprString(s string) (*Node, error) {
	p := &exprParser{src: []rune(s)}

	nodes, err := p.parseSeq(len(p.src))
	if err != nil {
		return nil, err
	}
	if p.pos < len(p.src) {
		return nil, fmt.Errorf("unexpected %q at %d", string(p.src[p.pos]), p.pos)
	}

	return simplify(&Node{Kind: KSeq, Children: nodes}), nil
}

type exprParser struct {
	src []rune
	pos int
}

// parseSeq reads items until end, returning them in order.
func (p *exprParser) parseSeq(end int) ([]*Node, error) {
	var out []*Node
	for p.pos < end {
		n, err := p.parseOne(end)
		if err != nil {
			return nil, err
		}
		if n != nil {
			out = append(out, n)
		}
	}
	return out, nil
}

// parseCollection reads comma-separated items until end. Whitespace around a
// comma separates elements rather than forming a whitespace node, but a space
// written on its own -- `( )` -- is still whitespace.
func (p *exprParser) parseCollection(end int) ([]*Node, error) {
	var out []*Node
	for p.pos < end {
		p.skipSeparators(end)
		if p.pos >= end {
			break
		}

		start := p.pos
		depth := 0
		for p.pos < end {
			r := p.src[p.pos]
			if r == '(' || r == '[' || r == '<' {
				depth++
			} else if r == ')' || r == ']' || r == '>' {
				depth--
			} else if r == ',' && depth == 0 {
				break
			}
			p.pos++
		}

		sub := &exprParser{src: p.src[start:p.pos]}
		nodes, err := sub.parseSeq(len(sub.src))
		if err != nil {
			return nil, err
		}
		out = append(out, simplify(&Node{Kind: KSeq, Children: nodes}))

		if p.pos < end && p.src[p.pos] == ',' {
			p.pos++
		}
	}
	return out, nil
}

// skipSeparators consumes whitespace used purely to separate list elements.
func (p *exprParser) skipSeparators(end int) {
	for p.pos < end && unicode.IsSpace(p.src[p.pos]) {
		p.pos++
	}
}

func (p *exprParser) parseOne(end int) (*Node, error) {
	r := p.src[p.pos]

	switch {
	case unicode.IsSpace(r):
		p.pos++
		return &Node{Kind: KWhitespace}, nil

	case r == '@':
		p.pos++
		return &Node{Kind: KRef, Text: p.readIdent(end)}, nil

	case r == '$':
		p.pos++
		return &Node{Kind: KDerivative, Text: p.readIdent(end)}, nil

	case r == '*':
		p.pos++
		return &Node{Kind: KAnything}, nil

	case r == '!':
		p.pos++
		if p.pos >= end {
			return nil, fmt.Errorf("`!` with nothing to negate")
		}
		child, err := p.parseOne(end)
		if err != nil {
			return nil, err
		}
		return &Node{Kind: KNot, Children: []*Node{child}}, nil

	case r == '(':
		close, err := p.matching(end, '(', ')')
		if err != nil {
			return nil, err
		}
		sub := &exprParser{src: p.src[p.pos+1 : close]}
		nodes, serr := sub.parseSeq(len(sub.src))
		if serr != nil {
			return nil, serr
		}
		p.pos = close + 1
		return simplify(&Node{Kind: KSeq, Children: nodes}), nil

	case r == '[':
		close, err := p.matching(end, '[', ']')
		if err != nil {
			return nil, err
		}
		sub := &exprParser{src: p.src[p.pos+1 : close]}
		items, serr := sub.parseCollection(len(sub.src))
		if serr != nil {
			return nil, serr
		}
		p.pos = close + 1
		return simplify(&Node{Kind: KArr, Children: items}), nil

	case r == '<':
		close, err := p.matching(end, '<', '>')
		if err != nil {
			return nil, err
		}
		sub := &exprParser{src: p.src[p.pos+1 : close]}
		items, serr := sub.parseCollection(len(sub.src))
		if serr != nil {
			return nil, serr
		}
		p.pos = close + 1
		return &Node{Kind: KFilter, Children: items}, nil

	case isWordRune(r):
		word := p.readWord(end)
		switch {
		case uposNames[word]:
			return &Node{Kind: KUPOS, Tags: []string{word}}, nil
		case word == "PROG":
			return &Node{Kind: KProgressive}, nil
		}
		return &Node{Kind: KWord, Text: word}, nil
	}

	// Anything else is punctuation, taken one rune at a time.
	p.pos++
	return &Node{Kind: KPunct, Text: string(r)}, nil
}

// matching returns the index of the brace closing the one at p.pos.
func (p *exprParser) matching(end int, open, close rune) (int, error) {
	depth := 0
	for i := p.pos; i < end; i++ {
		switch p.src[i] {
		case open:
			depth++
		case close:
			depth--
			if depth == 0 {
				return i, nil
			}
		}
	}
	return 0, fmt.Errorf("unmatched %q", string(open))
}

// readIdent reads a bare identifier.
func (p *exprParser) readIdent(end int) string {
	start := p.pos
	for p.pos < end && (isWordRune(p.src[p.pos]) || p.src[p.pos] == '_') {
		p.pos++
	}
	return string(p.src[start:p.pos])
}

// readWord reads a literal, allowing the apostrophes that appear in
// contractions such as "don't".
func (p *exprParser) readWord(end int) string {
	start := p.pos
	for p.pos < end {
		r := p.src[p.pos]
		if isWordRune(r) || r == '\'' || r == '’' {
			p.pos++
			continue
		}
		break
	}
	return string(p.src[start:p.pos])
}

func isWordRune(r rune) bool {
	return unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_' || r == '-'
}

// simplify collapses single-child sequences and alternations, and merges
// adjacent UPOS alternatives into one tag set -- the same normalisation
// harper's optimizer performs.
func simplify(n *Node) *Node {
	if n == nil {
		return nil
	}

	for i, c := range n.Children {
		n.Children[i] = simplify(c)
	}

	switch n.Kind {
	case KSeq, KArr:
		if len(n.Children) == 1 {
			return n.Children[0]
		}
	}

	if n.Kind == KArr && len(n.Children) > 1 {
		tags := make([]string, 0, len(n.Children))
		for _, c := range n.Children {
			if c.Kind != KUPOS {
				tags = nil
				break
			}
			tags = append(tags, c.Tags...)
		}
		if len(tags) > 0 {
			return &Node{Kind: KUPOS, Tags: tags}
		}
	}

	return n
}

// String renders a node roughly as it was written, for diagnostics.
func (n *Node) String() string {
	if n == nil {
		return "<nil>"
	}

	switch n.Kind {
	case KWord:
		return n.Text
	case KWhitespace:
		return " "
	case KPunct:
		return n.Text
	case KUPOS:
		if len(n.Tags) == 1 {
			return n.Tags[0]
		}
		return "[" + strings.Join(n.Tags, ", ") + "]"
	case KProgressive:
		return "PROG"
	case KDerivative:
		return "$" + n.Text
	case KRef:
		return "@" + n.Text
	case KAnything:
		return "*"
	case KNot:
		return "!" + n.Children[0].String()
	}

	parts := make([]string, 0, len(n.Children))
	for _, c := range n.Children {
		parts = append(parts, c.String())
	}

	switch n.Kind {
	case KSeq:
		return "(" + strings.Join(parts, "") + ")"
	case KArr:
		return "[" + strings.Join(parts, ", ") + "]"
	case KFilter:
		return "<" + strings.Join(parts, ", ") + ">"
	}
	return strings.Join(parts, "")
}
