package main

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
)

// The script rules read Harper's dictionary and tagger from Tengo modules.
// A Tengo map literal holds about a thousand entries, so words are filed in
// buckets -- first letter, second letter, length in bytes -- and a bucket is
// one string, `|word=value|word=value|`, searched for `|word=`.

// flagNames are the bits of a word's flags, lowest first. Harper/lib/harper
// reads them by position.
var flagNames = []string{
	"noun", "proper", "plural", "singular", "mass", "countable", "possessive", "pronoun", "verb",
	"linking", "aux", "lemma", "third", "prog", "past", "preterite", "pp", "adj", "comparative",
	"superlative", "positive", "adverb", "conj", "det", "prep", "swear", "common", "us", "detposs",
	"subject", "object", "personal", "reflexive", "detquant", "demonstrative", "manner", "degree",
	"frequency", "affix", "pronplural", "pronsingular", "first", "second", "thirdp", "olower",
	"otitle", "oallcaps", "olcamel", "oucamel", "omulti", "ohyphen", "oapos", "oroman", "pronposs",
}

var flagBit = func() map[string]uint64 {
	m := map[string]uint64{}
	for i, n := range flagNames {
		m[n] = 1 << i
	}
	return m
}()

var verbForms = map[string]string{
	"LEMMA": "lemma", "THIRD_PERSON_SINGULAR": "third", "PROGRESSIVE": "prog",
	"PAST": "past", "PRETERITE": "preterite", "PAST_PARTICIPLE": "pp",
}

var orthForms = map[string]string{
	"LOWERCASE": "olower", "TITLECASE": "otitle", "ALLCAPS": "oallcaps", "LOWER_CAMEL": "olcamel",
	"UPPER_CAMEL": "oucamel", "MULTIWORD": "omulti", "HYPHENATED": "ohyphen", "APOSTROPHE": "oapos",
	"ROMAN_NUMERALS": "oroman",
}

var persons = map[string]string{"First": "first", "Second": "second", "Third": "thirdp"}

// flags packs what Harper knows of a word into the bits the rules test.
func (m metadata) flags() uint64 {
	var f uint64
	set := func(on bool, name string) {
		if on {
			f |= flagBit[name]
		}
	}

	if n := m.Noun; n != nil {
		set(true, "noun")
		set(n.IsProper, "proper")
		set(n.IsPlural, "plural")
		set(n.IsSingular, "singular")
		set(n.IsMass, "mass")
		set(n.IsCountable, "countable")
		set(n.IsPossessive, "possessive")
	}
	if p := m.Pronoun; p != nil {
		set(true, "pronoun")
		set(p.IsSubject, "subject")
		set(p.IsObject, "object")
		set(p.IsPersonal, "personal")
		set(p.IsReflexive, "reflexive")
		set(p.IsPlural, "pronplural")
		set(p.IsSingular, "pronsingular")
		set(p.IsPossessive, "pronposs")
		if name, ok := persons[p.Person]; ok {
			set(true, name)
		}
	}
	if v := m.Verb; v != nil {
		set(true, "verb")
		set(v.IsLinking, "linking")
		set(v.IsAuxiliary, "aux")
		// A verb with no form recorded is its own lemma.
		set(v.VerbForm == "", "lemma")
		for _, part := range strings.Split(v.VerbForm, " | ") {
			if name, ok := verbForms[part]; ok {
				set(true, name)
			}
		}
	}
	if a := m.Adjective; a != nil {
		set(true, "adj")
		if a.Degree != "" {
			set(true, strings.ToLower(a.Degree))
		}
	}
	if d := m.Adverb; d != nil {
		set(true, "adverb")
		set(d.IsManner, "manner")
		set(d.IsDegree, "degree")
		set(d.IsFrequency, "frequency")
	}
	set(m.Conjunction != nil, "conj")
	if d := m.Determiner; d != nil {
		set(true, "det")
		set(d.IsPossessive, "detposs")
		set(d.IsQuantifier, "detquant")
		set(d.IsDemonstrative, "demonstrative")
	}
	set(m.Affix != nil, "affix")
	set(m.Preposition, "prep")
	set(m.Swear, "swear")
	set(m.Common, "common")
	set(m.Dialects == "" || strings.Contains(m.Dialects, "AMERICAN"), "us")
	for _, part := range strings.Split(m.OrthInfo, " | ") {
		if name, ok := orthForms[part]; ok {
			set(true, name)
		}
	}
	return f
}

