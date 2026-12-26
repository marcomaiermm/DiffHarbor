package main

import (
	"cmp"
	"diffharbor/cmd/diffharbor/tui"
	"diffharbor/internal/review"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"

	"github.com/charmbracelet/x/term"
)

// isTerminal reports whether a person sits at f.
func isTerminal(f *os.File) bool { return term.IsTerminal(f.Fd()) && os.Getenv("TERM") != "dumb" }

// colored reports whether f takes colors: a terminal, without NO_COLOR.
func colored(f *os.File) bool { return isTerminal(f) && os.Getenv("NO_COLOR") == "" }

// finding is a line of --agent's output; the last line is a summary.
type finding struct {
	Type       string `json:"type"`
	Path       string `json:"path"`
	Line       int    `json:"line"`
	Severity   string `json:"severity"`
	Title      string `json:"title"`
	Body       string `json:"body"`
	Suggestion string `json:"suggestion,omitempty"`
	Earlier    bool   `json:"earlier,omitempty"` // of an earlier review, still open
}

type summary struct {
	Type        string   `json:"type"`
	Findings    int      `json:"findings"`
	Critical    int      `json:"critical"`
	Major       int      `json:"major"`
	Minor       int      `json:"minor"`
	Nit         int      `json:"nit"`
	Fixed       int      `json:"fixed,omitempty"`        // earlier findings this review found fixed
	Unchanged   bool     `json:"unchanged,omitempty"`    // nothing changed since the last review: these are its findings
	NotReviewed []string `json:"not_reviewed,omitempty"` // files too large for the review, or of a part that failed
}

// show prints r as text (by file, the file with the worst finding first, then by severity), json (the Result) or
// agent (a finding per line, the most severe first, then a summary line). settled is how many earlier findings are
// fixed now, same whether this is the last review again.
func show(w io.Writer, r review.Result, settled int, same bool, format string) error {
	switch format {
	case "json":
		enc := json.NewEncoder(w)
		enc.SetEscapeHTML(false)
		enc.SetIndent("", "  ")
		return enc.Encode(r)
	case "agent":
		cs := slices.Clone(r.Comments)
		slices.SortStableFunc(cs, func(a, b review.Comment) int {
			return cmp.Or(review.Rank(b.Severity)-review.Rank(a.Severity), cmp.Compare(a.Path, b.Path), a.Line-b.Line)
		})
		enc := json.NewEncoder(w)
		enc.SetEscapeHTML(false) // code in bodies: < > & as they are
		n := map[string]int{}
		for _, c := range cs {
			n[c.Severity]++
			if err := enc.Encode(finding{"finding", c.Path, c.Line, c.Severity, c.Title, c.Body, c.Fix, c.Earlier}); err != nil {
				return err
			}
		}
		return enc.Encode(summary{"summary", len(cs), n["critical"], n["major"], n["minor"], n["nit"], settled, same, r.Failed})
	}
	r = cleaned(r)
	cs := byFile(r.Comments)
	var b strings.Builder
	if r.Summary != "" {
		b.WriteString(r.Summary + "\n")
	}
	for i, c := range cs {
		if i == 0 || c.Path != cs[i-1].Path {
			b.WriteString("\n" + c.Path + "\n")
		}
		earlier := ""
		if c.Earlier {
			earlier = " (earlier)"
		}
		fmt.Fprintf(&b, "  %-8s :%d  %s%s\n", c.Severity, c.Line, c.Title, earlier)
		b.WriteString(indent(c.Body, "    "))
		if c.Fix != "" {
			b.WriteString("    fix:\n" + indent(c.Fix, "      "))
		}
	}
	if len(cs) == 0 {
		b.WriteString("\nNo findings.\n")
	} else {
		var n []string
		for _, s := range counts(cs) {
			n = append(n, s.String())
		}
		fmt.Fprintf(&b, "\n%d finding(s): %s\n", len(cs), strings.Join(n, ", "))
	}
	if settled > 0 {
		fmt.Fprintf(&b, "%d earlier finding(s) fixed\n", settled)
	}
	if len(r.FollowUps) > 0 {
		b.WriteString("\nOut of scope, for an issue of its own:\n")
	}
	for _, c := range r.FollowUps {
		fmt.Fprintf(&b, "  %s :%d  %s\n%s", c.Path, c.Line, c.Title, indent(c.Body, "    "))
	}
	if len(r.Failed) > 0 {
		fmt.Fprintf(&b, "Not reviewed, too large or their part failed: %s\n", strings.Join(r.Failed, ", "))
	}
	_, err := io.WriteString(w, b.String())
	return err
}

// cleaned is r for a terminal: tui.Clean on all the model wrote.
func cleaned(r review.Result) review.Result {
	each := func(cs []review.Comment) []review.Comment {
		cs = slices.Clone(cs)
		for i := range cs {
			c := &cs[i]
			for _, s := range []*string{&c.Path, &c.Severity, &c.Title, &c.Body, &c.Fix} {
				*s = tui.Clean(*s)
			}
		}
		return cs
	}
	r.Summary, r.Comments, r.FollowUps, r.Failed = tui.Clean(r.Summary), each(r.Comments), each(r.FollowUps), slices.Clone(r.Failed)
	for i, f := range r.Failed {
		r.Failed[i] = tui.Clean(f)
	}
	return r
}

// indent puts p before each line of s, which ends with a newline.
func indent(s, p string) string {
	s = strings.TrimRight(s, "\n")
	if s == "" {
		return ""
	}
	return p + strings.ReplaceAll(s, "\n", "\n"+p) + "\n"
}

// byFile is cs by file, the file with the worst finding first, then by severity.
func byFile(cs []review.Comment) []review.Comment {
	cs = slices.Clone(cs)
	worst := map[string]int{}
	for _, c := range cs {
		worst[c.Path] = max(worst[c.Path], review.Rank(c.Severity))
	}
	slices.SortStableFunc(cs, func(a, b review.Comment) int {
		return cmp.Or(worst[b.Path]-worst[a.Path], cmp.Compare(a.Path, b.Path), review.Rank(b.Severity)-review.Rank(a.Severity), a.Line-b.Line)
	})
	return cs
}

// count is how many findings have a severity.
type count struct {
	severity string
	n        int
}

func (c count) String() string { return fmt.Sprintf("%d %s", c.n, c.severity) }

// counts is cs's severities that occur, the worst first.
func counts(cs []review.Comment) []count {
	var out []count
	for _, s := range slices.Backward(review.Severities) {
		n := 0
		for _, c := range cs {
			if c.Severity == s {
				n++
			}
		}
		if n > 0 {
			out = append(out, count{s, n})
		}
	}
	return out
}
