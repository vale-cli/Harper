// Command adjgen writes the MoreAdjective rule from the tagger dictionary.
//
// Harper flags `more clear` because its dictionary holds `clearer`. The rule
// is not a phrase list anyone wrote down: it is whatever the dictionary can
// inflect, decided at run time. Porting it means asking the same dictionary
// the same question here, once, and writing the answers out.
//
// The question runs backwards from Harper's, which starts at the adjective and
// builds the comparative. Starting at the comparative and stripping back to
// the adjective needs no spelling rules to be invented -- both words are in
// the dictionary, so a handful of candidate strippings and a lookup settle it.
//
// Usage:
//
//	adjgen -dict generated/harper.dict -out generated
package main

import (
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// escapeYAML readies a regex fragment for a double-quoted YAML scalar.
//
// weirgen and rustgen quote whole strings; the swap keys here are assembled
// around a word, so only the fragment needs escaping.
func escapeYAML(s string) string {
	return strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(s)
}

func main() {
	dict := flag.String("dict", "harper.dict", "tagger dictionary to read")
	out := flag.String("out", ".", "directory to write the rule to")
	hand := flag.String("hand", "Harper",
		"directory of hand-written rules, which are never generated over")
	flag.Parse()

	if _, serr := os.Stat(filepath.Join(*hand, "MoreAdjective.yml")); serr == nil {
		fmt.Println("MoreAdjective: written by hand, nothing generated")
		return
	}

	tags, err := load(*dict)
	if err != nil {
		fmt.Fprintln(os.Stderr, "adjgen:", err)
		os.Exit(1)
	}

	swaps := inflections(tags)
	if len(swaps) == 0 {
		fmt.Fprintln(os.Stderr, "adjgen: no adjectives found; is the dictionary tagged?")
		os.Exit(1)
	}

	// Vale compiles rules in parallel, so a rule far larger than the rest sets
	// the floor on how fast a style can start: this one alone was 389ms of a
	// 546-rule style's 809ms. Split, the same patterns compile alongside each
	// other instead of behind one another.
	parts := split(swaps, maxAdjectives)
	for i, part := range parts {
		name := fmt.Sprintf("MoreAdjective%d.yml", i+1)
		if err = os.WriteFile(
			filepath.Join(*out, name), []byte(render(part)), 0o644); err != nil {
			fmt.Fprintln(os.Stderr, "adjgen:", err)
			os.Exit(1)
		}
	}

	fmt.Printf("MoreAdjective: %d adjectives in %d rules\n", len(swaps), len(parts))
}

// load reads the dictionary into the tags each word can carry.
//
// A line is a word and every tag it can take, tab separated: `clearer` is both
// a noun and a comparative adjective, and the file says so on one line.
func load(path string) (map[string][]string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}

	tags := map[string][]string{}
	for _, line := range strings.Split(string(data), "\n") {
		fields := strings.Split(strings.TrimSpace(line), "\t")
		if len(fields) < 2 || strings.HasPrefix(fields[0], "#") {
			continue
		}
		tags[fields[0]] = append(tags[fields[0]], fields[1:]...)
	}

	return tags, nil
}

// inflections maps each adjective to the comparative and superlative the
// dictionary holds for it.
//
// The words are walked in order because the dictionary holds more than one
// spelling of some forms -- `crueler` and `crueller` both stem to `cruel` and
// both claim the comparative slot. Ranging over the map let whichever Go
// happened to visit last take it, so two runs of `make generate` produced
// different suggestions and `dist/Harper.zip` was not reproducible. The first
// in sorted order wins now, which is arbitrary but the same every time.
//
// Only the suggestion moved, never the phrase matched, so this never changed
// what the style reports -- which is why the drift went unnoticed.
func inflections(tags map[string][]string) map[string][2]string {
	found := map[string][2]string{}

	words := make([]string, 0, len(tags))
	for word := range tags {
		words = append(words, word)
	}
	sort.Strings(words)

	for _, word := range words {
		for _, tag := range tags[word] {
			slot := -1
			switch tag {
			case "JJR":
				slot = 0
			case "JJS":
				slot = 1
			default:
				continue
			}

			base, ok := stem(word, tag, tags)
			if !ok {
				continue
			}

			pair := found[base]
			if pair[slot] == "" {
				pair[slot] = word
			}
			found[base] = pair
		}
	}

	return found
}