// buckets files `key=value` entries by the key's first two letters and its
// length in bytes. A key that opens outside ASCII is filed under "~".
type buckets map[string]map[string]map[int][]string

func (b buckets) add(key, entry string) {
	c1, c2 := "~", ""
	if (len(key) < 1 || key[0] <= '~') && (len(key) < 2 || key[1] <= '~') {
		c1, c2 = key[:min(1, len(key))], ""
		if len(key) > 1 {
			c2 = key[1:2]
		}
	}
	if b[c1] == nil {
		b[c1] = map[string]map[int][]string{}
	}
	if b[c1][c2] == nil {
		b[c1][c2] = map[int][]string{}
	}
	b[c1][c2][len(key)] = append(b[c1][c2][len(key)], entry)
}

// literal writes the buckets as a Tengo map.
func (b buckets) literal() string {
	var out strings.Builder
	out.WriteString("{\n")
	for i, c1 := range sortedStrings(b) {
		if i > 0 {
			out.WriteString(",\n")
		}
		fmt.Fprintf(&out, "%s: {\n", quote(c1))
		for j, c2 := range sortedStrings(b[c1]) {
			if j > 0 {
				out.WriteString(",\n")
			}
			lengths := make([]int, 0, len(b[c1][c2]))
			for n := range b[c1][c2] {
				lengths = append(lengths, n)
			}
			sort.Ints(lengths)

			parts := make([]string, len(lengths))
			for k, n := range lengths {
				entries := b[c1][c2][n]
				sort.Strings(entries)
				parts[k] = quote(strconv.Itoa(n)) + ": " + quote("|"+strings.Join(entries, "|")+"|")
			}
			fmt.Fprintf(&out, " %s: {%s}", quote(c2), strings.Join(parts, ", "))
		}
		out.WriteString("\n}")
	}
	out.WriteString("\n}")
	return out.String()
}

func sortedStrings[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

// quote writes s as a Tengo string.
func quote(s string) string {
	var b strings.Builder
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(s)
	return strings.TrimSuffix(b.String(), "\n")
}

const moduleHeader = `// Generated by dictgen from Harper's %s. Do not edit by hand.
//
// Harper is Copyright (c) Automattic, Inc. and contributors,
// licensed under the Apache License 2.0.
// https://github.com/Automattic/harper
//
`

// writeModules writes the dictionary, the lemmas and, given the model, the
// tagger into dir.
func writeModules(dir, model string, known map[string]metadata) error {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}

	words, lemmas := wordBuckets(known)
	err := writeModule(filepath.Join(dir, "words.tengo"), "dictionary",
		"// Each bucket holds the words that share two opening letters and a length,\n"+
			"// lowercased, as `|word=flags` or `|word=flags=Spelling`.\n"+
			"export "+words.literal()+"\n")
	if err != nil {
		return err
	}

	err = writeModule(filepath.Join(dir, "lemmas.tengo"), "dictionary",
		"// The word each derived word comes from, as `|word=lemma`, filed as the\n"+
			"// dictionary is.\n"+
			"export "+lemmas.literal()+"\n")
	if err != nil || model == "" {
		return err
	}

	body, err := taggerModule(model)
	if err != nil {
		return err
	}
	return writeModule(filepath.Join(dir, "tags.tengo"), "part-of-speech tagger", body)
}

func writeModule(path, source, body string) error {
	f, err := os.Create(path)
	if err != nil {
		return err
	}
	w := bufio.NewWriter(f)
	_, _ = fmt.Fprintf(w, moduleHeader, source)
	_, _ = w.WriteString(body)
	if err = w.Flush(); err != nil {
		_ = f.Close()
		return err
	}
	return f.Close()
}

