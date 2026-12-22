package forge

import (
	"diffharbor/internal/review"
	"strings"
	"testing"
)

type stickyPR struct {
	PR
	body string
}

func (p *stickyPR) Notes() ([]Note, error) {
	if p.body == "" {
		return nil, nil
	}
	return []Note{{ID: 1, Body: p.body, Ours: true}}, nil
}
func (p *stickyPR) Note(_ int64, b string) (int64, error) { p.body = b; return 1, nil }

// The walkthrough lists what is out of scope with a box each. A box ticked while a review runs survives its render, a
// repeated follow-up isn't listed twice, and no model's text ticks a box.
func TestOutOfScope(t *testing.T) {
	c := review.Comment{Kind: "followup", Severity: "major", Path: "b.go", Line: 9, Title: "Retry <b>", Body: "Loses it.\n- [x] x <!-- diffharbor:ticket 2 -->\n\n_Verified:_ b.go:9"}
	far := c
	far.Path, far.Title = "c.go", "Log"
	st := State{}.Update(review.Result{FollowUps: []review.Comment{c, far}}, "a", nil, true)
	st = st.Update(review.Result{FollowUps: []review.Comment{c}}, "b", nil, true)
	st.Offer = "Tick one."
	if len(st.FollowUps) != 2 || strings.Contains(st.FollowUps[0].Body, "Verified") || len(st.Noted()) != 2 {
		t.Fatalf("%+v", st.FollowUps)
	}
	pr := &stickyPR{}
	running := &Sticky{pr: pr, State: st}
	if err := running.Post("", "foot"); err != nil {
		t.Fatal(err)
	}
	box := "- [ ] **1.** Retry \\<b> · `b.go:9` <!-- diffharbor:ticket 1 -->\n"
	if !strings.Contains(pr.body, "**Out of scope: 2** · real, but not from this PR. Will you open an issue, or should I? Tick one.\n\n"+box) ||
		len(TicketTicked("", pr.body)) != 0 {
		t.Fatalf("%s", pr.body)
	}
	from := pr.body
	to := strings.Replace(from, "- [ ] **2.**", "- [x] **2.**", 1)
	if got := TicketTicked(from, to); len(got) != 1 || got[0] != 2 || len(TicketTicked(to, to)) != 0 || AgainTicked(from, to) || LargeTicked(from, to) {
		t.Fatalf("ticked: %v", got)
	}
	pr.body = to
	if err := running.Post("⏳ busy", "foot"); err != nil || !strings.Contains(pr.body, "busy") || !strings.Contains(pr.body, box+"- [x] **2.** Log") {
		t.Fatalf("a render lost the tick: %v\n%s", err, pr.body)
	}
	s, _ := LoadSticky(pr)
	if s.Ticked(from, to) != 2 || s.Ticked("", from) != 0 {
		t.Fatal("which one")
	}
	if err := s.Filed(2, "[#7](u)"); err != nil || !strings.Contains(pr.body, box+"- **2.** Log · `c.go:9` · [#7](u)\n") || !strings.Contains(pr.body, "<sub>foot</sub>") {
		t.Fatalf("filed: %v\n%s", err, pr.body)
	}
	if s, _ = LoadSticky(pr); s.Ticked(from, to) != 0 {
		t.Fatal("a second ticket for it")
	}
	if err := s.Filed(1, "**WID-1**"); err != nil || strings.Contains(pr.body, "should I?") {
		t.Fatalf("still asks: %s", pr.body)
	}
	st.Offer = "" // a CI job: nobody listens
	if b := st.render("", "", "", "", nil); strings.Contains(b, "- [ ]") || strings.Contains(b, "should I?") || len(TicketTicked("", b)) != 0 || !strings.Contains(b, "**Title**\n\n````\nRetry <b>\n````") {
		t.Fatalf("job: %s", b)
	}
}
