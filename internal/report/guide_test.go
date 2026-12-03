package report

import (
	"strings"
	"testing"

	"diffharbor/internal/review"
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

func TestCallText(t *testing.T) {
	for _, c := range []struct{ line, name, want string }{
		{"\tif err := s.repo.Create(ctx, refund(req)); err != nil {", "refunds.Repo.Create", "s.repo.Create(ctx, refund(req))"},
		{"  return await this.personRepository.getById(id);", "PersonRepository.getById", "this.personRepository.getById(id)"},
		{"x := pricing.LineTotal(", "pricing.LineTotal", "pricing.LineTotal("},
		{"\tdefer close() {", "orders.Save", "defer close()"},
		{"    return this.db // the kysely handle", "PersonRepository.db", "return this.db"},
		{"\tv := strings.Repeat(\"abcdefghij\", 9) + compute(aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa)", "x.compute", "compute(aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa…"},
	} {
		if got := callText(c.line, c.name); got != c.want {
			t.Errorf("callText(%q, %q) = %q, want %q", c.line, c.name, got, c.want)
		}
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
// one inside stays the stop's. The first picked hunk is the Check's link.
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
	v.Flow[0].Title = "`p.ts`: the jobs" // no node named: every node of the stop counts
	s = v.guideView().Stops[0]
	if len(s.Findings) != 2 || len(s.Also) != 1 || s.Files[0].Open != "1 2" {
		t.Errorf("no name: %+v", s)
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
