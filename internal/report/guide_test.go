package report

import (
	"diffharbor/internal/checks"
	"diffharbor/internal/diff"
	"diffharbor/internal/review"
	"fmt"
	"slices"
	"strings"
	"testing"
)

// A step whose files the diff doesn't hold has no stop: the next stop keeps its own texts and files. A finding counts
// by its path, whatever label its part gives the place.
func TestGuideView(t *testing.T) {
	d := Data{
		Diff: newFile("api/a.go", "package api\n") + newFile("svc/issue.go", "package svc\n"),
		Flow: []review.Step{
			{Title: "API", Files: []string{"api/a.go"}},
			{Title: "Gone", Files: []string{"old/x.go"}},
			{Title: "Service", Files: []string{"svc/issue.go"}},
		},
	}
	v := prepare(d)
	v.found = []*card{{Paths: []string{"svc/issue.go"}, Place: "issue.go:3", Sev: "major"}, {Paths: []string{"svc/issue.go"}, Sev: "nit"}}
	g := v.guideView()
	if g == nil || len(g.Stops) != 2 {
		t.Fatalf("%+v", g)
	}
	s := g.Stops[1]
	if s.N != 2 || s.Title != "Service" || len(s.Files) != 1 || s.Files[0].Path != "svc/issue.go" || s.Majors != 1 || s.Nits != 1 || s.Minors != 0 || len(s.Findings) != 2 {
		t.Errorf("%+v", s)
	}
}

// The walk says what it leaves out: the files no stop shows, by kind, each group linked to its first file; Kinds
// first, the files it doesn't know by what the diff says of them.
func TestGuideCoverage(t *testing.T) {
	d := Data{
		Diff: newFile("api/a.go", "package api\n") + newFile("api/b.go", "package api\n") + newFile("api/a_test.go", "package api\n") +
			newFile("docs/x.md", "x\n") + goneFile("old/y.go") + goneFile("old/z.go") +
			"diff --git a/m.go b/n.go\nsimilarity index 100%\nrename from m.go\nrename to n.go\n",
		Flow:  []review.Step{{Title: "API", Files: []string{"api/a.go"}}},
		Kinds: []FileKind{{Kind: "code", Files: []string{"api/a.go", "api/b.go"}}, {Kind: "tooling", Files: []string{"docs/x.md"}}, {Kind: "gone", Files: []string{"old/z.go"}}},
	}
	v := prepare(d)
	g := v.guideView()
	if g.NFiles != 7 || g.NWalk != 1 || g.NLeft != 6 {
		t.Fatalf("files %d, walk %d, left %d", g.NFiles, g.NWalk, g.NLeft)
	}
	bare := glink{Text: "1 file without lines", Href: "#n.go"} // no stop can show it
	want := []glink{{Text: "2 deleted", Href: "#old/z.go"}, {Text: "1 test", Href: "#api/a_test.go"}, {Text: "1 code file", Href: "#api/b.go"}, {Text: "1 doc or config file", Href: "#docs/x.md"}, bare}
	if !slices.Equal(g.Left, want) {
		t.Errorf("Left = %+v", g.Left)
	}
	d.Flow[0].Files = []string{"api/a.go", "api/b.go", "api/a_test.go", "docs/x.md", "old/y.go", "old/z.go"}
	v = prepare(d)
	if g := v.guideView(); g.NWalk != 6 || !slices.Equal(g.Left, []glink{bare}) {
		t.Errorf("all walked: %d of %d, %+v", g.NWalk, g.NFiles, g.Left)
	}
}