// stem recovers the adjective an inflected form was built from.
//
// Every candidate is checked against the dictionary rather than trusted, so a
// wrong guess costs nothing: `worse` strips to nothing that is an adjective
// and is dropped, which is right, because `more bad` is not what Harper
// suggests replacing either.
func stem(word, tag string, tags map[string][]string) (string, bool) {
	suffix := "er"
	if tag == "JJS" {
		suffix = "est"
	}
	if !strings.HasSuffix(word, suffix) {
		return "", false
	}
	trimmed := strings.TrimSuffix(word, suffix)

	candidates := []string{
		trimmed,                          // clearer -> clear
		trimmed + "e",                    // abler -> able
		trimmed + "y",                    // achier -> achy, once the i is put back
		trimmed[:max(0, len(trimmed)-1)], // bigger -> big, undoubling
	}
	if strings.HasSuffix(trimmed, "i") {
		candidates[2] = strings.TrimSuffix(trimmed, "i") + "y"
	}

	for _, c := range candidates {
		if len(c) < 3 {
			continue
		}
		for _, t := range tags[c] {
			if t == "JJ" {
				return c, true
			}
		}
	}

	return "", false
}

// maxAdjectives caps how many adjectives one generated rule carries. Each
// contributes up to two phrases, `more x` and `most x`.
//
// The number is not delicate: anything that brings the largest rule near the
// size of the rest is worth about the same. This leaves eight files of roughly
// 300 phrases, which is where the measured gain flattened out.
const maxAdjectives = 168

// split divides the adjectives into rules of at most n phrases, in sorted
// order so a given adjective lands in the same rule from run to run.
func split(swaps map[string][2]string, n int) []map[string][2]string {
	bases := make([]string, 0, len(swaps))
	for b := range swaps {
		bases = append(bases, b)
	}
	sort.Strings(bases)

	var out []map[string][2]string
	for i := 0; i < len(bases); i += n {
		part := map[string][2]string{}
		for _, b := range bases[i:min(i+n, len(bases))] {
			part[b] = swaps[b]
		}
		out = append(out, part)
	}

	return out
}

func render(swaps map[string][2]string) string {
	bases := make([]string, 0, len(swaps))
	for b := range swaps {
		bases = append(bases, b)
	}
	sort.Strings(bases)

	var b strings.Builder
	b.WriteString("---\n")
	b.WriteString("# Generated from Harper's MoreAdjective linter and dictionary.\n")
	b.WriteString("# Do not edit by hand.\n#\n")
	b.WriteString("# Harper is Copyright (c) Automattic, Inc. and contributors,\n")
	b.WriteString("# licensed under the Apache License 2.0.\n")
	b.WriteString("# https://github.com/Automattic/harper\n#\n")
	b.WriteString("# An adjective with an inflected comparative usually reads better in it:\n")
	b.WriteString("# `clearer` rather than `more clear`. Both are correct, which is why this\n")
	b.WriteString("# is a suggestion.\n")
	b.WriteString("extends: substitution\n")
	b.WriteString("message: \"This is not an error, but an inflected form of this adjective also exists\"\n")
	b.WriteString("level: suggestion\n")
	b.WriteString("ignorecase: true\n")
	b.WriteString("matchcase: true\n")
	b.WriteString("action:\n  name: replace\n")
	b.WriteString("swap:\n")

	// Harper carries the comparison itself -- "more human than machine" -- past
	// the adjective and uses it to rule the match out, since the writer is
	// comparing two things rather than reaching for an inflection. `than` says
	// so without a tag.
	//
	// Plain `\s+` rather than rx.Gap: the gap stops a match crossing a blank
	// line, and nothing is being matched here. What this decides is whether a
	// `than` in the next paragraph cancels the suggestion, and it should --
	// the same answer `\s+` has always given. Nesting the gap's lookahead
	// inside this one also cost 8% of the style's compile time, once per
	// adjective.
	//
	// Escaped for a double-quoted YAML scalar, which is what these swap keys
	// are: every backslash has to survive the YAML reader to reach the engine.
	notCompared := `(?!` + escapeYAML(`\s+than\b`) + `)`

	for _, base := range bases {
		pair := swaps[base]
		if pair[0] != "" {
			fmt.Fprintf(&b, "  \"more %s%s\": \"%s\"\n", base, notCompared, pair[0])
		}
		if pair[1] != "" {
			fmt.Fprintf(&b, "  \"most %s%s\": \"%s\"\n", base, notCompared, pair[1])
		}
	}

	return b.String()
}
