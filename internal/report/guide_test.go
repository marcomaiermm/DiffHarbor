package report

import (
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
