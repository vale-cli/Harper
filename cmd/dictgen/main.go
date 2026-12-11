// Command dictgen compiles Harper's dictionary into a prose tagger dictionary.
//
// Harper tags from what it knows about a word rather than from the words around
// it, which is why it holds up on text that is already ungrammatical -- the
// text a grammar rule is looking at.
//
// That knowledge cannot be read off `dictionary.dict` directly. The file holds
// base forms and affix flags; Harper applies the affixes itself, and the result
// is what carries the inflection: `running` is a verb in its progressive form,
// `dogs` a plural noun. Reading the raw file gives base forms tagged as if they
// were the only forms, which is worse than having no dictionary at all -- it
// overwrites what the model correctly knew about the word's form.
//
// So the expansion comes from Harper, through harper-cli, rather than being
// reimplemented here and drifting from it.
//
// Usage:
//
//	dictgen -cli path/to/harper-cli -out harper.dict
package main

import (
	"bufio"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"sort"
	"strings"
)

// metadata is what Harper knows about one word, once its affixes are applied.
// A field Harper leaves unset reads as false or "".
type metadata struct {
	Noun *struct {
		IsProper     bool `json:"is_proper"`
		IsSingular   bool `json:"is_singular"`
		IsPlural     bool `json:"is_plural"`
		IsCountable  bool `json:"is_countable"`
		IsMass       bool `json:"is_mass"`
		IsPossessive bool `json:"is_possessive"`
	} `json:"noun"`
	Pronoun *struct {
		IsSubject    bool   `json:"is_subject"`
		IsObject     bool   `json:"is_object"`
		IsPersonal   bool   `json:"is_personal"`
		IsReflexive  bool   `json:"is_reflexive"`
		IsPlural     bool   `json:"is_plural"`
		IsSingular   bool   `json:"is_singular"`
		IsPossessive bool   `json:"is_possessive"`
		Person       string `json:"person"`
	} `json:"pronoun"`
	Verb *struct {
		IsLinking   bool   `json:"is_linking"`
		IsAuxiliary bool   `json:"is_auxiliary"`
		VerbForm    string `json:"verb_form"`
	} `json:"verb"`
	Adjective *struct {
		Degree string `json:"degree"`
	} `json:"adjective"`
	Adverb *struct {
		IsManner    bool `json:"is_manner"`
		IsDegree    bool `json:"is_degree"`
		IsFrequency bool `json:"is_frequency"`
	} `json:"adverb"`
	Conjunction *struct{} `json:"conjunction"`
	Determiner  *struct {
		IsPossessive    bool `json:"is_possessive"`
		IsQuantifier    bool `json:"is_quantifier"`
		IsDemonstrative bool `json:"is_demonstrative"`
	} `json:"determiner"`
	Affix       *struct{} `json:"affix"`
	Preposition bool      `json:"preposition"`
	Swear       bool      `json:"swear"`
	Common      bool      `json:"common"`
	Dialects    string    `json:"dialects"`
	OrthInfo    string    `json:"orth_info"`
	DerivedFrom *struct {
		Hash uint64 `json:"hash"`
	} `json:"derived_from"`
}

// tags turns Harper's metadata into every Penn tag the word can carry.
//
// Penn puts the form in the tag itself, so the inflection Harper records as a
// separate field has to be folded in here or it is lost -- and losing it is
// what makes a dictionary harmful rather than merely incomplete.
func (m metadata) tags() []string {
	var out []string

	if n := m.Noun; n != nil {
		switch {
		case n.IsProper && n.IsPlural:
			out = append(out, "NNPS")
		case n.IsProper:
			out = append(out, "NNP")
		case n.IsPlural:
			out = append(out, "NNS")
		default:
			out = append(out, "NN")
		}
	}

	if v := m.Verb; v != nil {
		switch strings.ToUpper(v.VerbForm) {
		case "PROGRESSIVE":
			out = append(out, "VBG")
		case "PRETERITE":
			out = append(out, "VBD")
		case "PAST_PARTICIPLE":
			out = append(out, "VBN")
		case "THIRD_PERSON_SINGULAR":
			out = append(out, "VBZ")
		default:
			out = append(out, "VB")
		}
	}

	if a := m.Adjective; a != nil {
		switch strings.ToUpper(a.Degree) {
		case "COMPARATIVE":
			out = append(out, "JJR")
		case "SUPERLATIVE":
			out = append(out, "JJS")
		default:
			out = append(out, "JJ")
		}
	}

	if m.Adverb != nil {
		out = append(out, "RB")
	}
	if m.Pronoun != nil {
		out = append(out, "PRP")
	}
	if m.Determiner != nil {
		out = append(out, "DT")
	}
	if m.Preposition {
		out = append(out, "IN")
	}
	if m.Conjunction != nil {
		out = append(out, "CC")
	}

	return out
}

