package forge

import (
	"cmp"
	"diffharbor/internal/diff"
	"diffharbor/internal/review"
	"diffharbor/internal/text"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"log"
	"maps"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// State is what the walkthrough comment remembers between reviews, stored in the comment itself.
type State struct {
	SHA     string            `json:"sha"` // last reviewed head
	Summary string            `json:"summary"`
	Files   map[string]string `json:"files"`
	Diagram string            `json:"diagram"`
	Effort  int               `json:"effort"`
	Risk    *Risk             `json:"risk,omitempty"`   // nil in a sticky from before it existed
	Patches map[string]string `json:"patches"`          // diff.PatchIDs at SHA: what a push has to change to get reviewed
	Large   bool              `json:"large,omitempty"`  // someone asked for all parts: later pushes get them too
	Drafts  bool              `json:"drafts,omitempty"` // someone asked for a review of the draft: drafts opt_in reviews its pushes
	// Unreviewed is the files the last review left out: past its size limit, or in a part that failed. Each review
	// gets every file not reviewed yet, so its own list is the whole of them.
	Unreviewed []string `json:"unreviewed,omitempty"`
	// The report's reading order and the questions for a person, from the last full review that asked for them.
	Flow      []review.Step     `json:"flow,omitempty"`
	Decisions []review.Decision `json:"decisions,omitempty"`
	Story     review.Story      `json:"story,omitzero"`
	Brief     []review.Sentence `json:"brief,omitempty"`
	Report    string            `json:"report,omitempty"` // the report's URL, "" = none
	// The report folder's secret in its URL. Here, as only who can read the PR sees this comment; kept across pushes,
	// restarts and a close, so a reopened PR's report comes back at its old link.
	Secret string `json:"secret,omitempty"`
	// Replaces links the walkthrough of a former bot user whose state this one took over, "" = none.
	Replaces string `json:"replaces,omitempty"`
	// The findings' threads after the last review, under the merge risk: Rows' first of each group and its count,
	// and the URL a row's ID follows (Links().Thread).
	Open      []Row  `json:"open,omitempty"`
	OpenN     int    `json:"open_n,omitempty"`
	Resolved  []Row  `json:"resolved,omitempty"`
	ResolvedN int    `json:"resolved_n,omitempty"`
	Threads   string `json:"threads,omitempty"`
	// What the reviews found out of the PR's scope, numbered from 1 in this order for good: a ticket is asked for by
	// number. Offer says what a ticked box does, "" where nobody listens: the list then has each ticket to copy.
	FollowUps []FollowUp `json:"follow_ups,omitempty"`
	Offer     string     `json:"offer,omitempty"`
}

// FollowUp is a finding for a ticket of its own.
type FollowUp struct {
	Severity string `json:"sev,omitempty"`
	Title    string `json:"title"`
	Path     string `json:"path,omitempty"`
	Line     int    `json:"line,omitempty"`
	Body     string `json:"body"`
	Ticket   string `json:"ticket,omitempty"` // the ticket opened for it, a link or its key; "" = none yet
}

// maxFollowUps is the follow-ups a walkthrough keeps, and followUpBody how much of each text: it is in the comment
// twice, once in the state, and GitHub takes 65,536 characters.
const maxFollowUps, followUpBody = 6, 1000

// Place is where the follow-up is, "a.go:12".
func (f FollowUp) Place() string {
	at := text.OneLine(f.Path, 200)
	if f.Line > 0 {
		at += fmt.Sprintf(":%d", f.Line)
	}
	return at
}

// Noted are the follow-ups as findings: a later review doesn't report them again.
func (st State) Noted() []review.Comment {
	var cs []review.Comment
	for _, f := range st.FollowUps {
		cs = append(cs, review.Comment{Title: f.Title, Path: f.Path, Line: f.Line})
	}
	return cs
}

// Row is a finding's thread in the walkthrough's list.
type Row struct {
	Severity string `json:"sev,omitempty"`
	Title    string `json:"title"`
	Path     string `json:"path,omitempty"`
	Line     int    `json:"line,omitempty"`
	ID       int64  `json:"id,omitempty"`    // its first comment's, 0 = no thread to link
	Tag      string `json:"tag,omitempty"`   // open: "new", "back", …; "" from an earlier review
	Fixed    string `json:"fixed,omitempty"` // resolved by our reply: the commit, 7 chars; "" = by someone
}

// Rows is rs most severe first, then by place, cut to what a list shows, and how many there are.
func Rows(rs []Row) ([]Row, int) {
	slices.SortStableFunc(rs, func(a, b Row) int {
		return cmp.Or(review.Rank(b.Severity)-review.Rank(a.Severity), strings.Compare(a.Path, b.Path), a.Line-b.Line)
	})
	if len(rs) == 0 {
		return nil, 0
	}
	return rs[:min(len(rs), shown)], len(rs)
}

const stickyMark = "<!-- diffharbor:walkthrough -->"

var stateTag = regexp.MustCompile(`<!-- diffharbor:state ([A-Za-z0-9+/=]+) -->`)

// Sticky is our walkthrough comment on the PR; id 0 means not posted yet.
type Sticky struct {
	pr      PR
	id      int64
	body    string // as LoadSticky read it
	State   State
	Ask     string        // AskLarge's box under the banner, "" = none
	Again   string        // AskAgain's box above the footer, "" = none
	Outline *diff.Outline // of this review's whole diff: tests and mechanical edits folded away; nil = not known yet
}

const (
	largeMark = "<!-- diffharbor:large -->"
	againMark = "<!-- diffharbor:again -->"
)

var (
	largeBox = regexp.MustCompile(`(?m)^- \[([ xX])\] .*` + largeMark)
	againBox = regexp.MustCompile(`(?m)^- \[([ xX])\] .*` + againMark)
)

// AskLarge offers a review of the changed files in parts. On GitHub (box) it is a box: ticking it edits our
// comment, which GitHub allows only users with write access, and sends an issue_comment "edited" webhook.
// GitLab lets only the author and maintainers tick boxes in a comment, developers not, so there it asks for a
// `@bot review all` comment.
func AskLarge(files, all, parts int, box bool, bot string) string {
	what := fmt.Sprintf("all %d files", all)
	if files < all {
		what = fmt.Sprintf("%d of %d files", files, all)
	}
	if !box {
		return fmt.Sprintf("Comment `@%s review all` to **review %s** in %d parts (about %d× the time and tokens)", bot, what, parts, parts)
	}
	return fmt.Sprintf("- [ ] **Review %s** in %d parts (about %d× the time and tokens) %s", what, parts, parts, largeMark)
}

// LargeTicked reports whether an edit of our walkthrough from → to ticked the AskLarge box.
func LargeTicked(from, to string) bool {
	f, t := largeBox.FindStringSubmatch(from), largeBox.FindStringSubmatch(to)
	return f != nil && t != nil && f[1] == " " && t[1] != " "
}

// AskAgain is the walkthrough's box for a full review, as `@bot review` asks for one. Ticking it edits our comment,
// which GitHub and Forgejo allow users with write access and GitLab the maintainers; anyone else comments. Only a
// finished review shows it (render): the review's first render drops it, its last shows it unticked.
func AskAgain(bot string) string {
	return fmt.Sprintf("- [ ] **Review again**, or comment `@%s review` %s", bot, againMark)
}

// AgainTicked reports whether an edit of our walkthrough from → to ticked the AskAgain box. A GitLab note event has
// no from (""): there a ticked box counts, as our renders never tick it.
func AgainTicked(from, to string) bool {
	f, t := againBox.FindStringSubmatch(from), againBox.FindStringSubmatch(to)
	return t != nil && t[1] != " " && (from == "" || f != nil && f[1] == " ")
}

// ticketBox is a follow-up's line while it has no ticket: its tick and its number.
var ticketBox = regexp.MustCompile(`(?m)^- \[([ xX])\] .*<!-- diffharbor:ticket (\d+) -->\r?$`)

// TicketTicked is the follow-ups whose box an edit of our walkthrough from → to ticked, by number. Without a from
// (GitLab) every ticked one, as in AgainTicked.
func TicketTicked(from, to string) []int {
	was := map[string]bool{}
	for _, m := range ticketBox.FindAllStringSubmatch(from, -1) {
		was[m[2]] = m[1] == " "
	}
	var ns []int
	for _, m := range ticketBox.FindAllStringSubmatch(to, -1) {
		if n, _ := strconv.Atoi(m[2]); m[1] != " " && (from == "" || was[m[2]]) && !slices.Contains(ns, n) {
			ns = append(ns, n)
		}
	}
	return ns
}

// Ticked is the follow-up to open a ticket for of those the edit from → to ticked: the first still ticked, 0 when none
// is. Filed unticks a box, and on GitLab each edit of ours brings the ticks left once more.
func (s *Sticky) Ticked(from, to string) int {
	still := TicketTicked("", s.body)
	for _, n := range TicketTicked(from, to) {
		if slices.Contains(still, n) && n >= 1 && n <= len(s.State.FollowUps) {
			return n
		}
	}
	return 0
}

// Filed writes follow-up n's ticket into the walkthrough as it stands, a review's banner and footer untouched; ""
// unticks its box. It reads the comment anew: the ticket took a while.
func (s *Sticky) Filed(n int, ticket string) error {
	now, err := LoadSticky(s.pr)
	if err != nil {
		return err
	}
	if now.id == 0 || n < 1 || n > len(now.State.FollowUps) {
		return nil // deleted meanwhile
	}
	f := &now.State.FollowUps[n-1]
	f.Ticket = cmp.Or(ticket, f.Ticket)
	body := ticketBox.ReplaceAllStringFunc(now.body, func(l string) string {
		if m := ticketBox.FindStringSubmatch(l); m[2] != strconv.Itoa(n) {
			return l
		}
		return now.State.followUp(n)
	})
	body = scopeLine.ReplaceAllLiteralString(body, now.State.scope())
	body = stateTag.ReplaceAllLiteralString(body, now.State.tag())
	_, err = s.pr.Note(now.id, body)
	return err
}

// LoadSticky finds the walkthrough comment. Only our bot's comment counts: its state decides what gets re-reviewed.
// Without one of its own, the newest alias's walkthrough (a former bot user) gives its state to a new one: not ours to edit.
func LoadSticky(pr PR) (*Sticky, error) {
	ns, err := pr.Notes()
	if err != nil {
		return nil, err
	}
	s := &Sticky{pr: pr}
	var old *Note
	for _, n := range ns {
		if !n.Ours || !strings.Contains(n.Body, stickyMark) {
			continue
		}
		if !n.Alias {
			s.id, s.body, s.State = n.ID, n.Body, parseState(n.Body)
			return s, nil
		}
		old = &n // notes come oldest first: after two token changes the last alias's state is the newest
	}
	if old != nil { // #note_: only GitLab has aliases
		s.State = parseState(old.Body)
		s.State.Replaces = fmt.Sprintf("Replaces [the walkthrough](#note_%d) of @%s, the bot's former user.", old.ID, old.Login)
	}
	return s, nil
}

func parseState(body string) State {
	var st State
	if m := stateTag.FindStringSubmatch(body); m != nil {
		if b, err := base64.StdEncoding.DecodeString(m[1]); err == nil {
			_ = json.Unmarshal(b, &st)
		}
	}
	return st
}

var effort = []string{"", "1 (Trivial)", "2 (Simple)", "3 (Moderate)", "4 (Complex)", "5 (Very complex)"}

// Risk is the merge risk after a review: 0 (nothing open) to 5 (a critical finding open), and what it counts.
type Risk struct {
	Score int    `json:"score"`
	Why   string `json:"why"`
}

// Risked scores what is still open: cs, the open findings (a folded one counts as a nit, one with no severity as
// a minor), and failing, the tests and packages that fail. 5 a critical one; 4 two majors or anything failing;
// 3 one major; 2 a minor; 1 a nit; 0 nothing.
func Risked(cs []review.Comment, failing int) Risk {
	var n [4]int // nit, minor, major, critical
	for _, c := range cs {
		sev := review.Rank(c.Severity)
		if sev == 0 {
			sev = review.Rank("minor")
		}
		if c.Fold {
			sev = 1
		}
		n[sev-1]++
	}
	var why []string
	if failing > 0 {
		why = append(why, text.Count(failing, "failing test"))
	}
	for i, w := range slices.Backward(review.Severities) {
		if n[i] > 0 {
			why = append(why, text.Count(n[i], w))
		}
	}
	r := Risk{Why: strings.Join(why, ", ")}
	switch {
	case n[3] > 0:
		r.Score = 5
	case failing > 0 || n[2] > 1:
		r.Score = 4
	case n[2] == 1:
		r.Score = 3
	case n[1] > 0:
		r.Score = 2
	case n[0] > 0:
		r.Score = 1
	}
	return r
}

// String is the score with its band's colour, 🟢 0-1, 🟡 2-3, 🔴 4-5, and what is open, "nothing" said too.
func (r Risk) String() string {
	s := fmt.Sprintf("%s %d/5", []string{"🟢", "🟡", "🔴"}[min(max(r.Score, 0), 5)/2], r.Score)
	if r.Why == "" {
		return s + " · nothing open"
	}
	return s + " · " + r.Why + " open"
}

// shown is the list items a walkthrough section shows; the report has all.
const shown = 15

// render: banner on top, what a person has to look at, then the walkthrough of the last finished review with
// tests, data, docs and mechanical edits folded, the box for another review under a footer's review, the state hidden
// at the end.
func (st State) render(banner, ask, again, footer string, o *diff.Outline) string {
	var b strings.Builder
	b.WriteString(stickyMark + "\n")
	if banner != "" {
		b.WriteString("> [!NOTE]\n> " + banner + "\n\n")
	}
	if ask != "" {
		b.WriteString(ask + "\n\n")
	}
	if o == nil {
		o = &diff.Outline{}
	}
	if st.SHA != "" {
		if st.Report != "" {
			fmt.Fprintf(&b, "📖 **[Read this PR with the report](%s)**: reading order with the diff, commits, tests as cases\n\n", st.Report)
		}
		if s := st.Story; s.Before != "" && s.After != "" {
			// a backslash breaks the line on GitLab too, which joins two lines a plain newline separates
			fmt.Fprintf(&b, "**Before:** %s\\\n**After:** %s\n\n", text.OneLine(s.Before, 300), text.OneLine(s.After, 300))
		}
		if len(st.Decisions) > 0 {
			b.WriteString("**For you to decide**\n")
			for _, d := range st.Decisions {
				b.WriteString("- " + text.OneLine(d.Text, 300) + "\n")
			}
			b.WriteString("\n")
		}
		if len(o.Weakened) > 0 {
			b.WriteString("**⚠️ Tests to check**\n" + list(o.Weakened, func(f diff.Flag) string { return "`" + f.At + "` " + f.What }) + "\n\n")
		}
		if n := len(st.Unreviewed); n > 0 { // findings cover only part of the PR: said before anything reads as whole
			b.WriteString(fold("⚠️ <strong>Not reviewed: "+text.Count(n, "file")+"</strong>, past the size one review reads or in a part that failed: no finding covers them",
				list(st.Unreviewed, func(f string) string { return "`" + f + "`" }), false, false) + "\n\n")
		}
		var w strings.Builder // the walkthrough
		w.WriteString(st.Summary + "\n\n")
		skip := o.Skippable()
		kinds := map[string][]string{}
		for _, f := range slices.Sorted(maps.Keys(st.Files)) {
			if !skip[f] {
				kinds[diff.Kind(f)] = append(kinds[diff.Kind(f)], f)
			}
		}
		if code := kinds["code"]; len(code) > 0 { // folded like the sections below: as many rows as a list shows
			t := "| File | Change |\n|---|---|"
			for _, f := range code[:min(len(code), shown)] {
				t += fmt.Sprintf("\n| `%s` | %s |", f, strings.ReplaceAll(st.Files[f], "|", `\|`))
			}
			if len(code) > shown {
				t += fmt.Sprintf("\n\n… %d more files", len(code)-shown)
			}
			if g := st.groups(code); g != "" { // the steps first, the files one by one a fold deeper
				t = g + "\n\n" + fold("<strong>File by file</strong>", t, false, false)
			}
			w.WriteString(fold("📂 <strong>Changes: "+text.Count(len(code), "file")+"</strong>", t, false, false) + "\n\n")
		}
		if tests := kinds["test"]; len(tests) > 0 || len(o.Added) > 0 {
			var sum []string
			if len(tests) > 0 {
				sum = append(sum, text.Count(len(tests), "file"))
			}
			sum = append(sum, text.Count(len(o.Added), "new case"))
			if len(o.Removed) > 0 {
				sum = append(sum, fmt.Sprintf("%d deleted", len(o.Removed)))
			}
			// the case, not its file: diff.Outline writes "path: case"
			cases := list(o.Added, func(c string) string { _, n, _ := strings.Cut(c, ": "); return n })
			w.WriteString(fold("🧪 <strong>Tests: "+strings.Join(sum, ", ")+"</strong>", cases, false, false) + "\n\n")
		}
		if other := slices.Concat(kinds["data"], kinds["doc"]); len(other) > 0 {
			w.WriteString(fold("📄 <strong>Data and docs: "+text.Count(len(other), "file")+"</strong>",
				list(other, func(f string) string { return "`" + f + "`" }), false, false) + "\n\n")
		}
		if len(o.Mechanical) > 0 {
			w.WriteString(fold("🔁 <strong>Mechanical: "+text.Count(len(skip), "file")+" to skim</strong>", list(o.Mechanical, func(g diff.Group) string {
				s := fmt.Sprintf("%s (%d): `%s`", g.What, len(g.Files), strings.Join(g.Files[:min(len(g.Files), 5)], "`, `"))
				if len(g.Files) > 5 {
					s += ", …"
				}
				return s
			}), false, false) + "\n\n")
		}
		if st.Diagram != "" {
			w.WriteString(fold("🔀 <strong>Sequence diagram</strong>", "```mermaid\n"+st.Diagram+"\n```", false, false) + "\n\n")
		}
		if st.Effort > 0 && st.Effort < len(effort) {
			w.WriteString("**Estimated code review effort:** " + effort[st.Effort] + "\n\n")
		}
		if walk := strings.TrimSpace(w.String()); walk != "" { // nothing to review: no empty fold
			b.WriteString(fold("<strong>Walkthrough</strong>", walk, true, false) + "\n\n")
		}
		if st.Risk != nil {
			fmt.Fprintf(&b, "**Merge Risk:** %s · up to `%s`\n\n", st.Risk, st.SHA[:min(len(st.SHA), 7)])
		}
		b.WriteString(st.findings() + st.outOfScope())
	}
	if again != "" && footer != "" { // after a review: a banner alone (reviewing, skipped, failed) says what to do
		b.WriteString(again + "\n\n")
	}
	if st.Replaces != "" {
		b.WriteString("<sub>" + st.Replaces + "</sub>\n\n")
	}
	if footer != "" {
		b.WriteString("<sub>" + footer + "</sub>\n")
	}
	b.WriteString(st.tag())
	return b.String()
}

// tag is the state as the comment hides it, for stateTag.
func (st State) tag() string {
	j, _ := json.Marshal(st) //nolint:gosec // the report's secret is for who reads the PR, as this comment
	return "<!-- diffharbor:state " + base64.StdEncoding.EncodeToString(j) + " -->"
}

// outOfScope is the list of follow-ups, "" without any: a box each and the offer to open its ticket, their texts
// folded. Without an offer, a job nobody can answer, each is a ticket to copy.
func (st State) outOfScope() string {
	if len(st.FollowUps) == 0 {
		return ""
	}
	what := "What they are about"
	if st.Offer == "" {
		what = "Issues to copy"
	}
	var ls, ts []string
	for i, f := range st.FollowUps {
		ls = append(ls, st.followUp(i+1))
		t := fmt.Sprintf("**%d. %s** · %s\n\n%s", i+1, linkText(f.Title), span(f.Place()), f.Body)
		if st.Offer == "" {
			t = fmt.Sprintf("**%d.** %s", i+1, CopyTicket(f.Title, f.Body+"\n\n"+f.Place()))
		}
		ts = append(ts, t)
	}
	return st.scope() + "\n\n" + strings.Join(ls, "\n") + "\n\n" + fold(what, strings.Join(ts, "\n\n---\n\n"), false, false) + "\n\n"
}

// scopeLine is scope's line in the comment.
var scopeLine = regexp.MustCompile(`(?m)^\*\*Out of scope: \d+\*\*.*$`)

// scope is the line over the list, with the question while a follow-up has no ticket.
func (st State) scope() string {
	s := fmt.Sprintf("**Out of scope: %d** · real, but not from this PR", len(st.FollowUps))
	if st.Offer != "" && slices.ContainsFunc(st.FollowUps, func(f FollowUp) bool { return f.Ticket == "" }) {
		s += ". Will you open an issue, or should I? " + st.Offer
	}
	return s
}

// followUp is follow-up n's line in the list: with its ticket, or the box that asks for one.
func (st State) followUp(n int) string {
	f := st.FollowUps[n-1]
	s := fmt.Sprintf("**%d.** %s · %s", n, linkText(f.Title), span(f.Place()))
	switch {
	case f.Ticket != "":
		return "- " + s + " · " + f.Ticket
	case st.Offer == "":
		return "- " + s
	}
	return fmt.Sprintf("- [ ] %s <!-- diffharbor:ticket %d -->", s, n)
}

// CopyTicket is a ticket for a person to copy into a tracker we don't reach: title and body each in a block, which the
// forges give a copy button.
func CopyTicket(title, body string) string {
	return "**Title**\n\n" + review.Fence(text.OneLine(title, 200)) + "\n\n**Description**\n\n" + review.Fence(body)
}

// groups is the changed code files by the reading order's steps, one row a step: its files and why they belong
// together; files in no step share a last row. "" without two rows: nothing to group.
func (st State) groups(code []string) string {
	cell := func(s string) string { return strings.ReplaceAll(text.OneLine(s, 200), "|", `\|`) }
	names := func(fs []string) string {
		var out []string
		for _, f := range fs[:min(len(fs), 5)] {
			if p := strings.Split(f, "/"); len(p) > 2 { // with its folder: two review.go in one PR are common
				f = strings.Join(p[len(p)-2:], "/")
			}
			out = append(out, "`"+strings.ReplaceAll(f, "|", `\|`)+"`")
		}
		if len(fs) > 5 {
			out = append(out, "…")
		}
		return strings.Join(out, ", ")
	}
	rest := slices.Clone(code)
	var rows []string
	for _, step := range st.Flow {
		var fs []string
		for _, f := range step.Files {
			if i := slices.Index(rest, f); i >= 0 { // still in the PR, and in no earlier step
				fs, rest = append(fs, f), slices.Delete(rest, i, i+1)
			}
		}
		if len(fs) > 0 {
			rows = append(rows, fmt.Sprintf("| %s | %s | %s |", cell(step.Title), names(fs), cell(step.Why)))
		}
	}
	if len(rest) > 0 && len(rows) > 0 {
		why := ""
		if len(rest) == 1 {
			why = st.Files[rest[0]]
		}
		rows = append(rows, fmt.Sprintf("| Other | %s | %s |", names(rest), cell(why)))
	}
	if len(rows) < 2 {
		return ""
	}
	return "| Step | Files | Why |\n|---|---|---|\n" + strings.Join(rows, "\n")
}

// findings is the list of open findings and the resolved ones folded, "" without either.
func (st State) findings() string {
	s := ""
	if st.OpenN > 0 {
		s = fmt.Sprintf("**Open: %d**\n%s\n\n", st.OpenN, st.rows(st.Open, st.OpenN, true))
	}
	if st.ResolvedN > 0 {
		s += fold(fmt.Sprintf("✅ Resolved: %d", st.ResolvedN), st.rows(st.Resolved, st.ResolvedN, false), false, false) + "\n\n"
	}
	return s
}

// rows lists a group of Row, n in all: an open one with its severity, place and tag, a resolved one with how.
func (st State) rows(rs []Row, n int, open bool) string {
	l := list(rs, func(r Row) string {
		var out []string
		if b, ok := badge[r.Severity]; ok && open {
			out = append(out, "**"+b+"**")
		}
		t := linkText(r.Title)
		if r.ID > 0 && st.Threads != "" {
			t = fmt.Sprintf("[%s](%s%d)", t, st.Threads, r.ID)
		}
		out = append(out, t)
		switch {
		case open:
			at := text.OneLine(r.Path, 200)
			if r.Line > 0 {
				at += fmt.Sprintf(":%d", r.Line)
			}
			out = append(out, span(at))
			if r.Tag != "" {
				out = append(out, r.Tag)
			}
		case r.Fixed != "":
			out = append(out, "fixed in `"+r.Fixed+"`")
		default:
			out = append(out, "resolved")
		}
		return strings.Join(out, " · ")
	})
	if n > len(rs) { // the state keeps only the rows a list shows
		l += fmt.Sprintf("\n- … %d more", n-len(rs))
	}
	return l
}

// span is s as a code span its own backticks can't close: a file's name is the PR author's. The delimiter is one
// longer than any run in s, padded as markdown wants it around a backtick.
func span(s string) string {
	longest := 0
	for _, run := range ticks.FindAllString(s, -1) {
		longest = max(longest, len(run))
	}
	if longest == 0 {
		return "`" + s + "`"
	}
	d := strings.Repeat("`", longest+1)
	return d + " " + s + " " + d
}

var ticks = regexp.MustCompile("`+")

// linkText is a title, model output about untrusted code, as one bounded line that can't leave its link or list
// item: its code spans stay, single backticks paired as markdown pairs them (an odd one would take the rest of the
// line into a span: then none stay), brackets, tags and backslashes outside them escaped.
func linkText(s string) string {
	s = ticks.ReplaceAllString(text.OneLine(s, 150), "`")
	if strings.Count(s, "`")%2 == 1 {
		s = text.OneLine(strings.ReplaceAll(s, "`", ""), 150)
	}
	parts := strings.Split(s, "`")
	for i := 0; i < len(parts); i += 2 {
		parts[i] = strings.NewReplacer(`\`, `\\`, "[", `\[`, "]", `\]`, "<", `\<`).Replace(parts[i])
	}
	return strings.Join(parts, "`")
}

// list is up to shown items as a markdown list, then how many more.
func list[T any](items []T, line func(T) string) string {
	var out []string
	for _, it := range items[:min(len(items), shown)] {
		out = append(out, "- "+line(it))
	}
	if len(items) > shown {
		out = append(out, fmt.Sprintf("- … %d more", len(items)-shown))
	}
	return strings.Join(out, "\n")
}

// Update folds a review into the state. Incremental reviews only see some files: the rest of the walkthrough stays.
func (st State) Update(r review.Result, sha string, prFiles []string, full bool) State {
	files := map[string]string{}
	for _, f := range prFiles {
		if c, ok := st.Files[f]; ok {
			files[f] = c
		}
		if c, ok := r.Walkthrough[f]; ok {
			files[f] = text.OneLine(c, 200)
		}
	}
	d := strings.TrimSpace(r.Diagram)
	d = strings.ReplaceAll(strings.TrimSuffix(strings.TrimPrefix(d, "```mermaid"), "```"), "```", "")
	if full || st.Summary == "" {
		st.Summary = r.Summary
	}
	if full || st.Diagram == "" {
		st.Diagram = text.Truncate(strings.TrimSpace(d), 4000)
	}
	if full || st.Effort == 0 {
		st.Effort = min(max(r.Effort, 0), 5)
	}
	if full || st.Flow == nil {
		st.Flow, st.Decisions, st.Story = r.Flow, r.Decisions, r.Story
	}
	if full {
		st.Brief = r.Brief
	}
	for _, c := range r.FollowUps {
		if len(st.FollowUps) < maxFollowUps && !slices.ContainsFunc(st.Noted(), c.Same) {
			body := strings.ReplaceAll(c.Body, "<!--", "<\u200b!--") // no mark of ours from a model: a box that reads as ticked
			if at := checked.FindStringIndex(body); at != nil {      // the verifier's lines are for the finding, not for a ticket
				body = body[:at[0]]
			}
			body = text.Truncate(strings.TrimSpace(body), followUpBody)
			if strings.Count("\n"+body, "\n```")%2 == 1 { // cut inside a snippet: open, it would take the rest of the comment
				body += "\n```"
			}
			st.FollowUps = append(st.FollowUps, FollowUp{c.Severity, text.OneLine(strings.ReplaceAll(c.Title, "<!--", "<\u200b!--"), 150), c.Path, c.Line, body, ""})
		}
	}
	st.SHA, st.Files = sha, files
	return st
}

// Write posts or edits the walkthrough comment. Failures only log: the review itself still counts.
func (s *Sticky) Write(banner, footer string) {
	if err := s.Post(banner, footer); err != nil {
		log.Println("walkthrough:", err)
	}
}

// Post is Write for a caller whose job is the comment.
func (s *Sticky) Post(banner, footer string) error {
	body := s.State.render(banner, s.Ask, s.Again, footer, s.Outline)
	if s.id != 0 && ticketBox.MatchString(body) { // a follow-up's box ticked while the review runs waits for its end: it stays ticked
		if now, err := LoadSticky(s.pr); err == nil {
			for _, n := range TicketTicked("", now.body) {
				body = strings.Replace(body, fmt.Sprintf("\n- [ ] **%d.**", n), fmt.Sprintf("\n- [x] **%d.**", n), 1)
			}
		}
	}
	id, err := s.pr.Note(s.id, body)
	if err != nil {
		return err
	}
	s.id = id
	return nil
}
