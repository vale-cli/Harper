package rx

import "testing"

// TestGapIsTheExpectedFragment pins the fragment.
//
// Go's regexp rejects the lookahead, so the semantics cannot be tested here --
// see the note on Gap. What this catches is the fragment changing by accident:
// it is compiled into every phrase pattern in the style, and the two forms it
// has already been through differed by 3x in compile cost. A deliberate change
// updates this string; anything else fails.
func TestGapIsTheExpectedFragment(t *testing.T) {
	const want = `(?!\s*\n\s*\n)\s+`

	if Gap != want {
		t.Errorf("Gap = %q, want %q", Gap, want)
	}
}

func TestMessageCorrectsHarperTypos(t *testing.T) {
	got := Message("It is more idiomatic to hypenate `rapid-fire`.")
	if want := "It is more idiomatic to hyphenate `rapid-fire`."; got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}
