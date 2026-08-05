package main

import "testing"

// Two tools rarely agree on the exact span. Requiring equality counted a span
// disagreement as both a miss and a false positive -- doubly wrong, and it put
// recall about thirty points below the truth.
func TestOverlaps(t *testing.T) {
	base := finding{line: 4, lo: 10, hi: 20}

	for _, tt := range []struct {
		name  string
		other finding
		want  bool
	}{
		{"identical", finding{4, 10, 20}, true},
		{"contained", finding{4, 12, 15}, true},
		{"containing", finding{4, 5, 25}, true},
		{"overlapping at the start", finding{4, 5, 11}, true},
		{"touching at one column", finding{4, 20, 30}, true},
		{"adjacent but disjoint", finding{4, 21, 30}, false},
		{"same columns, other line", finding{5, 10, 20}, false},
	} {
		if got := base.overlaps(tt.other); got != tt.want {
			t.Errorf("%s: got %v, want %v", tt.name, got, tt.want)
		}
	}
}

func TestMatchAnyLooksOnlyAtItsOwnLine(t *testing.T) {
	byLine := index(map[finding]int{
		{line: 4, lo: 12, hi: 15}: 0,
		{line: 9, lo: 10, hi: 20}: 0,
	})

	if _, ok := matchAny(finding{line: 4, lo: 10, hi: 20}, byLine); !ok {
		t.Error("no counterpart found on line 4")
	}
	if _, ok := matchAny(finding{line: 7, lo: 10, hi: 20}, byLine); ok {
		t.Error("matched a finding on another line")
	}
}