// A stop's reach names where code outside the PR still calls each declaration, tests left out, and the overview's
// Reach tile sums every changed declaration once, a file no stop shows too.
func TestGuideReach(t *testing.T) {
	d := Data{
		Diff: newFile("svc/a.go", "package svc\n"),
		Flow: []review.Step{{Title: "Service", Files: []string{"svc/a.go"}}},
		Symbols: map[string][]Symbol{"svc.Save": {{Path: "svc/a.go", State: "changed", NOutside: 4, NOutsideTests: 1, Outside: []Ref{
			{Path: "api/h.go", Line: 8, In: "Handle"}, {Path: "api/h_test.go", Line: 3, Test: true}, {Path: "job/run.go", Line: 12},
		}}}, "db.Row": {{Path: "db/row.go", State: "changed", NOutside: 5}}, "db.Old": {{Path: "db/row.go", NOutside: 9}}},
	}
	v := prepare(d)
	g := v.guideView()
	r := g.Stops[0].Reach
	if len(r) != 1 || r[0].N != 3 || r[0].More != 1 || len(r[0].Places) != 2 || r[0].Places[0].Text != "h.go:8" || r[0].Places[0].Note != "Handle" || r[0].Places[1].Text != "run.go:12" {
		t.Fatalf("%+v", r)
	}
	for _, f := range g.Facts {
		if f.Key == "reach" {
			want := []glink{{Text: "`db.Row` · 5 places", Href: "#db/row.go", Note: "no stop"}, {Text: "`svc.Save` · 3 places", Href: "#stop-1", Note: "stop 1"}}
			if f.Value != "8 places outside the PR · 2 declarations" || !slices.Equal(f.Items, want) {
				t.Errorf("%+v", f)
			}
			return
		}
	}
	t.Error("no Reach tile")
}

// The status names its open items, each with the stop that shows its file; the Before tile then never says nothing
// is open, and an ordinary test change stays neutral.
func TestGuideOpenNamed(t *testing.T) {
	d := Data{
		Diff:        newFile("svc/a.go", "package svc\n") + newFile("svc/a.spec.ts", "x\n"),
		Flow:        []review.Step{{Title: "Service", Files: []string{"svc/a.go"}}},
		TestChanges: TestChanges{Stay: []TestStay{{Path: "svc/a.spec.ts", Flags: []diff.Flag{{What: "expectation changed: `1` → `2`"}}}}},
	}
	v := prepare(d)
	v.Page.Tests.Cards = []*card{{ID: "tests-stay", Kind: "Test change"}}
	v.Page.Before = nil
	v.Page.Others = &pblock{Cards: []*card{{ID: "f1", Kind: "Major finding", Paths: []string{"svc/a.go"}}}}
	v.Page.Open = 2
	g := v.guideView()
	want := []glink{{Text: "major finding in `a.go`", Href: "#f1", Note: "stop 1"}, {Text: "test change in `a.spec.ts`", Href: "#tests-stay"}}
	if !slices.Equal(g.Open, want) {
		t.Errorf("Open = %+v", g.Open)
	}
	for _, f := range g.Facts {
		switch f.Key {
		case "before":
			if f.Value != "2 open items" {
				t.Errorf("before: %q", f.Value)
			}
		case "tests":
			if f.Warn != "" || f.Value != "1 change to read: `a.spec.ts`" || f.Items[0].Text != "`a.spec.ts`: 1 expectation changed" {
				t.Errorf("tests: %+v", f)
			}
		}
	}
}

// The Tests tile warns only when a test is deleted or weakened: a deleted test in a file that stays, or a deleted test
// file; an expectation change alone stays neutral.
func TestTestsFactWarn(t *testing.T) {
	expect := TestStay{Path: "svc/a.spec.ts", Flags: []diff.Flag{{What: "expectation changed: `1` → `2`"}}}
	for _, c := range []struct {
		name, warn, item string
		tc               TestChanges
	}{
		{"expectation", "", "`a.spec.ts`: 1 expectation changed", TestChanges{Stay: []TestStay{expect}}},
		{"deleted in stay", "major", "`a.spec.ts`: 1 test deleted", TestChanges{Stay: []TestStay{{Path: "svc/a.spec.ts", Flags: []diff.Flag{{What: "test deleted"}}}}}},
		{"file kept", "major", "`a.spec.ts`: 1 expectation changed", TestChanges{Kept: []TestFile{{Path: "svc/b.spec.ts"}}, Stay: []TestStay{expect}}},
		{"file with", "major", "`a.spec.ts`: 1 expectation changed", TestChanges{With: []TestFile{{Path: "svc/b.spec.ts"}}, Stay: []TestStay{expect}}},
	} {
		v := prepare(Data{Diff: newFile("svc/a.spec.ts", "x\n"), TestChanges: c.tc})
		v.Page.Tests.Cards = []*card{{ID: "tests-stay", Kind: "Test change"}}
		f := v.testsFact()
		if f.Warn != c.warn || len(f.Items) == 0 || f.Items[0].Text != c.item || (c.warn != "") != strings.HasPrefix(f.Value, "Deleted or weakened") {
			t.Errorf("%s: %+v", c.name, f)
		}
	}
}

