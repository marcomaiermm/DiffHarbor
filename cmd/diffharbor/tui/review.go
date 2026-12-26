// Package tui is the CLI's screens: `diffharbor` in a terminal, and review and show there.
package tui

import (
	"diffharbor/internal/review"
	"strings"
	"time"
)

// Review is the last review of a branch, as the CLI keeps it: the TUI opens it again, and the next review only reads
// what changed since.
type Review struct {
	Repo        string            `json:"repo"`   // the repo's git dir, shared by its worktrees
	Branch      string            `json:"branch"` // "detached at <commit>" without one
	Scope       string            `json:"scope"`  // branch, uncommitted, or base:<ref>
	Against     string            `json:"against"`
	Server      string            `json:"server"` // the URL of the one that reviewed
	Base        string            `json:"base"`
	Head        string            `json:"head"` // the snapshot commit
	Tree        string            `json:"tree"`
	Time        time.Time         `json:"time"`
	Took        time.Duration     `json:"took"`
	Files       int               `json:"files"`          // changed files
	Read        int               `json:"read,omitempty"` // of them, what this review read, where the server says
	Incremental bool              `json:"incremental,omitempty"`
	Summary     string            `json:"summary,omitempty"`
	Stats       string            `json:"stats,omitempty"`
	Failed      []string          `json:"failed,omitempty"`
	Patches     map[string]string `json:"patches,omitempty"` // review.Carry's
	Unread      []string          `json:"unread,omitempty"`  // and its Unread
	Result      review.Result     `json:"result"`            // the server's, without the findings: for --json
	Findings    []Finding         `json:"findings"`
}

// State is what became of a finding.
type State string

// The states. Applied, Done and Skipped are the person's word, Settled the next review's.
const (
	Open    State = "open"
	Applied State = "applied"
	Done    State = "done"
	Skipped State = "skipped"
	Settled State = "settled"
)

// Finding is a finding of this review or an earlier one.
type Finding struct {
	review.Comment
	State    State `json:"state"`
	FollowUp bool  `json:"follow_up,omitempty"` // out of the change's scope
	Earlier  bool  `json:"earlier,omitempty"`   // from a review before the last one
	Old      bool  `json:"old,omitempty"`       // settled before the last review: kept for the next one, not shown
	Off      int   `json:"off,omitempty"`       // Applied: the lines from its line to where the fix was written, both in the file as reviewed
}

// off is Off, 0 once the fix is taken back.
func (f Finding) off() int {
	if f.State == Applied {
		return f.Off
	}
	return 0
}

// Earlier is r as the server takes it for the next review.
func (r *Review) Earlier() review.Earlier {
	e := review.Earlier{Head: r.Head, Patches: r.Patches, Unread: r.Unread}
	for _, f := range r.Findings {
		p := review.Past{Comment: f.Comment, State: map[State]string{Open: "open", Skipped: "declined"}[f.State]}
		p.Comment.Line += f.off() // where the fix is: undo needs that line to move along
		switch {
		case f.FollowUp:
			p.State = "followup"
		case p.State == "":
			p.State = "fixed"
		}
		e.Findings = append(e.Findings, p)
	}
	return e
}

// Follow puts the findings of last, the review before r, in front of r's own, by what c says became of them.
func (r *Review) Follow(last *Review, c review.Carry) {
	fixed, back := map[int]bool{}, map[int]bool{}
	for _, i := range c.Fixed {
		fixed[i] = true
	}
	for _, i := range c.Back {
		back[i] = true
	}
	var fs []Finding
	for i, f := range last.Findings {
		if back[i] || f.FollowUp && r.has(f) { // r has it anew
			continue
		}
		f.Earlier = true
		f.Old = f.State != Open
		if p, ok := c.Moved[i]; ok {
			f.Path, f.Line = p.Path, p.Line-f.off()
		}
		if fixed[i] && f.State == Open {
			f.State = Settled
		}
		fs = append(fs, f)
	}
	r.Findings = append(fs, r.Findings...)
	if c.Incremental && last.Summary != "" { // it saw a few files, the last one the whole change
		r.Summary = last.Summary
	}
}

func (r *Review) has(f Finding) bool {
	for _, o := range r.Findings {
		if o.FollowUp && o.Same(f.Comment) {
			return true
		}
	}
	return false
}

// Open is r's open findings, and those out of scope apart.
func (r *Review) Open() (findings, followUps []review.Comment) {
	findings = []review.Comment{}
	for _, f := range r.Findings {
		f.Comment.Earlier = f.Earlier
		switch {
		case f.State != Open:
		case f.FollowUp:
			followUps = append(followUps, f.Comment)
		default:
			findings = append(findings, f.Comment)
		}
	}
	return findings, followUps
}

// Settled is how many findings r found fixed.
func (r *Review) Settled() int {
	n := 0
	for _, f := range r.Findings {
		if f.State == Settled && !f.Old {
			n++
		}
	}
	return n
}

// Clean is s without what a terminal would act on: the models read untrusted code and may repeat its escape sequences.
func Clean(s string) string {
	return strings.Map(func(r rune) rune {
		if r == '\n' || r == '\t' || r >= ' ' && r != 0x7f && (r < 0x80 || r > 0x9f) && (r < 0x202a || r > 0x202e) && (r < 0x2066 || r > 0x2069) {
			return r
		}
		return -1
	}, s)
}
