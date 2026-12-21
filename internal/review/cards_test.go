package review

import (
	"context"
	"maps"
	"strings"
	"testing"
)

// A sentence lands on the hunk its number names; numbers off the list, empty ones and a reply without JSON give none.
func TestCardTexts(t *testing.T) {
	hs := []Hunk{
		{At: "a.go:1", Step: "First: it starts", Diff: "@@ -1 +1 @@\n-a\n+b"},
		{At: "a.go:9", Step: "First: it starts", Diff: "@@ -9 +9 @@\n+```"},
		{At: "b.go:3", Step: "Second: it ends", Diff: strings.Repeat("+long\n", maxCardDiff)},
	}
	f := &fakeAgent{replies: map[string][]string{"cards": {
		`Here: {"cards":[{"i":1,"text":"It\nstarts."},{"i":2,"text":" "},{"i":3,"text":"It ends."},{"i":0,"text":"x"},{"i":4,"text":"x"}]}`,
		"no JSON",
	}}}
	in := TermsInput{Agent: f, Summary: "Sums it up."}
	want := map[string]string{"a.go:1": "It starts.", "b.go:3": "It ends."}
	if got := CardTexts(context.Background(), in, hs); !maps.Equal(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
	p := f.contTask["cards"]
	if strings.Count(p, "## First: it starts") != 1 || !strings.Contains(p, "[3] b.go:3") || !strings.Contains(p, "Sums it up.") || len(p) > 2*maxCardDiff {
		t.Errorf("prompt: %.600s", p)
	}
	if got := CardTexts(context.Background(), in, hs); got != nil {
		t.Errorf("no JSON: %v", got)
	}
	n := len(f.cont)
	if got := CardTexts(context.Background(), in, nil); got != nil || len(f.cont) != n {
		t.Errorf("no hunks must not ask: %v", got)
	}
	// past the bound the rest is left out, and a number of a hunk the model never saw gives nothing
	var many []Hunk
	for range 40 {
		many = append(many, hs[2])
	}
	if p, k := cardsPrompt("", many); k == 0 || k >= len(many) || len(p) > maxCardsPrompt+maxCardDiff {
		t.Errorf("%d of %d hunks in %d bytes", k, len(many), len(p))
	}
}