// The status's tests line is one sentence, whatever the stat's own text ends in.
func TestRanLine(t *testing.T) {
	for _, c := range []struct {
		ci   *CI
		ran  map[string]string
		want string
	}{
		{&CI{Workflows: []string{"test.yml"}, Tests: "test.yml"}, nil, "No tests ran here: left to CI (test.yml)."},
		{&CI{}, nil, "No tests ran here: no CI workflow on the base branch."},
		{nil, map[string]string{"TestA": "pass", "TestB": "fail"}, "2 tests ran here: 1 passed, 1 failed at "},
	} {
		v := prepare(Data{Diff: newFile("a.go", "package a\n"), CI: c.ci, Tests: checks.Tests{Ran: c.ran}})
		if got := v.status().Ran; !strings.HasPrefix(got, c.want) || strings.HasSuffix(got, "..") {
			t.Errorf("Ran = %q, want %q", got, c.want)
		}
	}
}

// A box that names the owner takes the receiver off the arrow; a long call keeps its end.
func TestCallText(t *testing.T) {
	for _, c := range []struct{ line, name, want string }{
		{"\tif err := s.repo.Create(ctx, refund(req)); err != nil {", "refunds.Repo.Create", "Create(ctx, refund(req))"},
		{"  return await this.personRepository.getById(id);", "PersonRepository.getById", "getById(id)"},
		{"  const d = await this.media.getSize(path);", "getSize", "media.getSize(path)"},
		{"    const d = await this.mediaRepository.getImageDimensions(asset.previewPath);", "getImageDimensions", "mediaRepository.getImageDimensions(…iewPath)"},
		{"x := pricing.LineTotal(", "pricing.LineTotal", "LineTotal("},
		{"      .select(withFaceSearch)", "withFaceSearch", "select(withFaceSearch)"},
		{"\tdefer close() {", "orders.Save", "defer close()"},
		{"    return this.db // the kysely handle", "PersonRepository.db", "return this.db"},
		{"\tv := strings.Repeat(\"abcdefghij\", 9) + compute(aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa)", "compute", "compute(aaaaaaaaaaaaaaaaaaaaa…aaaaaaaaaaaaa)"},
		{"    await this.personRepository.update({ id, thumbnailPath, faceAssetId: face.id });", "PersonRepository.update", "update({ id, thumbnailPath, f…Id: face.id })"},
	} {
		if got := callText(c.line, c.name); got != c.want {
			t.Errorf("callText(%q, %q) = %q, want %q", c.line, c.name, got, c.want)
		}
	}
}

// The overview opens the fewest flows that show every stop, by their first stop; the rest are chips, in their order.
// B shows stops 1 and 3, D stop 2, A only stop 1 again; C has no stop's box. A flow's stops: its entry's (A), or
// those its calls touch (B's b2).
func TestOpenFlows(t *testing.T) {
	r := &Route{
		Nodes: []RNode{{ID: "a", Stop: 1}, {ID: "b", Stop: 3}, {ID: "b2", Stop: 1}, {ID: "c"}, {ID: "d", Stop: 2}, {ID: "t"}},
		Edges: []REdge{{From: "b", To: "b2", Flow: "B"}, {From: "c", To: "t", Flow: "C"}, {From: "d", To: "t", Flow: "D"}},
		Flows: []RFlow{{ID: "A", Entry: "a"}, {ID: "D", Entry: "d"}, {ID: "B", Entry: "b"}, {ID: "C", Entry: "c"}}, // D before B: the order comes from the stops
	}
	if at := fmt.Sprint(openFlows(r)); at != "map[A:map[1:true] B:map[1:true 3:true] C:map[] D:map[2:true]]" {
		t.Errorf("stops %s", at)
	}
	var got []string
	for _, f := range r.Flows {
		got = append(got, f.ID+map[bool]string{true: "+"}[f.Open])
	}
	if s := strings.Join(got, " "); s != "B+ D+ A C" {
		t.Errorf("flows %s, want B+ D+ A C", s)
	}
	none := &Route{Nodes: []RNode{{ID: "a"}}, Flows: []RFlow{{ID: "A", Entry: "a"}}}
	if openFlows(none); !none.Flows[0].Open {
		t.Error("without stops every flow is open")
	}
}

