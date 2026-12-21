package gitlab

import (
	"diffharbor/internal/forge"
	"diffharbor/internal/review"
	"strings"
	"testing"
)

type pruned struct {
	forge.PR
	notes []forge.Note
	body  string
}

func (p *pruned) Summaries() ([]forge.Note, error) { return p.notes, nil }
func (p *pruned) Revise(_ int64, body string) error {
	p.body = body
	return nil
}

// The summary and a finding's discussion go through inert on their way out; read back, the discussion's prompt still
// names its entry in the summary, and a second pass over the pruned summary changes nothing.
func TestPruneInert(t *testing.T) {
	c := forge.Finding{Comment: review.Comment{Path: "a.go", Line: 1, Severity: "major", Title: "Costs $5 and $x$", Body: "Pay $5, not $6.\n/merge\n\n    /approve\n\n$$\nx\n$$", Fix: "/close\nprice := \"$5\"\n"}, OnDiff: true}
	d := forge.Finding{Comment: review.Comment{Path: "b.go", Line: 2, Severity: "major", Title: "Other", Body: "b"}, OnDiff: true}
	p := &pruned{notes: []forge.Note{{ID: 1, Ours: true, Body: inert(forge.Summary([]forge.Finding{c, d}, nil, nil, "info"))}}}
	forge.Prune(p, []forge.Thread{{Resolved: true, Body: inert(forge.Format(c, "suggestion"))}}, nil)
	got := p.body
	if strings.Contains(got, "a.go") || !strings.Contains(got, "In b.go around line 2: Other") {
		t.Fatal(got)
	}
	if again := inert(got); again != got {
		t.Errorf("inert twice:\n%s\nfirst:\n%s", again, got)
	}
}
