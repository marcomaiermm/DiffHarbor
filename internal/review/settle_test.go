package review

import (
	"slices"
	"testing"
)

func TestSettled(t *testing.T) {
	has := func(p string, line int) bool { return p == "a.go" && line < 10 }
	got, ok := settled(`{"findings":[{"i":2,"at":"a.go:3","fixed":true},{"i":0,"at":"a.go:4-6","fixed":true},{"i":1,"at":"a.go:3","fixed":false},
		{"i":3,"at":"a.go:99","fixed":true},{"i":4,"at":"","fixed":true},{"i":9,"at":"a.go:1","fixed":true},{"i":2,"at":"a.go:3","fixed":true},
		{"i":5,"at":"a.go:3","fixed":true},{"i":5,"at":"a.go:3","fixed":false}]}`, 6, has)
	if !ok || !slices.Equal(got, []int{0, 2}) { // no line the checkout has: not shown to be fixed; 5 is said to be both
		t.Fatal(got, ok)
	}
	if got, _ := settled(`{"findings":[{"at":"a.go:1","fixed":true}]}`, 5, has); len(got) > 0 {
		t.Errorf("an entry without a number settles %v", got)
	}
	for _, s := range []string{"", "done", `{"findings":[]}`, `{"fixed":[1]}`} {
		if got, ok := settled(s, 5, has); ok {
			t.Errorf("%q answers: %v", s, got)
		}
	}
}

// The reviewers see the open ones and the fixed ones apart, by new numbers; the caller gets its own back.
func TestSplitPrior(t *testing.T) {
	at := func(i int) *int { return &i }
	was := []Comment{{Title: "z"}}
	in := Input{Prior: []Comment{{Title: "a", Path: "a.go"}, {Title: "b"}, {Title: "c"}, {Title: "d"}}, Addressed: was}
	s := in.splitPrior([]int{0, 2})
	if len(in.Prior) != 2 || in.Prior[1].Title != "d" || len(in.Addressed) != 3 || in.Addressed[2].Title != "c" || len(was) != 1 {
		t.Fatalf("%+v", in)
	}
	// the reviewers: d is fixed too, c still happens, z is back
	r := Result{Fixed: []int{1}, Comments: []Comment{{Title: "c still", Again: at(2)}, {Title: "z again", Again: at(0)}, {Title: "new"}}}
	r.Comments = s.reopen(r.Comments)
	s.join(&r)
	if !slices.Equal(r.Fixed, []int{0, 3}) || len(r.Comments) != 2 || r.Comments[0].Title != "z again" || *r.Comments[0].Again != 0 {
		t.Fatalf("%+v", r)
	}
	r = Result{Failed: []string{"a.go"}} // no reviewer saw a's file: it stays open
	s.still = nil
	if s.join(&r); !slices.Equal(r.Fixed, []int{2}) {
		t.Fatal(r.Fixed)
	}
}