// A stop's calls: the file once per run of rows, a link to each line, a query by its verb, a test caller as a test.
func TestStopCalls(t *testing.T) {
	v := prepare(Data{Diff: "diff --git a/src/svc.ts b/src/svc.ts\n--- a/src/svc.ts\n+++ b/src/svc.ts\n@@ -1 +1 @@\n-a\n+b\n"})
	v.Route = &Route{
		Nodes: []RNode{
			{ID: "s", Label: "Svc.run", Stop: 1},
			{ID: "r", Label: "Repo.get"},
			{ID: "t", Label: "items"},
			{ID: "f", Label: "make", Path: "test/factory.ts", Kind: "affected"},
			{ID: "e", Label: "spec", Path: "e2e/src/api.ts", Kind: "affected"},
		},
		Edges: []REdge{
			{From: "s", To: "r", Kind: "call", Flow: "A", Order: 1, At: "src/svc.ts:4"},
			{From: "s", To: "t", Kind: "db", Verb: "reads", Flow: "A", Order: 2, At: "src/svc.ts:9"},
			{From: "f", To: "s", Kind: "call", Status: "affected", At: "test/factory.ts:3"},
			{From: "e", To: "s", Kind: "call", Status: "affected", At: "e2e/src/api.ts:7"},
		},
	}
	v.routeCode()
	if !v.Route.Nodes[3].Test || v.Route.Nodes[4].Test {
		t.Error("an outside caller in test/ is a test, one in e2e/ isn't: Reach counts it")
	}
	got := v.stopCalls(1)
	if len(got) != 4 || got[2].Href != "" || got[3].How != "outside the PR, still calls it" || got[0].At != "svc.ts:4" || got[0].Href != "src/svc.ts:4" || got[1].At != "line 9" || got[1].How != "reads" ||
		got[2].At != "factory.ts:3" || got[2].How != "a test outside the PR, still calls it" {
		t.Errorf("%+v", got)
	}
}

// The bar names a stop by what it does; its files go to the tooltip with the rest of the title.
func TestPillOf(t *testing.T) {
	for title, want := range map[string][2]string{
		"`person.service.ts`: start a person thumbnail job": {"Start a person thumbnail job", "person.service.ts: start a person thumbnail job"},
		"`a.ts` and `b.ts`: write the thumbnail":            {"Write the thumbnail", "a.ts and b.ts: write the thumbnail"},
		"Charge the order before it saves":                  {"Charge the order before it saves", "Charge the order before it saves"},
		"Call `charge()`: the payment service answers":      {"Call `charge()`: the payment service answers", "Call charge(): the payment service answers"},
	} {
		if p, f := pillOf(title); p != want[0] || f != want[1] {
			t.Errorf("pillOf(%q) = %q, %q", title, p, f)
		}
	}
}

