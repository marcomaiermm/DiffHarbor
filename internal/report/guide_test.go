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