// batch is how many words are asked about at once: large enough that starting
// the process is amortised, small enough to stay under argument limits.
const batch = 400

func main() {
	cli := flag.String("cli", "harper-cli", "harper-cli binary")
	out := flag.String("out", "harper.dict", "dictionary to write")
	lib := flag.String("lib", "", "directory to write the script rules' modules to")
	model := flag.String("model", "", "Harper's trained_tagger_model.json, for the tagger module")
	flag.Parse()

	words, err := listWords(*cli)
	if err != nil {
		fatal(err)
	}

	known := map[string]metadata{}
	for i := 0; i < len(words); i += batch {
		end := i + batch
		if end > len(words) {
			end = len(words)
		}

		got, berr := describe(*cli, words[i:end])
		if berr != nil {
			fatal(berr)
		}
		for word, m := range got {
			known[word] = m
		}
	}

	entries := map[string][]string{}
	for word, m := range known {
		if tags := m.tags(); len(tags) > 0 && isWord(word) {
			entries[strings.ToLower(word)] = tags
		}
	}
	if err = write(*out, entries); err != nil {
		fatal(err)
	}

	var sure int
	for _, tags := range entries {
		if len(tags) == 1 {
			sure++
		}
	}
	fmt.Printf("%s: %d words, %d of them unambiguous\n", *out, len(entries), sure)

	if *lib == "" {
		return
	}
	if err = writeModules(*lib, *model, known); err != nil {
		fatal(err)
	}
	fmt.Printf("%s: modules for %d words\n", *lib, len(known))
}

// listWords asks Harper for every word it knows, affixes applied.
func listWords(cli string) ([]string, error) {
	out, err := exec.Command(cli, "words").Output()
	if err != nil {
		return nil, fmt.Errorf("listing words: %w", err)
	}

	var words []string
	for _, line := range strings.Split(string(out), "\n") {
		// The list is emitted quoted -- `"way"` -- so the quotes come off
		// before the word is anything a tagger would look up.
		w := strings.Trim(strings.TrimSpace(line), `"`)
		if w != "" && !strings.HasPrefix(w, "-") {
			words = append(words, w)
		}
	}

	return words, nil
}

// describe asks Harper about a batch of words.
//
// The output is, for each word in turn, a header line naming it and then its
// metadata as pretty-printed JSON.
func describe(cli string, words []string) (map[string]metadata, error) {
	args := append([]string{"metadata", "--"}, words...)

	out, err := exec.Command(cli, args...).Output()
	if err != nil {
		return nil, fmt.Errorf("reading metadata: %w", err)
	}

	entries := map[string]metadata{}

	sc := bufio.NewScanner(strings.NewReader(string(out)))
	sc.Buffer(make([]byte, 0, 64<<10), 4<<20)

	var (
		word string
		body strings.Builder
		open int
	)

	for sc.Scan() {
		line := sc.Text()
		trimmed := strings.TrimSpace(line)

		if open == 0 && !strings.HasPrefix(trimmed, "{") {
			// A header line: `word: FLAGS emoji`.
			if at := strings.LastIndex(line, ":"); at >= 0 {
				word = strings.TrimSpace(line[:at])
			}
			continue
		}

		body.WriteString(line)
		open += strings.Count(line, "{") - strings.Count(line, "}")

		if open > 0 {
			continue
		}

		var m metadata
		if uerr := json.Unmarshal([]byte(body.String()), &m); uerr == nil && word != "" {
			entries[word] = m
		}

		body.Reset()
		word = ""
	}

	return entries, sc.Err()
}

// isWord keeps out entries the tagger would never look up whole.
func isWord(s string) bool {
	for _, r := range s {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r == '\'') {
			return false
		}
	}
	return s != ""
}

func write(path string, entries map[string][]string) error {
	f, err := os.Create(path)
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()

	w := bufio.NewWriter(f)
	defer func() { _ = w.Flush() }()

	fmt.Fprintf(w, "# Generated by dictgen from Harper's dictionary.\n")
	fmt.Fprintf(w, "#\n")
	fmt.Fprintf(w, "# Harper is Copyright (c) Automattic, Inc. and contributors,\n")
	fmt.Fprintf(w, "# licensed under the Apache License 2.0.\n")
	fmt.Fprintf(w, "# https://github.com/Automattic/harper\n")

	words := make([]string, 0, len(entries))
	for word := range entries {
		words = append(words, word)
	}
	sort.Strings(words)

	for _, word := range words {
		fmt.Fprintf(w, "%s\t%s\n", word, strings.Join(entries[word], "\t"))
	}

	return nil
}

func fatal(err error) {
	fmt.Fprintf(os.Stderr, "dictgen: %v\n", err)
	os.Exit(1)
}