func TestPeople(t *testing.T) {
	for _, c := range []struct {
		in   []string
		want string
	}{
		{nil, "Nobody in 12 months"},
		{[]string{"Ann", "Bo"}, "Ann, Bo"},
		{[]string{"Ann", "Bo", "Cy", "Di"}, "Ann, Bo and 2 others"},
	} {
		if got := people(c.in); got != c.want {
			t.Errorf("people(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}

// A stop opens the hunks that hold its route nodes, the ones its texts are about; a finding outside them goes to Also,
// one inside stays the stop's. The first picked hunk is the Check's link. The flows through those nodes are the ones
// the stop walks: its page draws them, the rest fold.
func TestGuideViewPicksHunks(t *testing.T) {
	d := Data{
		Diff: "diff --git a/svc/p.ts b/svc/p.ts\n--- a/svc/p.ts\n+++ b/svc/p.ts\n" +
			"@@ -1,2 +1,2 @@\n-import a\n+import b\n x\n" +
			"@@ -20,3 +20,3 @@\n merge() {\n-  old\n+  new\n" +
			"@@ -40,3 +40,3 @@\n thumb() {\n-  old\n+  new\n",
		Flow:     []review.Step{{Title: "`p.ts`: start a thumbnail job", Check: "Does it stop?", Files: []string{"svc/p.ts"}}},
		Findings: []review.Comment{{Path: "svc/p.ts", Line: 21, Severity: "minor"}, {Path: "svc/p.ts", Line: 41, Severity: "major"}, {Path: "svc/p.ts", Line: 45, Severity: "minor"}},
		Route: &Route{
			Nodes: []RNode{
				{ID: "m", Label: "P.mergePerson", Path: "svc/p.ts", Line: 20, Stop: 1},
				{ID: "t", Label: "P.handleGenerateThumbnail", Path: "svc/p.ts", Line: 40, Stop: 1},
				{ID: "r", Label: "Repo.read", Path: "svc/r.ts", Line: 5},
			},
			Edges: []REdge{{From: "t", To: "r", Flow: "A", Order: 1}, {From: "m", To: "r", Flow: "B", Order: 1}},
			Flows: []RFlow{{ID: "A", Entry: "t"}, {ID: "B", Entry: "m"}},
		},
		Sources: map[string]string{"svc/p.ts": strings.Repeat("\n", 19) + "merge() {\n  new\n}\n" + strings.Repeat("\n", 16) + "thumb() {\n  new\n}\n"},
	}
	v := prepare(d)
	v.found = []*card{{ID: "f1", Paths: []string{"svc/p.ts"}, Sev: "minor"}, {ID: "f2", Paths: []string{"svc/p.ts"}, Sev: "major"}, {ID: "f3", Paths: []string{"svc/p.ts"}, Sev: "minor"}}
	s := v.guideView().Stops[0]
	if f := s.Files[0]; f.Open != "2" || !f.First || s.At != "p.ts:40" || s.AtHref != "svc/p.ts:40" {
		t.Errorf("files %+v, at %q %q", s.Files, s.At, s.AtHref)
	}
	if len(s.Findings) != 1 || s.Findings[0].ID != "f2" || s.Majors != 1 || s.Minors != 0 || len(s.Also) != 2 || s.Also[0].ID != "f1" || s.Also[1].ID != "f3" { // f3 lies past its hunk's last line
		t.Errorf("findings %v, also %v", s.Findings, s.Also)
	}
	if fs := v.Route.Flows; !slices.Equal(fs[0].Walk, []int{1}) || fs[1].Walk != nil {
		t.Errorf("walks %+v", fs)
	}
	v.Flow[0].Title = "`p.ts`: the jobs" // no node named: every node of the stop counts
	s = v.guideView().Stops[0]
	if len(s.Findings) != 2 || len(s.Also) != 1 || s.Files[0].Open != "1 2" {
		t.Errorf("no name: %+v", s)
	}
	if fs := v.Route.Flows; !slices.Equal(fs[0].Walk, []int{1}) || !slices.Equal(fs[1].Walk, []int{1}) {
		t.Errorf("no name, walks %+v", fs)
	}
	v.Route = nil // no route: findings by file, and each opens its hunk
	s = v.guideView().Stops[0]
	if len(s.Findings) != 3 || len(s.Also) != 0 || s.Files[0].Open != "1 2" {
		t.Errorf("no route: %+v", s)
	}
	w := prepare(Data{ // its only hunk holds its code: open, marked and linked all the same
		Diff:    "diff --git a/svc/q.ts b/svc/q.ts\n--- a/svc/q.ts\n+++ b/svc/q.ts\n@@ -5,3 +5,3 @@\n run() {\n-  old\n+  new\n",
		Flow:    []review.Step{{Title: "`q.ts`: run it", Check: "Does it run?", Files: []string{"svc/q.ts"}}},
		Route:   &Route{Nodes: []RNode{{ID: "q", Label: "Q.run", Path: "svc/q.ts", Line: 5, Stop: 1}}},
		Sources: map[string]string{"svc/q.ts": strings.Repeat("\n", 4) + "run() {\n  new\n}\n"},
	})
	one := w.guideView().Stops[0]
	if f := one.Files[0]; f.Open != "0" || !f.First || one.At != "q.ts:5" {
		t.Errorf("one hunk: files %+v, at %q", one.Files, one.At)
	}
}

func TestDeclEnd(t *testing.T) {
	src := "class A {\n  f(\n    x,\n  ): void {\n    y()\n  }\n\n  g() {}\n}\ndef h():\n    pass\n\ndef i():\n"
	for _, c := range []struct{ n, want int }{{2, 6}, {8, 8}, {10, 12}, {1, 9}, {99, 99}} {
		if got := declEnd(src, c.n); got != c.want {
			t.Errorf("declEnd(%d) = %d, want %d", c.n, got, c.want)
		}
	}
}

func TestNameWords(t *testing.T) {
	if got := strings.Join(nameWords("handleGeneratePersonThumbnail get_by_id: a face's"), " "); got != "generate person thumbnail face" {
		t.Errorf("nameWords = %q", got)
	}
}

// A stop whose title names another stop's file links to it, and leaves its findings to that stop.
func TestGuideElsewhere(t *testing.T) {
	v := prepare(Data{
		Diff: newFile("a.ts", "a\n") + newFile("b.ts", "b\n"),
		Flow: []review.Step{{Title: "`a.ts` calls `b.ts`", Files: []string{"a.ts"}}, {Title: "`b.ts`: the job", Files: []string{"b.ts"}}},
	})
	v.found = []*card{{ID: "f1", Paths: []string{"b.ts"}, Sev: "major"}}
	g := v.guideView()
	if s := g.Stops[0]; len(s.Elsewhere) != 1 || s.Elsewhere[0] != (gelse{"b.ts", 2}) || len(s.Findings)+len(s.Also) != 0 {
		t.Errorf("stop 1: %+v", s)
	}
	if s := g.Stops[1]; len(s.Findings) != 1 {
		t.Errorf("stop 2: %+v", s)
	}
}

// The Guide's context panel and Activity: a stop's cards are its ranges, else the hunks it shows, each with the
// findings on its lines; the Activity lists findings worst first, then the commits; a file's declarations and the
// changed-since marks reach the page.
func TestGuideCardsActivity(t *testing.T) {
	d := Data{
		Diff: "diff --git a/svc/p.ts b/svc/p.ts\n--- a/svc/p.ts\n+++ b/svc/p.ts\n" +
			"@@ -1,2 +1,2 @@\n-import a\n+import b\n x\n" +
			"@@ -20,3 +20,3 @@\n merge() {\n-  old\n+  new\n",
		Flow:     []review.Step{{Title: "`p.ts`: merge", Files: []string{"svc/p.ts"}}},
		Findings: []review.Comment{{Path: "svc/p.ts", Line: 21, Severity: "nit"}, {Path: "svc/p.ts", Line: 21, Severity: "major"}},
		Commits:  []review.Commit{{SHA: "abc", Subject: "merge people", Author: "dev"}},
		Forge:    Forge{Commit: "https://forge/c/"},
	}
	v := prepare(d)
	v.build()
	g := v.Page.Guide
	if g == nil || len(g.Stops) != 1 {
		t.Fatalf("%+v", g)
	}
	cs := g.Stops[0].Cards // the import hunk isn't shown: no card
	if len(cs) != 1 || cs[0].From != 20 || cs[0].Href != "svc/p.ts:20" || len(cs[0].Notes) != 2 {
		t.Errorf("hunk cards %+v", cs)
	}
	st := g.Stops[0]
	if want := []gsev{{1, "major", "major"}, {1, "nit", "nit"}}; !slices.Equal(st.Sevs(), want) {
		t.Errorf("severities %+v, want %+v", st.Sevs(), want)
	}
	st.Ranges = []grange{{Path: "svc/p.ts", From: 1, To: 2, Complexity: "low"}}
	if cs := v.stopCards(&st); len(cs) != 1 || cs[0].Complexity != "low" || len(cs[0].Notes) != 0 {
		t.Errorf("range cards %+v", cs)
	}
	var kinds []string
	for _, a := range g.Activity {
		kinds = append(kinds, a.Kind+":"+a.Sev)
	}
	if !slices.Equal(kinds, []string{"finding:major", "finding:nit", "commit:"}) || g.NFindings != 2 || g.Activity[2].Href != "https://forge/c/abc" {
		t.Errorf("activity %v %+v", kinds, g.Activity)
	}
	if l := g.Stops[0].Files[0].Layers; l != 1 {
		t.Errorf("layers %d", l)
	}
	if a := g.Activity[0]; a.At != "svc/p.ts:21" || !cs[0].Head || g.Stops[0].Files[0].Found != 2 {
		t.Errorf("at %q, head %v, found %d", a.At, cs[0].Head, g.Stops[0].Files[0].Found)
	}
	g.Stops[0].Files[0].Entities = []gentity{{Kind: "method", Name: "merge", Change: "modified", From: [2]int{20, 22}, To: [2]int{20, 22}}}
	g.Stops[0].Since = true
	var b strings.Builder
	if err := tmpl.ExecuteTemplate(&b, "report.html", v); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`data-entities="[{&#34;Kind&#34;:&#34;method&#34;`, `id="gx-ctx"`, `data-cp="stop-1"`, `class="gx-sdot"`} {
		if !strings.Contains(b.String(), want) {
			t.Errorf("page lacks %s", want)
		}
	}
}

// The page of all files has each changed file once with all its hunks, a stop's or not, in the file tree's order:
// folders before files, one without lines in its place with what the diff says of it.
func TestGuideAllFiles(t *testing.T) {
	paths := []string{"main.go", "svc/z.go", "svc/sub/b.go", "svc/a.go"}
	var diff strings.Builder
	for _, p := range paths {
		diff.WriteString(newFile(p, "package x\n"))
	}
	diff.WriteString("diff --git a/old.go b/svc/m.go\nsimilarity index 100%\nrename from old.go\nrename to svc/m.go\n" +
		"diff --git a/svc/sub/logo.png b/svc/sub/logo.png\nnew file mode 100644\nindex 0..2\nBinary files /dev/null and b/svc/sub/logo.png differ\n")
	v := prepare(Data{
		Diff:     diff.String(),
		Flow:     []review.Step{{Title: "a", Files: []string{"svc/a.go"}}, {Title: "z", Files: []string{"svc/z.go"}}},
		Findings: []review.Comment{{Path: "main.go", Line: 1, Severity: "minor"}},
	})
	v.build()
	g := v.Page.Guide
	var got []string
	for _, f := range g.All.Files {
		got = append(got, strings.TrimSpace(fmt.Sprintf("%s %d %d %s", f.Path, f.Layers, f.Found, f.Bare)))
	}
	if want := []string{"svc/sub/b.go 0 0", "svc/sub/logo.png 0 0 binary file, added", "svc/a.go 1 0", "svc/m.go 0 0 renamed from `old.go`", "svc/z.go 1 0", "main.go 0 1"}; !slices.Equal(got, want) {
		t.Errorf("files %q, want %q", got, want)
	}
	if ps := g.Pages(); len(ps) != len(g.Stops)+1 || ps[len(ps)-1].N != 0 || len(g.All.Cards) != len(paths) {
		t.Errorf("%d pages, %d cards", len(ps), len(g.All.Cards))
	}
}

// A PR description: headings bold lines, lists, paragraphs, all of it escaped.
func TestMdBlock(t *testing.T) {
	got := string(mdBlock("## Description\n\n#123 fixes it\n\nRemoves `A` and\nB.\n- one <b>\n- two\nafter"))
	want := `<h4 class="gx-mh">Description</h4><p>#123 fixes it</p><p>Removes <code class="cd" translate="no">A</code> and B.</p><ul><li>one &lt;b&gt;</li><li>two</li></ul><p>after</p>`
	if got != want {
		t.Errorf("got  %s\nwant %s", got, want)
	}
}
