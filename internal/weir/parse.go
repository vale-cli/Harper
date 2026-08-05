package weir

import (
	"bufio"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"unicode"
)

// uposNames are the tags Harper's UPOS enum defines. A bare word matching one
// of these is a tag, not a literal.
var uposNames = map[string]bool{
	"ADJ": true, "ADP": true, "ADV": true, "AUX": true, "CCONJ": true,
	"DET": true, "INTJ": true, "NOUN": true, "NUM": true, "PART": true,
	"PRON": true, "PROPN": true, "PUNCT": true, "SCONJ": true, "SYM": true,
	"VERB": true,
}

// ParseFile reads a .weir file. The rule's name comes from the filename.
func ParseFile(path string) (*Rule, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()

	name := strings.TrimSuffix(filepath.Base(path), filepath.Ext(path))

	r, err := Parse(f, name)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return r, nil
}

// Parse reads a rule from src.
func Parse(src io.Reader, name string) (*Rule, error) {
	rule := &Rule{
		Name:  name,
		Exprs: map[string]*Node{},
		Vars:  map[string][]string{},
	}

	sc := bufio.NewScanner(src)
	sc.Buffer(make([]byte, 0, 64*1024), 1024*1024)

	for lineNo := 1; sc.Scan(); lineNo++ {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}

		verb, rest, _ := strings.Cut(line, " ")
		rest = strings.TrimSpace(rest)

		var err error
		switch verb {
		case "expr":
			err = rule.parseExpr(rest)
		case "let":
			err = rule.parseLet(rest)
		case "test":
			err = rule.parseTest(rest, false)
		case "allows":
			err = rule.parseTest(rest, true)
		default:
			err = fmt.Errorf("unknown statement %q", verb)
		}
		if err != nil {
			return nil, fmt.Errorf("line %d: %w", lineNo, err)
		}
	}
	if err := sc.Err(); err != nil {
		return nil, err
	}

	if _, ok := rule.Main(); !ok {
		return nil, fmt.Errorf("no `expr main`")
	}
	return rule, nil
}

func (r *Rule) parseExpr(rest string) error {
	name, body, ok := strings.Cut(rest, " ")
	if !ok {
		return fmt.Errorf("expr needs a name and a body")
	}

	node, err := parseExprString(strings.TrimSpace(body))
	if err != nil {
		return err
	}

	r.Exprs[name] = node
	return nil
}

func (r *Rule) parseLet(rest string) error {
	name, body, ok := strings.Cut(rest, " ")
	if !ok {
		return fmt.Errorf("let needs a name and a value")
	}
	body = strings.TrimSpace(body)

	values, err := parseStringList(body)
	if err != nil {
		return err
	}

	r.Vars[name] = values
	return nil
}

func (r *Rule) parseTest(rest string, allows bool) error {
	values, err := parseStringList(rest)
	if err != nil {
		return err
	}

	switch {
	case allows && len(values) == 1:
		r.Tests = append(r.Tests, Test{In: values[0], Out: values[0], Allows: true})
	case !allows && len(values) == 2:
		r.Tests = append(r.Tests, Test{In: values[0], Out: values[1]})
	default:
		return fmt.Errorf("expected %d quoted strings, got %d",
			map[bool]int{true: 1, false: 2}[allows], len(values))
	}
	return nil
}

// parseStringList reads either a single quoted string or a bracketed list of
// them. Escapes follow Go's rules, which is what the corpus uses.
func parseStringList(s string) ([]string, error) {
	s = strings.TrimSpace(s)

	if strings.HasPrefix(s, "[") {
		if !strings.HasSuffix(s, "]") {
			return nil, fmt.Errorf("unterminated list")
		}
		s = s[1 : len(s)-1]
	}

	var (
		out []string
		i   int
	)
	for i < len(s) {
		switch {
		case s[i] == '"':
			str, next, err := scanQuoted(s, i)
			if err != nil {
				return nil, err
			}
			out = append(out, str)
			i = next
		case s[i] == ',' || unicode.IsSpace(rune(s[i])):
			i++
		default:
			return nil, fmt.Errorf("unexpected %q in string list", s[i])
		}
	}

	if len(out) == 0 {
		return nil, fmt.Errorf("no quoted strings found")
	}
	return out, nil
}

// scanQuoted reads the quoted string starting at i, returning it and the index
// just past its closing quote.
func scanQuoted(s string, i int) (string, int, error) {
	end := i + 1
	for end < len(s) {
		if s[end] == '\\' {
			end += 2
			continue
		}
		if s[end] == '"' {
			break
		}
		end++
	}
	if end >= len(s) {
		return "", 0, fmt.Errorf("unterminated string")
	}

	lit, err := strconv.Unquote(s[i : end+1])
	if err != nil {
		// The corpus contains strings with escapes Go does not recognise;
		// fall back to the raw contents rather than dropping the rule.
		lit = strings.ReplaceAll(s[i+1:end], `\"`, `"`)
	}
	return lit, end + 1, nil
}
