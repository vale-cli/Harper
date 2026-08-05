package main

import "testing"

// A blank line does not end a sentence in plain text, so an example ending on a
// bare word ran into its neighbour. Only those need a full stop.
func TestTerminate(t *testing.T) {
	for _, tt := range []struct {
		name string
		in   string
		want string
	}{
		{"bare word", "Some git commands used everyday", "Some git commands used everyday."},
		{"already a full stop", "We could never know.", "We could never know."},
		{"question", "Does the mistake change the meaning?", "Does the mistake change the meaning?"},
		{"exclamation", "Watch out!", "Watch out!"},
		{"ends in a digit", "Release 3", "Release 3."},
		{"closing quote after a word", `she said "no thanks"`, `she said "no thanks".`},
		{"closing quote after a stop", `she said "no thanks."`, `she said "no thanks."`},
		{"ends in punctuation already", "the URL is example.com/a-b", "the URL is example.com/a-b."},
		{"ends in a colon", "See the following:", "See the following:"},
		{"trailing space", "trailing space ", "trailing space."},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if got := terminate(tt.in); got != tt.want {
				t.Errorf("terminate(%q) = %q, want %q", tt.in, got, tt.want)
			}
		})
	}
}
