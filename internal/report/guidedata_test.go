package report

import (
	"cmp"
	"diffharbor/internal/diff"
	"diffharbor/internal/review"
	"fmt"
	"maps"
	"math/rand/v2"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// A stop's file lists the declarations its hunks add, remove and change, each with its lines on each side.
func TestGuideEntities(t *testing.T) {
	d := Data{
		Diff: "diff --git a/svc/a.go b/svc/a.go\n--- a/svc/a.go\n+++ b/svc/a.go\n" +
			"@@ -1,7 +1,7 @@\n package svc\n \n-func Gone() {\n-\tx()\n-}\n+func Fresh() {\n+\ty()\n+}\n" +
			"@@ -20,3 +20,3 @@ func Save() {\n \ta()\n-\tb()\n+\tc()\n",
		Flow:    []review.Step{{Title: "Save", Files: []string{"svc/a.go"}}},
		Sources: map[string]string{"svc/a.go": "package svc\n\nfunc Fresh() {\n\ty()\n}\n" + strings.Repeat("\n", 13) + "func Save() {\n\ta()\n\tc()\n}\n"},
		Symbols: map[string][]Symbol{"svc.Fresh": {{Kind: "function", Pkg: "svc", Path: "svc/a.go", Line: 3}}},
	}
	v := prepare(d)
	f := v.guideView().Stops[0].Files[0]
	want := []gentity{
		{Kind: "function", Name: "Gone", Change: "removed", From: [2]int{3, 5}},
		{Kind: "function", Name: "Save", Change: "modified", From: [2]int{21, 21}, To: [2]int{19, 22}},
		{Kind: "function", Name: "Fresh", Change: "added", To: [2]int{3, 5}}, // the index's, after the diff's own
	}
	if len(f.Entities) != len(want) {
		t.Fatalf("%+v", f.Entities)
	}
	for i, e := range f.Entities {
		if w := want[i]; e.Kind != w.Kind || e.Name != w.Name || e.Change != w.Change || e.From != w.From || e.To != w.To {
			t.Errorf("entity %d = %+v, want %+v", i, e, w)
		}
	}
}

// A diff names lines of a file it doesn't hold: a small one far down builds no text up to there.
func TestGuideEntitiesFarDown(t *testing.T) {
	v := prepare(Data{
		Diff: "diff --git a/a.go b/a.go\n--- a/a.go\n+++ b/a.go\n@@ -90000000,2 +90000000,2 @@\n func Save() {\n-\tb()\n+\tc()\n",
		Flow: []review.Step{{Title: "Save", Files: []string{"a.go"}}},
	})
	es := v.guideView().Stops[0].Files[0].Entities
	if len(es) != 1 || es[0].Name != "Save" || es[0].To != [2]int{90000000, 90000001} {
		t.Errorf("%+v", es)
	}
	if joinLines(map[int]string{maxJoined + 1: "x"}) != "" {
		t.Error("a text past maxJoined lines was built")
	}
}

// A method the index knows is the entity, not the class the hunk's header names; a moved Go function the index
// knows pairs with the one the diff removes.
func TestGuideIndexEntities(t *testing.T) {
	d := Data{
		Diff:    "diff --git a/p.ts b/p.ts\n--- a/p.ts\n+++ b/p.ts\n@@ -5,3 +5,3 @@ export class P {\n   m() {\n-    a()\n+    b()\n",
		Flow:    []review.Step{{Title: "P", Files: []string{"p.ts"}}},
		Symbols: map[string][]Symbol{"P": {{Kind: "type", Path: "p.ts", Line: 1, From: 1, To: 20}}, "P.m": {{Kind: "method", Path: "p.ts", Line: 5, From: 5, To: 7}}},
	}
	v := prepare(d)
	es := v.guideView().Stops[0].Files[0].Entities
	if len(es) != 1 || es[0].Name != "P.m" || es[0].Kind != "method" || es[0].Change != "modified" || es[0].To != [2]int{5, 7} || es[0].From != [2]int{6, 6} {
		t.Errorf("%+v", es)
	}
	d.Diff = "diff --git a/p.ts b/p.ts\n--- a/p.ts\n+++ b/p.ts\n@@ -5,3 +5,3 @@ export class P {\n-  m(a) {\n+  m(a, b) {\n     a()\n"
	v = prepare(d) // a new signature: its old head is its own
	if es := v.guideView().Stops[0].Files[0].Entities; len(es) != 1 || es[0].Change != "modified" || es[0].From != [2]int{5, 5} {
		t.Errorf("signature: %+v", es)
	}
	d.Diff = "diff --git a/p.ts b/p.ts\n--- a/p.ts\n+++ b/p.ts\n@@ -3,5 +3,5 @@ export class P {\n x\n-  @Sql([])\n-  m(a) {\n-    a(a)\n+  @Sql()\n+  m(b) {\n+    a(b)\n   }\n"
	v = prepare(d) // a changed decorator above it: its old head was removed above that one, and is still its own
	if es := v.guideView().Stops[0].Files[0].Entities; len(es) != 1 || es[0].From != [2]int{5, 6} || es[0].To != [2]int{5, 7} {
		t.Errorf("decorator: %+v", es)
	}
	d.Diff = "diff --git a/p.ts b/p.ts\n--- a/p.ts\n+++ b/p.ts\n@@ -1,1 +1,1 @@\n-class P {\n+class P extends B {\n@@ -6,1 +6,1 @@ class P {\n-    a()\n+    b()\n"
	v = prepare(d) // the class's own line changed too: it stays beside its method
	if es := v.guideView().Stops[0].Files[0].Entities; len(es) != 2 || es[0].Name != "P" || es[1].Name != "P.m" {
		t.Errorf("header and method: %+v", es)
	}
	d.Diff = "diff --git a/p.ts b/p.ts\n--- a/p.ts\n+++ b/p.ts\n@@ -2,1 +2,2 @@ class P {\n   x = 1\n+  y = 2\n@@ -5,2 +6,2 @@ class P {\n   m() {\n-    a()\n+    b()\n"
	d.Symbols["P.m"][0].Line, d.Symbols["P.m"][0].From, d.Symbols["P.m"][0].To = 6, 6, 8
	v = prepare(d) // a field of the class changed too
	if es := v.guideView().Stops[0].Files[0].Entities; len(es) != 2 || es[0].Name != "P" || es[0].Change != "modified" || es[1].Name != "P.m" {
		t.Errorf("field and method: %+v", es)
	}
	d.Diff = "diff --git a/p.ts b/p.ts\n--- a/p.ts\n+++ b/p.ts\n@@ -3,4 +3,5 @@ class P {\n+\n-  // calls a\n+  // calls b\n   @Get()\n   m() {\n-    a()\n+    b()\n"
	v = prepare(d) // the comment above a method is the method's, a blank line nobody's
	if es := v.guideView().Stops[0].Files[0].Entities; len(es) != 1 || es[0].Name != "P.m" {
		t.Errorf("comment and method: %+v", es)
	}
	body := []string{"a := 1", "b := 2", "return"}
	v = prepare(Data{Diff: moveDiff("Run", body, body), Symbols: map[string][]Symbol{"b.Run": {{Kind: "function", Pkg: "b", Path: "b.go", Line: 2, From: 2, To: 6, State: "new"}}}})
	if es, moves := v.entities(); len(moves["b.go"]) != 1 || !moves["b.go"][0].Exact || len(es["b.go"]) != 1 || es["b.go"][0].Change != "moved" {
		t.Errorf("%+v %+v", es, moves)
	}
}

// moveDiff is a diff that deletes body as func name from a.go and adds moved as it to b.go.
func moveDiff(name string, body, moved []string) string {
	fn := func(sign string, ls []string) string {
		return sign + "func " + name + "() {\n" + sign + "\t" + strings.Join(ls, "\n"+sign+"\t") + "\n" + sign + "}\n"
	}
	return fmt.Sprintf("diff --git a/a.go b/a.go\n--- a/a.go\n+++ b/a.go\n@@ -1,%d +1,1 @@\n package a\n%s", len(body)+3, fn("-", body)) +
		fmt.Sprintf("diff --git a/b.go b/b.go\n--- a/b.go\n+++ b/b.go\n@@ -1,1 +1,%d @@\n package b\n%s", len(moved)+3, fn("+", moved))
}

// A removed declaration comes back in another file: moved, exact when its lines are the same, moved still when 3 of
// 4 are; less is a delete and an add.
func TestGuideMoves(t *testing.T) {
	body := []string{"a := 1", "b := 2", "c := a + b", "print(c)", "return"}
	for _, c := range []struct {
		name         string
		moved        []string
		found, exact bool
	}{
		{"same", body, true, true},
		{"edited", []string{"a := 1", "b := 2", "c := a * b", "print(c)", "return"}, true, false},
		{"rewritten", []string{"x := 1", "y := 2", "z := 3", "print(c)", "return"}, false, false},
	} {
		v := prepare(Data{Diff: moveDiff("Run", body, c.moved)})
		_, moves := v.entities()
		ms := moves["b.go"]
		if !c.found {
			if len(ms) > 0 {
				t.Errorf("%s: %+v", c.name, ms)
			}
			continue
		}
		if len(ms) != 1 || ms[0] != (gmove{Name: "Run", From: "a.go:2", To: "b.go:2", Lines: 7, Exact: c.exact}) || !slices.Equal(moves["a.go"], ms) {
			t.Errorf("%s: %+v / %+v", c.name, ms, moves["a.go"])
		}
	}
}

// Two of one name moved together: each pairs with its own, though the first, edited on the way, looks more like the
// other's copy.
func TestPairMovesBestFirst(t *testing.T) {
	es := map[string][]gentity{
		"a.go": {
			{Name: "A.String", Change: "removed", From: [2]int{1, 8}, text: strings.Fields("f a b c d e r }")},
			{Name: "B.String", Change: "removed", From: [2]int{10, 17}, text: strings.Fields("f a b c d x r }")},
		},
		"b.go": {
			{Name: "B.String", Change: "added", To: [2]int{1, 8}, text: strings.Fields("f a b c d x r }")},
			{Name: "A.String", Change: "added", To: [2]int{10, 17}, text: strings.Fields("f a2 b c d e2 r }")},
		},
	}
	got := map[string]string{}
	for _, m := range pairMoves(es)["a.go"] {
		got[m.From] = m.To
	}
	if want := map[string]string{"a.go:1": "b.go:10", "a.go:10": "b.go:1"}; !maps.Equal(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
}

// The moves are those a walk over all pairs, the closest first and then in the files' order, takes.
func TestPairMovesAsAllPairs(t *testing.T) {
	rnd := rand.New(rand.NewPCG(1, 2))
	for range 2000 {
		es := map[string][]gentity{"a.go": nil, "b.go": nil}
		for i := range 4 + rnd.IntN(12) {
			e := gentity{Name: "Run", Change: "removed", From: [2]int{i + 1, i + 1}}
			if rnd.IntN(2) == 0 {
				e = gentity{Name: "Run", Change: "added", To: e.From}
			}
			for l := range 7 + rnd.IntN(2) {
				if rnd.IntN(6) == 0 { // one line in six is another
					l = 0
				}
				e.text = append(e.text, strconv.Itoa(l))
			}
			p := []string{"a.go", "b.go"}[rnd.IntN(2)]
			es[p] = append(es[p], e)
		}
		type pair struct {
			from, to string
			share    float64
		}
		var all []pair
		for _, f := range [][2]string{{"a.go", "b.go"}, {"b.go", "a.go"}} {
			for _, r := range es[f[0]] {
				for _, a := range es[f[1]] {
					if r.Change != "removed" || a.Change != "added" {
						continue
					}
					if s := share(slices.Sorted(slices.Values(r.text)), slices.Sorted(slices.Values(a.text))); s >= moveShare {
						all = append(all, pair{fmt.Sprintf("%s:%d", f[0], r.From[0]), fmt.Sprintf("%s:%d", f[1], a.To[0]), s})
					}
				}
			}
		}
		slices.SortStableFunc(all, func(x, y pair) int { return cmp.Compare(y.share, x.share) })
		var want, got []string
		taken := map[string]bool{}
		for _, x := range all {
			if !taken[x.from] && !taken[x.to] {
				taken[x.from], taken[x.to] = true, true
				want = append(want, x.from+" "+x.to)
			}
		}
		for _, m := range pairMoves(es)["a.go"] { // each move is between the two, so at both
			got = append(got, m.From+" "+m.To)
		}
		if !slices.Equal(got, want) {
			t.Fatalf("got %v, want %v of %v", got, want, all)
		}
	}
}

// Many of one name take memory for each, not for each pair of them.
func TestPairMovesMemory(t *testing.T) {
	es := map[string][]gentity{}
	for i := range 1000 {
		es["a.go"] = append(es["a.go"], gentity{Name: "Run", Change: "removed", From: [2]int{i + 1, i + 1}, text: []string{"x"}})
		es["b.go"] = append(es["b.go"], gentity{Name: "Run", Change: "added", To: [2]int{i + 1, i + 1}, text: []string{"x"}})
	}
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	n := len(pairMoves(es)["a.go"])
	runtime.ReadMemStats(&after)
	if mb := (after.TotalAlloc - before.TotalAlloc) >> 20; n != 1000 || mb > 8 {
		t.Errorf("%d moves with %d MB, want 1000 with 8 at most", n, mb)
	}
}

// Within one file a declaration moves only far: one a few lines on is an edit in place.
func TestGuideMoveSameFile(t *testing.T) {
	gap := func(n int) string { return strings.Repeat(" x\n", n) }
	d := func(n int) string {
		return fmt.Sprintf("diff --git a/a.go b/a.go\n--- a/a.go\n+++ b/a.go\n@@ -1,%d +1,%d @@\n-func Run() {\n-\tgo()\n-}\n%s+func Run() {\n+\tgo()\n+}\n", n+3, n+3, gap(n))
	}
	for n, want := range map[int]int{5: 0, 90: 1} {
		v := prepare(Data{Diff: d(n)})
		if _, moves := v.entities(); len(moves["a.go"]) != want {
			t.Errorf("%d lines apart: %+v", n, moves)
		}
	}
}

func TestComplexity(t *testing.T) {
	ls := func(n int, text string) []line {
		var out []line
		for range n {
			out = append(out, line{Class: "add", Text: text})
		}
		return out
	}
	for _, c := range []struct {
		name string
		ls   []line
		want string
	}{
		{"few lines", ls(5, "x()"), "low"},
		{"many lines", ls(30, "x()"), "medium"},
		{"most lines", ls(90, "x()"), "high"},
		{"branches", ls(3, "if a && b {"), "medium"},
		{"nested", append([]line{{Class: "ctx", Text: "func f() {"}}, ls(2, "\t\t\t\tx()")...), "high"},
		{"context only deep", []line{{Class: "ctx", Text: "\t\t\t\tx()"}, {Class: "add", Text: "\t\t\t\ty()"}}, "low"},
	} {
		if got := complexity(c.ls); got != c.want {
			t.Errorf("%s: %s, want %s", c.name, got, c.want)
		}
	}
}

// Since marks the PR's added lines the push changed, and where it removed some, the end of the file too; a file whose change the push left
// as it was (a rebase moved the base under it) has none.
func TestSinceLines(t *testing.T) {
	raw := "diff --git a/a.go b/a.go\n--- a/a.go\n+++ b/a.go\n@@ -1,3 +1,4 @@\n x\n+one\n+two\n y\n" +
		"diff --git a/b.go b/b.go\n--- a/b.go\n+++ b/b.go\n@@ -1,1 +1,2 @@\n x\n+b\n"
	since := "diff --git a/a.go b/a.go\n--- a/a.go\n+++ b/a.go\n@@ -1,4 +1,4 @@\n x\n-uno\n+one\n two\n y\n" +
		"diff --git a/b.go b/b.go\n--- a/b.go\n+++ b/b.go\n@@ -1,1 +1,1 @@\n-w\n+x\n"
	was := diff.PatchIDs(raw)
	was["a.go"] = "before"
	got := SinceLines(since, raw, was)
	if len(got) != 1 || !slices.Equal(got["a.go"], []int{2}) {
		t.Errorf("%v", got)
	}
	raw = "diff --git a/a.go b/a.go\n--- a/a.go\n+++ b/a.go\n@@ -1,3 +1,2 @@\n x\n y\n-z\n"
	since = "diff --git a/a.go b/a.go\n--- a/a.go\n+++ b/a.go\n@@ -2,2 +2,1 @@\n y\n-z\n"
	if got := SinceLines(since, raw, was); !slices.Equal(got["a.go"], []int{2}) {
		t.Errorf("removed at the end: %v", got)
	}
	gone := "diff --git a/c.go b/c.go\ndeleted file mode 100644\n--- a/c.go\n+++ /dev/null\n@@ -1,1 +0,0 @@\n-x\n"
	got = SinceLines(since+gone+strings.ReplaceAll(gone, "c.go", "base.go"), raw+gone, was)
	if ls, ok := got["c.go"]; !ok || len(ls) != 0 || len(got) != 2 { // base.go went with the base, not with the PR
		t.Errorf("a file deleted since: %v", got)
	}
	logo := "diff --git a/logo.png b/logo.png\ndeleted file mode 100644\nindex 1111111..0000000\nBinary files a/logo.png and /dev/null differ\n"
	got = SinceLines(logo+strings.ReplaceAll(logo, "logo", "base"), raw+logo, was)
	if _, ok := got["logo.png"]; !ok || len(got) != 1 {
		t.Errorf("a binary file deleted since: %v", got)
	}
	raw = "diff --git a/a.go b/a.go\n--- a/a.go\n+++ b/a.go\n@@ -1,3 +1,4 @@\n x\n y\n z\n+one\n"
	since = "diff --git a/a.go b/a.go\n--- a/a.go\n+++ b/a.go\n@@ -1,4 +1,4 @@\n x\n-why\n+y\n z\n one\n"
	if got := SinceLines(since, raw, was); !slices.Equal(got["a.go"], []int{2}) {
		t.Errorf("back to the base's line: %v", got)
	}
	if SinceLines("", raw, was) != nil {
		t.Error("no since diff: nil")
	}
}

// The card pass gets each hunk of the steps once, as the diff has it, then the other files', tests last, but no low one
// and none of a file the review skips; its sentence shows on the hunk's card.
func TestCardHunks(t *testing.T) {
	body := "@@ -20,3 +20,16 @@ class P\n merge() {\n-  old\n"
	for i := range 14 {
		body += fmt.Sprintf("+  if (x%d) return y\n", i)
	}
	d := Data{
		Diff: "diff --git a/svc/p.ts b/svc/p.ts\n--- a/svc/p.ts\n+++ b/svc/p.ts\n@@ -1,2 +1,2 @@\n-import a\n+import b\n x\n" + body,
		Flow: []review.Step{{Title: "P", Why: "It merges.", Files: []string{"svc/p.ts"}}, {Title: "Again", Files: []string{"svc/p.ts"}}},
	}
	for _, p := range []string{"a/a.test.ts", "a/b.ts", "a/pnpm-lock.yaml", "own/c.ts"} {
		d.Diff += "diff --git a/" + p + " b/" + p + "\n--- a/" + p + "\n+++ b/" + p + "\n" + body
	}
	gone := func(p, first string) string {
		return "diff --git a/" + p + " b/" + p + "\ndeleted file mode 100644\n--- a/" + p + "\n+++ /dev/null\n@@ -1,31 +0,0 @@\n-" + first + "\n" + strings.Repeat("-if x { return }\n", 30)
	}
	d.Diff += gone("a/api.pb.go", "// Code generated by protoc-gen-go. DO NOT EDIT.") + gone("a/z.go", "package a")
	h := strings.TrimSuffix(body, "\n")
	old := strings.TrimSuffix(gone("a/z.go", "package a")[strings.Index(gone("a/z.go", ""), "@@"):], "\n")
	want := []review.Hunk{{At: "svc/p.ts:20", Step: "P: It merges.", Diff: h}, {At: "a/b.ts:20", Diff: h}, {At: "a/z.go:1", Diff: old}, {At: "a/a.test.ts:20", Diff: h}}
	ignored := func(p string) bool { return strings.HasPrefix(p, "own/") }
	if got := CardHunks(d, ignored); !slices.Equal(got, want) {
		t.Fatalf("got %+v", got)
	}
	d.CardTexts = map[string]string{"svc/p.ts:20": "It returns `y` early."}
	page, _, err := Render(d)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(page), `gx-cardb"><div><p>It returns <code`) {
		t.Error("the sentence isn't on the card")
	}
	if s := string(page); !strings.Contains(s, `href="#a%2fz.go%3a1">L1-31</a>`) || strings.Contains(s, ">L0<") {
		t.Error("a deleted file's card doesn't have its old lines")
	}
	if strings.Contains(string(page), "no lines to show") {
		t.Error("every file has lines")
	}
	d.Diff += "\ndiff --git a/p.png b/p.png\nindex 1..2 100644\nBinary files a/p.png and b/p.png differ\n"
	if page, _, err = Render(d); err != nil || strings.Count(string(page), "binary file, changed") != 2 {
		t.Error("a file without lines isn't in both views:", err)
	}
	if got := CardHunks(Data{Diff: d.Diff}, ignored); got != nil {
		t.Errorf("no steps, no Guide: %+v", got)
	}
}

// A stop's files, the stop and the hunks it shows carry the since marks; each hunk is a range with its complexity.
func TestGuideSinceAndRanges(t *testing.T) {
	d := Data{
		Diff: "diff --git a/svc/p.ts b/svc/p.ts\n--- a/svc/p.ts\n+++ b/svc/p.ts\n" +
			"@@ -1,2 +1,2 @@\n-import a\n+import b\n x\n" +
			"@@ -20,3 +20,3 @@\n merge() {\n-  old\n+  new\n",
		Flow:  []review.Step{{Title: "P", Files: []string{"svc/p.ts"}}},
		Since: map[string][]int{"svc/p.ts": {21}},
	}
	v := prepare(d)
	st := v.guideView().Stops[0]
	want := []grange{{Path: "svc/p.ts", From: 1, To: 2, Complexity: "low"}, {Path: "svc/p.ts", From: 20, To: 21, Complexity: "low", Since: true}}
	if !st.Since || !st.Files[0].Since || !slices.Equal(st.Ranges, want) {
		t.Errorf("since %v %v, ranges %+v", st.Since, st.Files[0].Since, st.Ranges)
	}
	d.Since = nil
	v = prepare(d)
	if st := v.guideView().Stops[0]; st.Since || st.Files[0].Since || st.Ranges[1].Since {
		t.Errorf("no earlier review: %+v", st)
	}
}
