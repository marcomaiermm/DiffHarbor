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
// B shows stops 1 and 3, D stop 2, A only stop 1 again; C has no stop's box.
func TestOpenFlows(t *testing.T) {
	r := &Route{
		Nodes: []RNode{{ID: "a", Stop: 1}, {ID: "b", Stop: 3}, {ID: "b2", Stop: 1}, {ID: "c"}, {ID: "d", Stop: 2}, {ID: "t"}},
		Edges: []REdge{{From: "b", To: "b2", Flow: "B"}, {From: "c", To: "t", Flow: "C"}, {From: "d", To: "t", Flow: "D"}},
		Flows: []RFlow{{ID: "A", Entry: "a"}, {ID: "D", Entry: "d"}, {ID: "B", Entry: "b"}, {ID: "C", Entry: "c"}}, // D before B: the order comes from the stops
	}
	openFlows(r)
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
	v := &view{}
	v.Diff = "diff --git a/src/svc.ts b/src/svc.ts\n--- a/src/svc.ts\n+++ b/src/svc.ts\n@@ -1 +1 @@\n-a\n+b\n"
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
	if len(got) != 4 || got[2].Href != "" || got[3].How != "outside the PR, still calls it" || got[0].At != "svc.ts:4" || got[0].Href != "#src/svc.ts:4" || got[1].At != "line 9" || got[1].How != "reads" ||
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
