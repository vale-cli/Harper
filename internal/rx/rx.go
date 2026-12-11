// Package rx holds the regex fragments the generators share.
package rx

import "strings"

// Gap is the whitespace between two words of a phrase.
//
// A phrase has to survive a wrapped line, so the gap crosses a single newline.
// It must not cross a blank line: a bare `\s+` joined the end of one paragraph
// to the start of the next, which is how `to` and `they` two paragraphs apart
// became a TheyToThem finding Harper never makes.
//
// Only plain text needs this. Vale scopes Markdown and the other markup
// formats to blocks, so two paragraphs are never one string to match against;
// a `.txt` file is one scope and they are. `corpus.txt` is plain text, which
// is where the finding turned up.
//
// The guard is a lookahead rather than a character class because the class
// costs far more to compile. `[^\S\n]*\s[^\S\n]*` says the same thing and
// tripled the style's compile CPU -- a negated class under `ignorecase` makes
// regexp2 work out case orbits for the whole set, while `\s` is a built-in it
// already knows. This form measures level with an unguarded `\s+`.
//
// Go's own regexp has no lookahead, so this cannot be exercised by a unit
// test; TestGapIsTheExpectedFragment pins the string instead, and the
// behaviour is checked through Vale by `make measure`.
const Gap = `(?!\s*\n\s*\n)\s+`

// typos are misspellings in Harper's own messages, which the generators copy
// word for word. A style that corrects prose cannot ship them.
var typos = strings.NewReplacer(
	"epxression", "expression",
	"occasionaly", "occasionally",
	"debats", "debates",
	"signifcance", "significance",
	"hypenate", "hyphenate",
)

// Message is a rule's message with Harper's typos corrected.
func Message(s string) string {
	return typos.Replace(s)
}
