package review

import (
	"context"
	"fmt"
	"maps"
	"slices"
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
	f := &fakeAgent{replies: map[string][]string{"cards-1": {
		`Here: {"cards":[{"i":1,"text":"It\nstarts."},{"i":2,"text":" "},{"i":3,"text":"It ends."},{"i":0,"text":"x"},{"i":4,"text":"x"}]}`,
		"no JSON",
	}}}
	in := TermsInput{Agent: f, Summary: "Sums it up."}
	want := map[string]string{"a.go:1": "It starts.", "b.go:3": "It ends."}
	if got := CardTexts(context.Background(), in, hs); !maps.Equal(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
	p := f.contTask["cards-1"]
	if strings.Count(p, "## First: it starts") != 1 || !strings.Contains(p, "[3] b.go:3") || !strings.Contains(p, "Sums it up.") || len(p) > 2*maxCardDiff {
		t.Errorf("prompt: %.600s", p)
	}
	if got := CardTexts(context.Background(), in, hs); len(got) > 0 {
		t.Errorf("no JSON: %v", got)
	}
	n := len(f.cont)
	if got := CardTexts(context.Background(), in, nil); len(got) > 0 || len(f.cont) != n {
		t.Errorf("no hunks must not ask: %v", got)
	}
}

// More hunks than a call takes go in several, each numbered from 1; a call that fails leaves the others' sentences, and
// past maxCardCalls the rest has none.
func TestCardTextsInCalls(t *testing.T) {
	var hs []Hunk
	for i := range 300 {
		hs = append(hs, Hunk{At: fmt.Sprintf("a.go:%d", i+1), Diff: strings.Repeat("+long\n", maxCardDiff)})
	}
	_, per := cardsPrompt("", hs)
	f := &fakeAgent{replies: map[string][]string{}}
	for i := range maxCardCalls + 1 {
		f.replies[fmt.Sprintf("cards-%d", i+1)] = []string{fmt.Sprintf(`{"cards":[{"i":1,"text":"call %d"}]}`, i+1)}
	}
	f.replies["cards-2"] = []string{"no JSON"}
	got := CardTexts(context.Background(), TermsInput{Agent: f}, hs)
	if len(f.cont) != maxCardCalls || len(got) != maxCardCalls-1 || got[hs[0].At] != "call 1" || got[hs[2*per].At] != "call 3" {
		t.Errorf("%d calls of %d hunks: %v", len(f.cont), per, got)
	}
	if p := f.contTask["cards-3"]; !strings.Contains(p, "[1] "+hs[2*per].At+"\n") || !strings.Contains(p, "## Outside the reading steps") || len(p) > maxCardsPrompt {
		t.Errorf("the third call's prompt: %.300s", p)
	}
}

// The bound is on bytes, a hunk's share on characters: text of several bytes each doesn't go past it.
func TestCardsPromptBytes(t *testing.T) {
	hs := slices.Repeat([]Hunk{{At: "a.go:1", Step: strings.Repeat("why ", maxCardsPrompt), Diff: "@@ -1 +1 @@\n+" + strings.Repeat("語", maxCardDiff)}}, 20)
	if p, n := cardsPrompt("", hs); n < 2 || len(p) > maxCardsPrompt {
		t.Errorf("%d hunks in %d bytes", n, len(p))
	}
}

// A hunk keeps its key when it moves in its file, not when a line of it changes or it is in another function.
func TestHunkKey(t *testing.T) {
	h := Hunk{At: "a.go:1", Step: "One", Diff: "@@ -1 +1 @@ func a\n-a\n+b"}
	if k := (Hunk{At: "a.go:90", Diff: "@@ -80 +90 @@ func a\n-a\n+b"}).Key(); k != h.Key() {
		t.Error("moved: another key")
	}
	for _, o := range []Hunk{{At: "a.go:1", Diff: "@@ -1 +1 @@ func a\n-a\n+c"}, {At: "b.go:1", Diff: h.Diff}, {At: "a.go:1", Diff: "@@ -1 +1 @@ func b\n-a\n+b"}} {
		if o.Key() == h.Key() {
			t.Errorf("%v has h's key", o)
		}
	}
}