// wordBuckets files every word's flags, and the lemma of each derived word.
func wordBuckets(known map[string]metadata) (words, lemmas buckets) {
	words, lemmas = buckets{}, buckets{}

	byID := map[uint64]string{}
	for word := range known {
		byID[wordID(word)] = strings.ToLower(word)
	}

	seen := map[string]bool{}
	for _, word := range sortedStrings(known) {
		m := known[word]
		lower := strings.ToLower(word)
		if seen[lower] {
			continue
		}
		seen[lower] = true

		entry := lower + "=" + strconv.FormatUint(m.flags(), 16)
		if word != lower {
			entry += "=" + word
		}
		words.add(lower, entry)

		if m.DerivedFrom == nil {
			continue
		}
		if lemma, ok := byID[m.DerivedFrom.Hash]; ok {
			lemmas.add(lower, lower+"="+lemma)
		}
	}
	return words, lemmas
}

// criteria is one condition of a tagger patch, as Harper's model writes it:
// an object with the condition's name as its only key.
type criteria map[string]struct {
	Relative       int       `json:"relative"`
	Word           string    `json:"word"`
	IsTagged       string    `json:"is_tagged"`
	MaxRelative    int       `json:"max_relative"`
	PrevWordTagged string    `json:"prev_word_tagged"`
	PostWordTagged string    `json:"post_word_tagged"`
	A              *criteria `json:"a"`
	B              *criteria `json:"b"`
}

// literal writes the criteria as the list Harper/lib/harper reads.
func (c criteria) literal() (string, error) {
	for name, v := range c {
		switch name {
		case "WordIs":
			return fmt.Sprintf(`["W", %d, %s]`, v.Relative, quote(strings.ToLower(v.Word))), nil
		case "WordIsTaggedWith":
			return fmt.Sprintf(`["T", %d, %s]`, v.Relative, quote(v.IsTagged)), nil
		case "AnyWordIsTaggedWith":
			return fmt.Sprintf(`["A", %d, %s]`, v.MaxRelative, quote(v.IsTagged)), nil
		case "SandwichTaggedWith":
			return fmt.Sprintf(`["S", %s, %s]`, quote(v.PrevWordTagged), quote(v.PostWordTagged)), nil
		case "NounPhraseAt":
			// Never true while tagging: Harper finds noun phrases afterward.
			return `["N"]`, nil
		case "Combined":
			if v.A == nil || v.B == nil {
				return "", fmt.Errorf("a combined criteria lacks a side")
			}
			a, err := v.A.literal()
			if err != nil {
				return "", err
			}
			b, err := v.B.literal()
			if err != nil {
				return "", err
			}
			return fmt.Sprintf(`["C", %s, %s]`, a, b), nil
		}
		return "", fmt.Errorf("unknown tagger criteria %q", name)
	}
	return "", fmt.Errorf("empty tagger criteria")
}

// taggerModule writes Harper's tagger: each word's commonest tag, and the
// patches that correct it in context.
func taggerModule(path string) (string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}

	var model struct {
		Base struct {
			Mapping map[string]string `json:"mapping"`
		} `json:"base"`
		Patches []struct {
			From     string   `json:"from"`
			To       string   `json:"to"`
			Criteria criteria `json:"criteria"`
		} `json:"patches"`
	}
	if err = json.Unmarshal(data, &model); err != nil {
		return "", fmt.Errorf("%s: %w", path, err)
	}

	base := buckets{}
	for word, tag := range model.Base.Mapping {
		// The two marks a bucket is written with cannot be looked up in one.
		if strings.ContainsAny(word, "|=") {
			continue
		}
		base.add(word, word+"="+tag)
	}

	var out strings.Builder
	out.WriteString("// `base` is each word's commonest tag, bucketed as the dictionary is. `patches`\n")
	out.WriteString("// are applied in order: [from, to, criteria].\n")
	out.WriteString("base := " + base.literal() + "\n\npatches := [\n")
	for i, p := range model.Patches {
		c, cerr := p.Criteria.literal()
		if cerr != nil {
			return "", cerr
		}
		if i > 0 {
			out.WriteString(",\n")
		}
		fmt.Fprintf(&out, " [%s, %s, %s]", quote(p.From), quote(p.To), c)
	}
	out.WriteString("\n]\n\nexport {base: base, patches: patches}\n")
	return out.String(), nil
}
