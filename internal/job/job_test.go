package job

import (
	"cmp"
	"context"
	"diffharbor/internal/checks"
	"diffharbor/internal/diff"
	"diffharbor/internal/forge"
	"diffharbor/internal/proc"
	"diffharbor/internal/report"
	"diffharbor/internal/review"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

type skipForge struct {
	forge.Forge
	pr *skipPR
}

func (skipForge) Bot() string                           { return "bot" }
func (f skipForge) Open(*forge.Event) (forge.PR, error) { return f.pr, nil }

// The PR methods the base-branch skip reaches; anything past it panics on the nil forge.PR.
type skipPR struct {
	forge.PR
	cfg     string // review.json; unset: base_branches release/*
	unread  error  // review.yaml's
	notes   []string
	replies []string
	status  string
	// Configure's: the profile the review got
	settings review.Settings
}

func (*skipPR) Refresh() error                  { return nil }
func (p *skipPR) Configure(cfg review.Settings) { p.settings = cfg }
func (p *skipPR) Reply(b string) error          { p.replies = append(p.replies, b); return nil }

func (p *skipPR) Read(_, name string) (string, error) {
	switch {
	case p.unread != nil && name == "review.yaml":
		return "", p.unread
	case name != "review.json":
		return "", fs.ErrNotExist
	}
	return cmp.Or(p.cfg, `{"base_branches":["release/*"]}`), nil
}

// Notes is the walkthrough as last written: its state carries over to the next review.
func (p *skipPR) Notes() ([]forge.Note, error) {
	if len(p.notes) == 0 {
		return nil, nil
	}
	return []forge.Note{{ID: 1, Body: p.notes[len(p.notes)-1], Ours: true}}, nil
}
func (p *skipPR) Status(_, state, desc string)          { p.status = state + " " + desc }
func (p *skipPR) Note(_ int64, b string) (int64, error) { p.notes = append(p.notes, b); return 1, nil }
func (*skipPR) CanWrite(login string) (bool, error)     { return login != "", nil }

// Settings that can't be read fail the review, whatever review.json beside them says: a route could go missing unseen.
// The status is red: nobody knows whether allow_failure is false.
func TestReviewUnreadSettings(t *testing.T) {
	unread := errors.New("GET /x: 502 Bad Gateway")
	for _, c := range []struct {
		name          string
		draft, manual bool
		asked         bool // on the draft, before
		status        string
	}{
		{name: "a push", status: "error Review failed: review.yaml couldn't be read"},
		{name: "a draft nobody asked about", draft: true},
		{name: "a draft asked about", draft: true, asked: true, status: "error Review failed: review.yaml couldn't be read"},
		{name: "a draft asked about now", draft: true, manual: true, status: "error Review failed: review.yaml couldn't be read"},
	} {
		pr := &skipPR{unread: unread}
		if c.asked {
			pr.cfg, pr.unread = `{"drafts":"opt_in"}`, nil
			e := &forge.Event{Action: "manual"}
			e.PullRequest.State, e.PullRequest.Draft, e.PullRequest.Head.SHA = "open", true, strings.Repeat("b", 40)
			_ = Review(t.Context(), skipForge{pr: pr}, e, "") // fails later on, the event has no repository id
			pr.unread = unread
		}
		e := &forge.Event{Action: "synchronize"}
		if c.manual {
			e.Action = "manual"
		}
		e.PullRequest.State, e.PullRequest.Draft, e.PullRequest.Head.SHA, e.PullRequest.Base.Ref = "open", c.draft, strings.Repeat("a", 40), "main"
		err := Review(t.Context(), skipForge{pr: pr}, e, "")
		if pr.status != c.status || review.Unread(err) != (c.status != "") {
			t.Errorf("%s: status %q, %v", c.name, pr.status, err)
		}
		if last := strings.Join(pr.notes, "\n"); c.status != "" && (!strings.Contains(last, "failed: review.yaml couldn't be read from the base branch. Push again") || strings.Contains(last, "502")) {
			t.Errorf("%s: %s", c.name, last)
		}
	}
}

// A PR into a branch neither the default nor in base_branches gets no review, but a green status.
func TestReviewSkipsBaseBranch(t *testing.T) {
	pr := &skipPR{}
	f := skipForge{pr: pr}
	e := &forge.Event{Action: "opened"}
	e.Repository.DefaultBranch = "main"
	e.PullRequest.State, e.PullRequest.Head.SHA, e.PullRequest.Base.Ref = "open", strings.Repeat("a", 40), "prod"
	if err := Review(t.Context(), f, e, ""); err != nil || pr.status != "success Skipped: base branch" || len(pr.notes) != 1 ||
		!strings.Contains(pr.notes[0], "Review skipped:** base branch `prod`") || strings.Contains(pr.notes[0], "Review again") {
		t.Fatalf("%v %q %q", err, pr.status, pr.notes) // the banner says how to ask: no box before a review
	}
}

// The walkthrough a bot that answers comments loads carries the box for another review; a CI job's has none.
func TestWalkthroughBox(t *testing.T) {
	s, err := walkthrough(skipForge{pr: &skipPR{}}, &skipPR{})
	if err != nil || s.Again != forge.AskAgain("bot") {
		t.Fatalf("%v %q", err, s.Again)
	}
	if s, err = walkthrough(ciForge{}, &skipPR{}); err != nil || s.Again != "" {
		t.Fatalf("CI: %v %q", err, s.Again)
	}
}

// ciForge is a CI job's forge: no bot, nobody answers a comment.
type ciForge struct{ skipForge }

func (ciForge) Bot() string { return "" }

// A CI job answers no comments: its walkthrough asks for a re-run of the job instead of `@bot review`, and has no box.
func TestReviewSkipCI(t *testing.T) {
	pr := &skipPR{}
	e := &forge.Event{Action: "opened"}
	e.Repository.DefaultBranch = "main"
	e.PullRequest.State, e.PullRequest.Head.SHA, e.PullRequest.Base.Ref = "open", strings.Repeat("a", 40), "prod"
	if err := Review(t.Context(), ciForge{skipForge{pr: pr}}, e, ""); err != nil || len(pr.notes) != 1 ||
		!strings.Contains(pr.notes[0], "For a review, re-run the DiffHarbor job.") || strings.Contains(pr.notes[0], "@bot") ||
		strings.Contains(pr.notes[0], "Review again") {
		t.Fatalf("%v %q", err, pr.notes)
	}
}

// authors: someone else's PR is skipped, green, unless asked for; a listed login, in any case, is reviewed.
func TestReviewSkipsAuthor(t *testing.T) {
	for _, c := range []struct {
		action, login string
		skip          bool
	}{{"opened", "someone", true}, {"manual", "someone", false}, {"opened", "marco", false}} {
		pr := &skipPR{cfg: `{"authors":["Marco"]}`}
		if err := reviewAs(t, pr, c.action, c.login); c.skip && (err != nil || pr.status != "success Skipped: author" ||
			!strings.Contains(pr.notes[0], "`someone` is not in `authors`")) || !c.skip && !passed(err) {
			t.Errorf("%+v: %v %q", c, err, pr.status)
		}
	}
}

// authors: [] lists nobody, unlike an unset list.
func TestReviewNoAuthors(t *testing.T) {
	pr := &skipPR{cfg: `{"authors":[]}`}
	if err := reviewAs(t, pr, "opened", "marco"); err != nil || pr.status != "success Skipped: author" {
		t.Errorf("%v %q", err, pr.status)
	}
	if err := reviewAs(t, &skipPR{cfg: `{}`}, "opened", "marco"); !passed(err) {
		t.Errorf("unset: %v", err)
	}
}

// REVIEW_AUTHORS holds on every repo, with or without review.json, and a repo's authors can't widen it.
func TestReviewSkipsServerAuthor(t *testing.T) {
	ReviewAuthors = []string{"marco"}
	t.Cleanup(func() { ReviewAuthors = nil })
	for _, c := range []struct{ cfg, login string }{{`{}`, "someone"}, {`{"authors":["marco","someone"]}`, "someone"}} {
		pr := &skipPR{cfg: c.cfg}
		if err := reviewAs(t, pr, "opened", c.login); err != nil || pr.status != "success Skipped: author" ||
			!strings.Contains(pr.notes[0], "not in the server's `REVIEW_AUTHORS`") {
			t.Errorf("%s: %v %q %q", c.cfg, err, pr.status, pr.notes)
		}
	}
	if err := reviewAs(t, &skipPR{cfg: `{}`}, "opened", "Marco"); !passed(err) {
		t.Errorf("listed: %v", err)
	}
}

// forgejo:marco lists Forgejo's marco, not a GitHub user of that name; a bare login counts on both.
func TestReviewAuthorsPerForge(t *testing.T) {
	t.Cleanup(func() { ReviewAuthors = nil })
	for _, c := range []struct {
		authors, on string
		reviews     bool
	}{
		{"forgejo:marco", "forgejo", true},
		{"Forgejo:Marco", "forgejo", true},
		{"forgejo:marco", "github", false},
		{"marco", "forgejo", true},
		{"marco", "github", true},
		{"github:marcomaiermm,forgejo:marco", "gitlab", false},
	} {
		var err error
		if ReviewAuthors, err = ParseAuthors(c.authors); err != nil {
			t.Fatal(err)
		}
		pr := &skipPR{cfg: `{}`}
		err = reviewOn(t, pr, c.on, "opened", "marco")
		if passed(err) != c.reviews || !c.reviews && (err != nil || pr.status != "success Skipped: author") {
			t.Errorf("%s on %s: %v %q", c.authors, c.on, err, pr.status)
		}
	}
	for _, v := range []string{" , ", "forgjeo:marco", "forgejo:", "marco,gitlab:"} {
		if _, err := ParseAuthors(v); err == nil {
			t.Errorf("%q: no error", v)
		}
	}
	// A bare login only while one forge takes PRs: on two it would let in a stranger of that name on the other.
	ReviewAuthors = []string{"github:marcomaiermm", "marco"}
	if CheckAuthors([]string{"github"}) != nil || CheckAuthors([]string{"forgejo", "github"}) == nil {
		t.Error("bare login with two forges")
	}
	if ReviewAuthors = ReviewAuthors[:1]; CheckAuthors([]string{"forgejo", "github"}) != nil {
		t.Error("forge:login with two forges")
	}
	// review.json's authors take no forge prefix: github:marco or :marco there lists nobody.
	ReviewAuthors = nil
	for _, a := range []string{"github:marco", ":marco"} {
		pr := &skipPR{cfg: `{"authors":["` + a + `"]}`}
		if err := reviewOn(t, pr, "github", "opened", "marco"); err != nil || pr.status != "success Skipped: author" {
			t.Errorf("authors %s: %v %q", a, err, pr.status)
		}
	}
}

// reviewAs reviews an open PR into main by login; past the gates it panics on panicForge.
func reviewAs(t *testing.T, pr *skipPR, action, login string) error {
	return reviewOn(t, pr, "", action, login)
}

// reviewOn is reviewAs on forge f, "" GitHub.
func reviewOn(t *testing.T, pr *skipPR, f, action, login string) error {
	e := &forge.Event{Action: action, Forge: f}
	e.Repository.ID, e.Repository.DefaultBranch = 1, "main"
	e.PullRequest.State, e.PullRequest.Head.SHA, e.PullRequest.Base.Ref = "open", strings.Repeat("a", 40), "main"
	e.PullRequest.User.Login = login
	return Review(t.Context(), panicForge{skipForge{pr: pr}}, e, "")
}

// passed reports whether a review got past its gates: to panicForge's panic.
func passed(err error) bool { return err != nil && strings.HasPrefix(err.Error(), "panic: boom") }

// A draft gets no review on open by default: no status, no comment, ready_for_review brings it.
func TestReviewSkipsDraft(t *testing.T) {
	pr := &skipPR{}
	e := &forge.Event{Action: "opened"}
	e.Repository.DefaultBranch = "main"
	e.PullRequest.State, e.PullRequest.Draft, e.PullRequest.Head.SHA, e.PullRequest.Base.Ref = "open", true, strings.Repeat("a", 40), "main"
	if err := Review(t.Context(), skipForge{pr: pr}, e, ""); err != nil || pr.status != "" || len(pr.notes) != 0 {
		t.Fatalf("%v %q %q", err, pr.status, pr.notes)
	}
}

// drafts off: asked anyway, the bot says why instead of reviewing.
func TestReviewDraftOff(t *testing.T) {
	pr := &skipPR{cfg: `{"drafts":"off"}`}
	e := &forge.Event{Action: "manual"}
	e.PullRequest.State, e.PullRequest.Draft, e.PullRequest.Head.SHA = "open", true, strings.Repeat("a", 40)
	if err := Review(t.Context(), skipForge{pr: pr}, e, ""); err != nil || pr.status != "" || len(pr.notes) != 0 ||
		len(pr.replies) != 1 || !strings.Contains(pr.replies[0], "Drafts get no review") {
		t.Fatalf("%v %q %q %q", err, pr.status, pr.notes, pr.replies)
	}
}

// drafts opt_in: a draft's pushes get no review until someone asks, then they do. Into prod, so a push that gets
// past the draft gate stops at the base-branch skip.
func TestReviewDraftOptIn(t *testing.T) {
	pr := &skipPR{cfg: `{"drafts":"opt_in"}`}
	f := skipForge{pr: pr}
	e := &forge.Event{Action: "synchronize"}
	e.Repository.DefaultBranch = "main"
	e.PullRequest.State, e.PullRequest.Draft, e.PullRequest.Head.SHA, e.PullRequest.Base.Ref = "open", true, strings.Repeat("a", 40), "prod"
	if err := Review(t.Context(), f, e, ""); err != nil || pr.status != "" {
		t.Fatalf("push before asking: %v %q", err, pr.status)
	}
	e.Action = "manual" // fails past the gate: the event has no repository id, green under allow_failure's default
	if err := Review(t.Context(), f, e, ""); err == nil || pr.status != "success Review failed" {
		t.Fatalf("asked: %v %q", err, pr.status)
	}
	e.Action, e.PullRequest.Head.SHA = "synchronize", strings.Repeat("b", 40)
	if err := Review(t.Context(), f, e, ""); err != nil || pr.status != "success Skipped: base branch" {
		t.Fatalf("push after asking: %v %q", err, pr.status)
	}
}

// Someone asks for a draft's review while the settings can't be read: once they can, pushes are reviewed under opt_in
// and only there. A push nobody asked for counts as no request.
func TestReviewDraftAskedUnread(t *testing.T) {
	for _, c := range []struct{ drafts, action, status string }{
		{"opt_in", "manual", "success Skipped: base branch"}, // past the draft gate, as in TestReviewDraftOptIn
		{"opt_in", "synchronize", ""},
		{"manual", "manual", ""},
		{"off", "manual", ""},
	} {
		pr := &skipPR{cfg: `{"drafts":"` + c.drafts + `"}`, unread: errors.New("GET /x: 502 Bad Gateway")}
		e := &forge.Event{Action: c.action}
		e.Repository.DefaultBranch = "main"
		e.PullRequest.State, e.PullRequest.Draft, e.PullRequest.Head.SHA, e.PullRequest.Base.Ref = "open", true, strings.Repeat("a", 40), "prod"
		if err := Review(t.Context(), skipForge{pr: pr}, e, ""); review.Unread(err) != (c.action == "manual") {
			t.Fatalf("%s, %s, unread: %v", c.drafts, c.action, err)
		}
		pr.unread, pr.status = nil, ""
		e.Action, e.PullRequest.Head.SHA = "synchronize", strings.Repeat("b", 40)
		if err := Review(t.Context(), skipForge{pr: pr}, e, ""); err != nil || pr.status != c.status {
			t.Errorf("%s, %s, then a push: %v %q", c.drafts, c.action, err, pr.status)
		}
	}
}

// panicForge's bug is past the review's gates: RepoID asks for its Instance.
type panicForge struct{ skipForge }

func (panicForge) Instance() string { panic("boom") }

// A bug in a review fails it, a red status rather than a green one unless allow_failure (the default), and the
// server's other jobs run on.
func TestReviewPanicFails(t *testing.T) {
	for cfg, want := range map[string]string{`{"allow_failure":false}`: "error Review failed", `{}`: "success Review failed"} {
		pr := &skipPR{cfg: cfg}
		e := &forge.Event{Action: "opened"}
		e.Repository.ID, e.Repository.DefaultBranch = 1, "main"
		e.PullRequest.State, e.PullRequest.Head.SHA, e.PullRequest.Base.Ref = "open", strings.Repeat("a", 40), "main"
		err := Review(t.Context(), panicForge{skipForge{pr: pr}}, e, "")
		if err == nil || !strings.HasPrefix(err.Error(), "panic: boom") || pr.status != want {
			t.Fatalf("%s: %v %q", cfg, err, pr.status)
		}
	}
}

// stopPR's forge call ends the job's ctx with cause, as a server shutdown or a push does mid-review.
type stopPR struct {
	*skipPR
	stop func()
}

func (p stopPR) ReadToken() (string, error) { p.stop(); return "", errors.New("killed") }

type stopForge struct {
	skipForge
	pr stopPR
}

func (f stopForge) Open(*forge.Event) (forge.PR, error) { return f.pr, nil }
func (stopForge) Instance() string                      { return "test" }

// A shutdown mid-review pauses it: the walkthrough says so, the status stays pending and the server gets ErrShutdown
// to keep the job. A push or a close stops it as before.
func TestReviewPausedOnShutdown(t *testing.T) {
	proc.CacheDir = t.TempDir()
	for _, c := range []struct {
		cause      error
		note, want string
		err        error
	}{
		{ErrShutdown, "⏸️ Review of `aaaaaaa` paused: the server is restarting, it resumes on its own.", "pending Review paused: server restarting", ErrShutdown},
		{nil, "⏹️ Review of `aaaaaaa` stopped.", "error Review stopped", nil},
	} {
		ctx, cancel := context.WithCancelCause(t.Context())
		pr := &skipPR{cfg: `{"allow_failure":false}`}
		e := &forge.Event{Action: "opened"}
		e.Repository.ID, e.Repository.DefaultBranch = 1, "main"
		e.PullRequest.State, e.PullRequest.Head.SHA, e.PullRequest.Base.Ref = "open", strings.Repeat("a", 40), "main"
		err := Review(ctx, stopForge{pr: stopPR{pr, func() { cancel(c.cause) }}}, e, "")
		if !errors.Is(err, c.err) || err != nil && c.err == nil || pr.status != c.want || !strings.Contains(pr.notes[len(pr.notes)-1], c.note) {
			t.Fatalf("cause %v: %v %q %q", c.cause, err, pr.status, pr.notes[len(pr.notes)-1])
		}
	}
}

// allow_failure: a blocked PR and a failed review post success with their description; pending and success stay.
func TestAllowFailure(t *testing.T) {
	for _, c := range []struct{ cfg, state, desc, want string }{
		{`{"allow_failure":true}`, "failure", "Blocked · conflict with main", "success Blocked · conflict with main"},
		{`{"allow_failure":true}`, "failure", "Blocked · 2 tests failed", "success Blocked · 2 tests failed"},
		{`{}`, "error", "Review failed", "success Review failed"},
		{`{}`, "pending", "Review in progress", "pending Review in progress"},
		{`{"allow_failure":false}`, "failure", "Blocked · conflict with main", "failure Blocked · conflict with main"},
		{`{"allow_failure":false}`, "error", "Review failed", "error Review failed"},
	} {
		cfg, err := review.LoadSettings(c.cfg)
		if err != nil {
			t.Fatal(err)
		}
		pr := &skipPR{}
		allowFailure(pr, cfg).Status("sha", c.state, c.desc)
		if pr.status != c.want {
			t.Errorf("%s %s: %q, want %q", c.cfg, c.state, pr.status, c.want)
		}
	}
}

// A self-hosted Renovate or Releasaurus on a user token is no Bot type, its branch or description skips the review.
func TestReviewSkipsBotBranch(t *testing.T) {
	e := &forge.Event{Action: "opened"}
	e.Repository.DefaultBranch = "main"
	e.PullRequest.State, e.PullRequest.Head.SHA, e.PullRequest.Base.Ref = "open", strings.Repeat("a", 40), "main"
	for _, c := range []struct{ ref, body string }{
		{"renovate/vite-7.x", ""},
		{"releasaurus-release-main", ""},
		{"deps/vite-7.x", "Update vite\n\n<!--renovate-debug:eyJjcmVhdGVk-->"},
	} {
		pr := &skipPR{}
		e.PullRequest.Head.Ref, e.PullRequest.Body = c.ref, c.body
		if err := Review(t.Context(), skipForge{pr: pr}, e, ""); err != nil || pr.status != "success Skipped: bot author" {
			t.Fatalf("%s: %v %q %q", c.ref, err, pr.status, pr.notes)
		}
	}
}

func TestLearnings(t *testing.T) {
	proc.DataDir = t.TempDir()
	now := time.Now()
	for i := range review.MaxLearnings + 2 {
		addLearning("o/r", fmt.Sprintf("- r%d (@u)", i), now)
	}
	addLearning("o", "- shared (@u)", now)
	addLearning("x/y", "- other (@u)", now)
	got := readLearnings("o", "o/r", review.Learnings{})
	if !strings.HasPrefix(got, "- shared (@u, "+now.Format(time.DateOnly)+")\n- r72 ") || strings.Count(got, "\n") != 31 || strings.Contains(got, "other") {
		t.Fatalf("%q", got)
	}
	if got := learningsOf("o/r"); len(got) != review.MaxLearnings || !strings.HasPrefix(got[0], "- r2 ") {
		t.Fatalf("kept %d, first %q", len(got), got[0])
	}
	none, ten := 0, 10
	if got := readLearnings("o", "o/r", review.Learnings{Max: &none}); got != "" {
		t.Fatalf("max 0: %q", got)
	}
	if got := readLearnings("o", "o/r", review.Learnings{Max: &ten}); strings.Count(got, "\n") != 11 {
		t.Fatalf("max 10: %q", got)
	}
	addLearning("a", "- old (@u)", now.AddDate(0, 0, -40))
	addLearning("a", "- new (@u)", now.AddDate(0, 0, -10))
	writeLearnings("a", append(learningsOf("a"), "- undated (@u)"))
	if got := readLearnings("a", "a/b", review.Learnings{MaxAgeDays: 30}); strings.Contains(got, "old") || !strings.Contains(got, "new") || !strings.Contains(got, "undated") {
		t.Fatalf("max_age_days 30: %q", got)
	}
	if gone, err := forgetLearnings("o/r", "R1"); err != nil || len(gone) != 12 || strings.Contains(strings.Join(learningsOf("o/r"), ""), "r1") {
		t.Fatalf("forget: %v %q", err, gone)
	}
}

// An owner's file is shared by its repos' jobs, which run at once: no append is lost.
func TestLearningsConcurrent(t *testing.T) {
	proc.DataDir = t.TempDir()
	var wg sync.WaitGroup
	for i := range 50 {
		wg.Go(func() {
			if err := addLearning("o", fmt.Sprintf("- r%d (@u)", i), time.Now()); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	if got := learningsOf("o"); len(got) != 50 {
		t.Fatalf("kept %d of 50", len(got))
	}
}

// `learnings` lists the repo's and the owner's; `forget` drops the owner's only for an owner or member.
func TestLearningsCommand(t *testing.T) {
	proc.DataDir = t.TempDir()
	e := &forge.Event{}
	e.Repository.FullName = "o/r"
	if got := learningsCommand("learnings", "bot", e); got != "No learnings yet." {
		t.Fatalf("empty: %q", got)
	}
	now := time.Now()
	addLearning("o/r", "- repo rule (@u)", now)
	addLearning("o", "- shared rule (@u)", now)
	if got := learningsCommand("learnings", "bot", e); !strings.Contains(got, "**This repo**\n\n- repo rule") || !strings.Contains(got, "**All `o` repos**\n\n- shared rule") {
		t.Fatalf("list: %q", got)
	}
	if got := learningsCommand("forget  ru ", "bot", e); !strings.HasPrefix(got, "Forget what?") {
		t.Fatalf("short: %q", got)
	}
	e.Comment.AuthorAssociation = "COLLABORATOR"
	if got := learningsCommand("forget SHARED", "bot", e); !strings.HasPrefix(got, "No learning contains") || len(learningsOf("o")) != 1 {
		t.Fatalf("collaborator forgot the owner's: %q", got)
	}
	e.Comment.AuthorAssociation = "MEMBER"
	if got := learningsCommand("forget rule", "bot", e); !strings.Contains(got, "- repo rule") || !strings.Contains(got, "- shared rule") ||
		len(learningsOf("o/r"))+len(learningsOf("o")) != 0 {
		t.Fatalf("member: %q", got)
	}
}

// A PR keeps its newest reports, one per head, newest first.
func TestReportVersions(t *testing.T) {
	proc.DataDir = t.TempDir()
	e := &forge.Event{}
	e.Repository.ID, e.Repository.FullName, e.PullRequest.Number, e.PullRequest.HTMLURL = 5, "o/r", 7, "https://github.com/o/r/pull/7"
	sha := func(i int) string { return fmt.Sprintf("%040x", i) }
	key := reportSecret("")
	dir := reportPath(e) + "/" + key
	for i := range maxVersions + 2 {
		if u, _ := writeReport(e, key, "", report.Data{Repo: "o/r", Number: 7, SHA: sha(i)}); u != ReportURL+"/r/github.com/id:5/7/"+key {
			t.Fatal(u)
		}
	}
	// reviewed again: the newest; its merge status sets the commit status, failure only when blocked
	if _, now := writeReport(e, key, "", report.Data{Repo: "o/r", Number: 7, SHA: sha(5), Conflicts: true}); now.Short != "Blocked · conflict with the base branch" || !now.Blocked {
		t.Errorf("%+v", now)
	}
	// a failed CI check blocks the page, not the commit status: GitHub shows the check, and a rerun would leave it stale
	failedCI := &report.CI{Checks: []report.Check{{Name: "test", Status: "completed", Conclusion: "failure"}}}
	if _, now := writeReport(e, key, "", report.Data{Repo: "o/r", Number: 7, SHA: sha(5), CI: failedCI}); now.Blocked || strings.Contains(now.Short, "failed") {
		t.Errorf("CI in the commit status: %+v", now)
	}
	vs, err := Versions(dir)
	if err != nil || len(vs) != maxVersions || vs[0].SHA != sha(5) || vs[1].SHA != sha(maxVersions+1) || vs[0].At.IsZero() {
		t.Fatalf("%+v", vs)
	}
	if _, err := Reports().Get(dir + "/" + sha(0) + ".html.gz"); !errors.Is(err, fs.ErrNotExist) {
		t.Fatal("kept a version past maxVersions:", err)
	}
	if _, err := Reports().Get(dir + "/" + sha(5) + ".html.gz"); err != nil {
		t.Fatal("the newest page:", err)
	}
	Reports().Put(namePath(e)+"/"+key+"/versions.json", []byte("[]")) // from before the id
	Reports().Put(namePath(e)+"/versions.json", []byte("[]"))         // from before the secret
	if err := DeleteReports(e); err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{dir + "/versions.json", namePath(e) + "/" + key + "/versions.json", namePath(e) + "/versions.json"} {
		if _, err := Reports().Get(k); !errors.Is(err, fs.ErrNotExist) {
			t.Fatal("closed PR kept its reports:", k, err)
		}
	}
	Reports().Put(dir+"/versions.json", []byte("{")) // unreadable: a report would drop the list
	if u, _ := writeReport(e, key, "", report.Data{Repo: "o/r", Number: 7, SHA: sha(1)}); u != "" {
		t.Fatal("wrote over an unreadable list:", u)
	}
	gl := &forge.Event{Forge: "gitlab"} // a project in a subgroup
	gl.Repository.FullName, gl.PullRequest.Number, gl.PullRequest.HTMLURL = "g/s/p", 3, "https://gitlab.example.com/g/s/p/-/merge_requests/3"
	if u, _ := writeReport(gl, key, "", report.Data{Repo: "g/s/p", Number: 3, SHA: sha(1)}); u != ReportURL+"/r/gitlab.example.com/g/s/p/3/"+key {
		t.Fatal("without the repo's id, by its name:", u)
	}
	gl.Repository.ID = 9
	if u, _ := writeReport(gl, key, "", report.Data{Repo: "g/s/p", Number: 3, SHA: sha(1)}); u != ReportURL+"/r/gitlab.example.com/id:9/3/"+key {
		t.Fatal(u)
	}
}

// The next report asks only for the hunks whose lines changed, takes the others' sentences from the last one and drops
// what this head no longer has; a closed PR leaves none.
func TestCardTextsKept(t *testing.T) {
	proc.DataDir = t.TempDir()
	e := &forge.Event{}
	e.Repository.ID, e.Repository.FullName, e.PullRequest.Number, e.PullRequest.HTMLURL = 5, "o/r", 7, "https://github.com/o/r/pull/7"
	key := reportSecret("")
	var asked []string
	run := func(reply map[string]string, hs ...review.Hunk) map[string]string {
		asked = nil
		return cardTexts(e, key, hs, func(hs []review.Hunk) map[string]string {
			out := map[string]string{}
			for _, h := range hs {
				asked = append(asked, h.At)
				if t := reply[h.At]; t != "" {
					out[h.At] = t
				}
			}
			return out
		})
	}
	a, b := review.Hunk{At: "a.go:1", Diff: "@@ -1 +1 @@\n+a"}, review.Hunk{At: "a.go:9", Diff: "@@ -9 +9 @@\n+b"}
	if got := run(map[string]string{"a.go:1": "A."}, a, b); len(asked) != 2 || !maps.Equal(got, map[string]string{"a.go:1": "A."}) {
		t.Fatal(asked, got)
	}
	a.At, a.Diff = "a.go:4", "@@ -1 +4 @@\n+a" // moved, and b still has none
	if got := run(map[string]string{"a.go:9": "B."}, a, b); !slices.Equal(asked, []string{"a.go:9"}) || !maps.Equal(got, map[string]string{"a.go:4": "A.", "a.go:9": "B."}) {
		t.Fatal(asked, got)
	}
	c := review.Hunk{At: "a.go:20", Diff: "@@ -20 +20 @@ func C() {\n+b"} // b's lines in another function
	if run(nil, a, b, c); !slices.Equal(asked, []string{"a.go:20"}) {
		t.Error("two functions shared a sentence:", asked)
	}
	run(nil, b)
	if run(nil, a, b); !slices.Equal(asked, []string{"a.go:4"}) {
		t.Error("kept a hunk the last head did not have:", asked)
	}
	if err := DeleteReports(e); err != nil {
		t.Fatal(err)
	}
	if run(nil, b); len(asked) != 1 {
		t.Error("a closed PR kept its sentences")
	}
}

// A PR's reports from before the repo's ID move to its ID's folder on its next report, history and all, from the folder
// its walkthrough links under a name the repo had then; the old link redirects. A link edited to another PR moves none.
func TestAdoptNamedReports(t *testing.T) {
	proc.DataDir = t.TempDir()
	e := &forge.Event{}
	e.Repository.ID, e.Repository.FullName, e.PullRequest.Number, e.PullRequest.HTMLURL = 5, "o/new", 7, "https://github.com/o/new/pull/7"
	sha := func(i int) string { return fmt.Sprintf("%040x", i) }
	key := reportSecret("")
	old, other := "github.com/o/old/7/"+key, "github.com/o/old/8/"+key // renamed since; another PR's number
	for _, dir := range []string{old, other} {
		Reports().Put(dir+"/"+sha(1)+".html.gz", []byte("one"))
		Reports().Put(dir+"/"+sha(2)+".html", []byte("two")) // from before .html.gz
		Reports().Put(dir+"/versions.json", fmt.Appendf(nil, `[{"sha":"%s","at":"2026-01-02T00:00:00Z"},{"sha":"%s","at":"2026-01-01T00:00:00Z"}]`, sha(2), sha(1)))
	}
	dir := reportPath(e) + "/" + key
	if u, _ := writeReport(e, key, ReportURL+"/r/"+old, report.Data{SHA: sha(3)}); u != ReportURL+"/r/"+dir {
		t.Fatal(u)
	}
	vs, err := Versions(dir)
	if err != nil || len(vs) != 3 || vs[0].SHA != sha(3) || vs[1].SHA != sha(2) || vs[2].SHA != sha(1) {
		t.Fatalf("%+v %v", vs, err)
	}
	if b, err := Reports().Get(dir + "/" + sha(2) + ".html"); string(b) != "two" {
		t.Fatal("page not moved:", err)
	}
	if vs, _ := Versions(old); len(vs) != 0 || Moved(old) != dir {
		t.Fatal("old folder:", vs, Moved(old))
	}
	if _, err := Reports().Get(old + "/" + sha(1) + ".html.gz"); !errors.Is(err, fs.ErrNotExist) {
		t.Fatal("old page stays:", err)
	}
	writeReport(e, key, ReportURL+"/r/"+other, report.Data{SHA: sha(4)})
	if vs, _ := Versions(other); len(vs) != 2 || Moved(other) != "" {
		t.Fatal("moved another PR's reports")
	}
	if err := DeleteReports(e); err != nil {
		t.Fatal(err)
	}
	if vs, _ := Versions(dir); len(vs) != 0 {
		t.Fatal("the close kept the moved reports")
	}
}

// A move cut short, old's list still there, finishes on the next report without listing a version twice or one without
// its page; a walkthrough link from another REPORT_URL still finds old; an .html page from before goes past maxVersions.
func TestAdoptRetries(t *testing.T) {
	proc.DataDir = t.TempDir()
	e := &forge.Event{}
	e.Repository.ID, e.Repository.FullName, e.PullRequest.Number, e.PullRequest.HTMLURL = 5, "o/new", 7, "https://github.com/o/new/pull/7"
	sha := func(i int) string { return fmt.Sprintf("%040x", i) }
	key := reportSecret("")
	old, dir := "github.com/o/old/7/"+key, reportPath(e)+"/"+key
	list := fmt.Appendf(nil, `[{"sha":"%s","at":"2026-01-02T00:00:00Z"},{"sha":"%s","at":"2026-01-01T00:00:00Z"},`+
		`{"sha":"%s","at":"2025-12-01T00:00:00Z"}]`, sha(2), sha(1), sha(0)) // sha(0): its page gone
	Reports().Put(old+"/"+sha(1)+".html.gz", []byte("one"))
	Reports().Put(old+"/"+sha(2)+".html", []byte("two"))
	Reports().Put(old+"/versions.json", list)
	link := "https://before.example/r/" + old
	writeReport(e, key, link, report.Data{SHA: sha(3)})
	Reports().Put(old+"/versions.json", list) // cut short: one page and the list left
	Reports().Put(old+"/"+sha(1)+".html.gz", []byte("one"))
	writeReport(e, key, link, report.Data{SHA: sha(4)})
	vs, err := Versions(dir)
	if err != nil || len(vs) != 4 || vs[2].SHA != sha(2) || vs[3].SHA != sha(1) {
		t.Fatalf("%+v %v", vs, err)
	}
	if v, _ := Versions(old); len(v) != 0 || Moved(old) != dir {
		t.Fatal("not finished:", v)
	}
	for i := range maxVersions {
		writeReport(e, key, "", report.Data{SHA: sha(10 + i)})
	}
	if _, err := Reports().Get(dir + "/" + sha(2) + ".html"); !errors.Is(err, fs.ErrNotExist) {
		t.Fatal("kept an .html page past maxVersions:", err)
	}
}

// A move whose list or moved file can't be written deletes none of old's pages: its links still serve, the walkthrough
// keeps its link, and the next report moves them all.
func TestAdoptPublishFails(t *testing.T) {
	proc.DataDir = t.TempDir()
	e := &forge.Event{}
	e.Repository.ID, e.Repository.FullName, e.PullRequest.Number, e.PullRequest.HTMLURL = 5, "o/r", 7, "https://github.com/o/r/pull/7"
	sha := func(i int) string { return fmt.Sprintf("%040x", i) }
	key := reportSecret("")
	old, dir := "github.com/o/r/7/"+key, reportPath(e)+"/"+key
	Reports().Put(old+"/"+sha(1)+".html.gz", []byte("one"))
	Reports().Put(old+"/versions.json", fmt.Appendf(nil, `[{"sha":"%s","at":"2026-01-01T00:00:00Z"}]`, sha(1)))
	link := ReportURL + "/r/" + old
	for _, block := range []string{dir + "/versions.json", old + "/moved"} { // a folder in the way
		Reports().Put(block+"/x", nil)
		if u, _ := writeReport(e, key, link, report.Data{SHA: sha(2)}); u != link {
			t.Fatal(block, u)
		}
		if b, err := Reports().Get(old + "/" + sha(1) + ".html.gz"); string(b) != "one" {
			t.Fatal(block, "deleted old's page:", err)
		}
		Reports().DeleteAll(block)
	}
	writeReport(e, key, link, report.Data{SHA: sha(2)})
	if vs, err := Versions(dir); err != nil || len(vs) != 2 || vs[1].SHA != sha(1) || Moved(old) != dir {
		t.Fatalf("%+v %v", vs, err)
	}
}

// A PR keeps the secret its walkthrough holds; a new one is random, and one edited out of shape is replaced.
func TestReportSecret(t *testing.T) {
	a, b := reportSecret(""), reportSecret("")
	if !Secret.MatchString(a) || a == b || reportSecret(a) != a {
		t.Fatal(a, b)
	}
	for _, s := range []string{"../../x/y", "7", strings.ToLower(a), a + "A"} {
		if got := reportSecret(s); got == s || !Secret.MatchString(got) {
			t.Fatal(s, got)
		}
	}
}

// A reply in our thread without @bot gets 👀 from Chat, off the worker: a slow forge doesn't hold up the queue.
type reactPR struct {
	skipPR
	reacted, release chan struct{}
}

func (*reactPR) Discussion() (forge.Discussion, error) { return forge.Discussion{Ours: true}, nil }
func (p *reactPR) React()                              { close(p.reacted); <-p.release }
func (*reactPR) CanWrite(string) (bool, error)         { return false, nil }

type reactForge struct {
	skipForge
	pr *reactPR
}

func (f reactForge) Open(*forge.Event) (forge.PR, error) { return f.pr, nil }

func TestChatReactsOffTheWorker(t *testing.T) {
	pr := &reactPR{reacted: make(chan struct{}), release: make(chan struct{})}
	defer close(pr.release)
	e := &forge.Event{Kind: "pull_request_review_comment"} // no repository id: Chat stops right after the thread check
	e.Comment.Body = "why?"
	done := make(chan error, 1)
	go func() { done <- Chat(t.Context(), reactForge{pr: pr}, regexp.MustCompile(`@bot`), e) }()
	select {
	case err := <-done:
		if err == nil || !strings.Contains(err.Error(), "no repository id") {
			t.Fatal("Chat stopped elsewhere:", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Chat waited on the reaction")
	}
	select {
	case <-pr.reacted:
	case <-time.After(5 * time.Second):
		t.Fatal("Chat did not react")
	}
}

func TestOtherMention(t *testing.T) {
	for body, want := range map[string]bool{
		"That is true. @BrudyR, what do you think?": true,
		"@john.doe-2 ok?":                     true,
		"What do you think (@alice)?":         true,
		"Fixed in abc123.":                    false,
		"mail me at a@b.com":                  false,
		"use `@Override` here":                false,
		"Why does `@Override` fail here?":     false,
		"```java\n@Override\nvoid run()\n```": false,
	} {
		if got := mentionsOther(body); got != want {
			t.Errorf("%q: got %v, want %v", body, got, want)
		}
	}
}

func TestNewer(t *testing.T) {
	bot := regexp.MustCompile(`@bot\b`)
	ours := []forge.Note{
		{ID: 1, Login: "bot", Ours: true},
		{ID: 2, Login: "ann", Body: "why?"},
		{ID: 3, Login: "bob", Body: "hm"},
		{ID: 4, Login: "ann", Body: "and line 9?"},
		{ID: 5, Login: "ann", Body: "@bob what do you think?"},
		{ID: 6, Login: "ann", Body: "thanks"},
	}
	humans := []forge.Note{{ID: 1, Login: "bob"}, {ID: 2, Login: "ann", Body: "@bot why?"}, {ID: 3, Login: "ann", Body: "also line 9?"}}
	capped := []forge.Note{
		{ID: 1, Login: "bot", Ours: true},
		{ID: 2, Login: "ann", Body: "why?"},
		{ID: 3, Ours: true},
		{ID: 4, Ours: true},
		{ID: 5, Ours: true},
		{ID: 6, Login: "ann", Body: "and now?"},
	}
	edited := []forge.Note{{ID: 1, Login: "bot", Ours: true}, {ID: 2, Login: "ann", Body: "why?"}, {ID: 3, Login: "ann", Body: "also why?", Edited: true}}
	for _, c := range []struct {
		d     forge.Discussion
		id    int64
		login string
		maint bool
		want  bool
	}{
		{forge.Discussion{Ours: true, Notes: ours}, 2, "ann", false, true},  // asked again past bob's comment: that one answers both
		{forge.Discussion{Ours: true, Notes: ours}, 4, "ann", false, false}, // later only a question for bob and thanks: chat answers neither, so this one
		{forge.Discussion{Ours: true, Notes: ours}, 3, "bob", false, false},
		{forge.Discussion{Ours: true, Notes: ours}, 9, "ann", false, false},
		{forge.Discussion{Notes: humans}, 2, "ann", false, false},             // no @bot after: a human thread goes on between humans
		{forge.Discussion{Ours: true, Notes: capped}, 2, "ann", false, false}, // we said our piece: "and now?" goes unanswered
		{forge.Discussion{Ours: true, Notes: capped}, 2, "ann", true, true},   // unless a maintainer asks: the decision is theirs
		{forge.Discussion{Ours: true, Notes: edited}, 2, "ann", false, false}, // "thanks" edited into a question: its edit was never queued
	} {
		if got := newer(bot, c.d, c.id, c.login, c.maint); got != c.want {
			t.Errorf("%d %s: got %v", c.id, c.login, got)
		}
	}
}

func TestCommand(t *testing.T) {
	bot := regexp.MustCompile(`(?i)(^|[^\w.+-])@(bot)\.*([^\w.-]|$)`)
	for body, want := range map[string]string{
		"@bot review": "review", "(@bot) review": "review", "(@bot review)": "review)",
		"@bot, Review all!": "review all!", "@bot thanks": "thanks", "@bot forget foo.": "forget foo.", "@bot agreed?": "agreed?",
	} {
		if got := command(bot, body); got != want {
			t.Errorf("%q: got %q, want %q", body, got, want)
		}
	}
}

func TestParseAnswer(t *testing.T) {
	if _, ok := parseAnswer(`{"reply":"old","resolved":"invalid"}`); ok {
		t.Fatal("a type error accepted")
	}
	if a, ok := parseAnswer(`{}`); ok || a.Reply != nil {
		t.Fatalf("no reply accepted: %+v", a)
	}
	if a, ok := parseAnswer(`{"reply":""}`); !ok || *a.Reply != "" {
		t.Fatal("an empty reply is an answer")
	}
}

func TestChatLeavesQuestionsForOthers(t *testing.T) {
	pr := &reactPR{reacted: make(chan struct{}), release: make(chan struct{})}
	defer close(pr.release)
	e := &forge.Event{Kind: "pull_request_review_comment"}
	e.Comment.Body = "What do you think (@alice)?"
	if err := Chat(t.Context(), reactForge{pr: pr}, regexp.MustCompile(`@bot`), e); err != nil {
		t.Fatal(err)
	}
	select {
	case <-pr.reacted:
		t.Fatal("Chat reacted to a question for @alice")
	case <-time.After(100 * time.Millisecond):
	}
}

func TestAck(t *testing.T) {
	for body, want := range map[string]bool{
		"thanks!": true, "agreed!": true, "Danke schön": true, "LGTM": true, "👍": true, "ok.": true,
		"ok, but why line 3?": false, "agreed?": false, "done": false, "fixed in abc123": false, "thanks, but this is wrong": false,
	} {
		if got := ack.MatchString(body); got != want {
			t.Errorf("%q: got %v, want %v", body, got, want)
		}
	}
}

func TestThanks(t *testing.T) {
	bot := regexp.MustCompile(`(?i)(^|[^\w.+-])@(bot)\.*([^\w.-]|$)`)
	for body, want := range map[string]bool{"@bot thanks!": true, "agreed @bot": true, "@bot agreed?": false, "agreed @bot?": false} {
		if got := thanks(bot, body); got != want {
			t.Errorf("%q: got %v, want %v", body, got, want)
		}
	}
}

func TestReviewCommand(t *testing.T) {
	type got struct {
		large   bool
		profile string
		ok      bool
	}
	for cmd, want := range map[string]got{
		"review": {ok: true}, "full review": {ok: true}, "review all": {true, "", true},
		"review quiet": {false, "quiet", true}, "review all assertive": {true, "assertive", true}, "review chill all": {true, "chill", true},
		"review loud": {ok: true}, "review again and check x": {ok: true}, "review all and x": {ok: true}, "review\u00a0quiet": {false, "quiet", true}, "reviewer?": {}, "what is a review": {}, "reviews": {},
		"review: quiet": {false, "quiet", true}, "review, all, chill": {true, "chill", true}, "review\tquiet": {false, "quiet", true},
		"review quiet chill": {}, "review quiet quiet": {}, "review again, quiet": {}, // a second profile, or one in prose: a question
	} {
		large, profile, ok := reviewCommand(cmd)
		if g := (got{large, profile, ok}); g != want {
			t.Errorf("%q: %+v, want %+v", cmd, g, want)
		}
	}
}

// Only folded findings: an incremental review posts nothing, they'd come back on every push. A full one always posts.
// A finding on a thread's line counts as none, an inline one within 5 lines of it too: Split drops them.
func TestPosts(t *testing.T) {
	nits := []review.Comment{{Path: "a.go", Line: 1, Severity: "nit", Fold: true}}
	minor := review.Comment{Path: "a.go", Line: 2, Severity: "minor"}
	on := []forge.Thread{{Path: "a.go", Line: 2}}
	r := func(cs ...review.Comment) review.Result { return review.Result{Comments: cs} }
	near := review.Comment{Path: "a.go", Line: 5, Severity: "minor"}
	lines := map[string]string{"a.go:5": "x"}
	if posts(false, r(nits...), nil, nil) || posts(false, r(), nil, nil) || !posts(true, r(), nil, nil) || !posts(false, r(nits[0], minor), nil, nil) ||
		posts(false, r(nits[0], minor), on, nil) || posts(false, r(near), on, lines) || !posts(false, r(near), on, nil) {
		t.Fatal("posts")
	}
}

// The profile a review gets: the comment's over the description's over review.json's. A draft with drafts off
// stops the review right after, before any checkout.
func TestReviewProfile(t *testing.T) {
	inline := func(cfg review.Settings) string { // what the profile puts inline
		switch {
		case !cfg.Fold(review.Comment{Severity: "nit"}):
			return "assertive"
		case cfg.Fold(review.Comment{Severity: "minor"}):
			return "quiet"
		}
		return "chill"
	}
	for _, c := range []struct{ cfg, cmd, body, want string }{
		{`{"drafts":"off"}`, "", "", "chill"},
		{`{"drafts":"off","profile":"quiet"}`, "", "", "quiet"},
		{`{"drafts":"off","profile":"quiet"}`, "", "- [x] review: assertive", "assertive"},
		{`{"drafts":"off","profile":"quiet"}`, "chill", "review: assertive", "chill"},
	} {
		pr := &skipPR{cfg: c.cfg}
		e := &forge.Event{Action: "manual"}
		e.PullRequest.State, e.PullRequest.Draft, e.PullRequest.Body, e.PullRequest.Head.SHA = "open", true, c.body, strings.Repeat("a", 40)
		if err := Review(t.Context(), skipForge{pr: pr}, e, c.cmd); err != nil || inline(pr.settings) != c.want {
			t.Errorf("%+v: %v %s", c, err, inline(pr.settings))
		}
	}
}

// A ticked box of the walkthrough asks for a review: AskAgain's a full one, AskLarge's one in parts. GitLab's edit has
// no from and names nobody; on any other forge an edit by nobody asks for nothing.
func TestChatTickedBox(t *testing.T) {
	again, large := forge.AskAgain("bot"), forge.AskLarge(9, 9, 2, true, "bot")
	tick := func(s string) string { return strings.Replace(s, "- [ ]", "- [x]", 1) }
	for _, c := range []struct{ forge, from, to, sender, want string }{
		{"gitlab", "", tick(again), "", "manual"},
		{"github", again, tick(again), "", "edited"},
		{"github", again + "\n" + large, tick(again) + "\n" + large, "ann", "manual"},
		{"github", again + "\n" + large, again + "\n" + tick(large), "ann", "large"},
	} {
		pr := &skipPR{cfg: `{"drafts":"off"}`}
		e := &forge.Event{Forge: c.forge, Kind: "issue_comment", Action: "edited"}
		e.Comment.Body, e.Changes.Body.From, e.Sender.Login = c.to, c.from, c.sender
		e.PullRequest.State, e.PullRequest.Draft, e.PullRequest.Head.SHA = "open", true, strings.Repeat("a", 40)
		if err := Chat(t.Context(), skipForge{pr: pr}, regexp.MustCompile(`@bot`), e); err != nil || e.Action != c.want {
			t.Errorf("%q → %q: %v %q", c.from, c.to, err, e.Action)
		}
	}
}

// `@bot review all quiet` reviews in parts with that profile.
func TestChatReviewProfile(t *testing.T) {
	pr := &skipPR{cfg: `{"drafts":"off"}`}
	e := &forge.Event{Kind: "issue_comment", Action: "created"}
	e.Comment.Body = "@bot review all quiet"
	e.PullRequest.State, e.PullRequest.Draft, e.PullRequest.Head.SHA = "open", true, strings.Repeat("a", 40)
	mention := regexp.MustCompile(`(?i)(^|[^\w.+-])@(bot)\.*([^\w.-]|$)`)
	if err := Chat(t.Context(), skipForge{pr: pr}, mention, e); err != nil || e.Action != "large" || pr.settings.Override != "quiet" ||
		!pr.settings.Fold(review.Comment{Severity: "minor"}) {
		t.Fatalf("%v %q %q", err, e.Action, pr.settings.Override)
	}
}

func TestBodyProfile(t *testing.T) {
	for body, want := range map[string]string{
		"Fixes x.\n\nreview: quiet":                    "quiet",
		"Review: Assertive\n":                          "assertive",
		"- [ ] review: quiet\n- [x] review: chill\n":   "chill",
		"* [X] review: assertive":                      "assertive",
		"- review: quiet":                              "quiet",
		"- [ ] review: quiet\n- [ ] review: chill":     "",
		"<!-- review: quiet | chill | assertive -->\n": "",
		"code review: quiet please":                    "", // not a line of its own
		"review: loud":                                 "",
		"review: quiet-ish":                            "",
		"1. [x] review: quiet\r\n2. [ ] review: chill": "quiet", // GitLab's numbered task list, CRLF
		"review: **assertive**":                        "assertive",
		"review: `quiet`.":                             "quiet",
		"```markdown\n- [x] review: chill\n```\n":      "", // the README's example, pasted
		"~~~\nreview: quiet\n~~~\nreview: chill":       "chill",
		"```\nreview: quiet":                           "", // unclosed: code up to the end
		"<!-- hint\nreview: quiet":                     "",
		"text\n\n    review: quiet":                    "", // indented: code
		"\treview: quiet":                              "",
		"    - [x] review: quiet":                      "",      // indented: code, list-shaped or not
		"- [ ] a\n    - [x] review: quiet":             "quiet", // a nested list item
		"- item\n\n      - [x] review: quiet":          "",      // code in a list item
		"- item\n\n  - [x] review: quiet":              "quiet",
		"    <!--\n\nreview: quiet":                    "quiet", // a comment marker in indented code is code
		"- a\n\n      <!--\n\nreview: quiet":           "quiet",
		">     <!--\n\nreview: quiet":                  "quiet",
		"> ```\nreview: quiet":                         "quiet", // a quoted fence ends with the quote
		"> ```\n> review: quiet":                       "",
		">     review: quiet":                          "", // code in a blockquote
		">\n> review: quiet":                           "quiet",
		"- ```\n  review: quiet\n  ```\nreview: chill": "chill", // a fence in a list item
		"```\n<!--\n```\nreview: quiet":                "quiet", // a comment marker in code is code
		"text\n    review: quiet":                      "quiet", // indented, but no blank line before: the paragraph goes on
		"````\n```\n````\nreview: chill":               "chill",
		"````\n```\nreview: quiet\n```\n````":          "", // a fence inside a longer one
		"review: quiet please, but assertive here":     "",
		"review: quiet  ":                              "quiet",
	} {
		if got := bodyProfile(body); got != want {
			t.Errorf("%q: %q, want %q", body, got, want)
		}
	}
}

// A failed write-access check drops no reply, also past the cap: nothing retries a chat job.
type deniedPR struct{ skipPR }

func (*deniedPR) CanWrite(string) (bool, error) { return false, errors.New("503") }
func (*deniedPR) React()                        {}
func (*deniedPR) Discussion() (forge.Discussion, error) {
	return forge.Discussion{Ours: true, Notes: []forge.Note{{ID: 1, Ours: true}, {ID: 2, Ours: true}, {ID: 3, Ours: true}, {ID: 4, Ours: true}}}, nil
}

type deniedForge struct {
	skipForge
	pr *deniedPR
}

func (f deniedForge) Open(*forge.Event) (forge.PR, error) { return f.pr, nil }

func TestChatAnswersOnFailedAccessCheck(t *testing.T) {
	e := &forge.Event{Kind: "pull_request_review_comment"} // no repository id: Chat stops right after the thread check
	e.Comment.Body = "why?"
	if err := Chat(t.Context(), deniedForge{pr: &deniedPR{}}, regexp.MustCompile(`@bot`), e); err == nil || !strings.Contains(err.Error(), "no repository id") {
		t.Fatal("Chat stopped elsewhere:", err)
	}
}

// reopenPR records the threads Reopen answered; refuse makes the forge refuse them.
type reopenPR struct {
	forge.PR
	refuse   bool
	reopened []string
}

func (p *reopenPR) Reopen(t forge.Thread, _ string, _ forge.Finding) error {
	if p.refuse {
		return errors.New("refused")
	}
	p.reopened = append(p.reopened, t.ID)
	return nil
}

// A fixed finding back reopens its thread, once; a folded one, one on another file and one the forge refuses post,
// without their thread to keep them off the line. A folded one at its thread's line is posted, folded.
func TestReopen(t *testing.T) {
	at := func(i int) *int { return &i }
	gone := []forge.Thread{{ID: "a", Path: "a.go"}, {ID: "b", Path: "b.go"}}
	cs := []review.Comment{
		{Path: "a.go", Title: "back", Again: at(0)},
		{Path: "a.go", Title: "twice", Again: at(0)},
		{Path: "a.go", Title: "folded", Again: at(1), Fold: true},
		{Path: "c.go", Title: "moved", Again: at(1)},
		{Path: "b.go", Title: "new"},
	}
	p := &reopenPR{}
	post, n, free := reopen(p, gone, "abcdef1", cs)
	titles := func(cs []review.Comment) (ts []string) {
		for _, c := range cs {
			ts = append(ts, c.Title)
		}
		return ts
	}
	if n != 1 || !slices.Equal(p.reopened, []string{"a"}) || !slices.Equal(titles(post), []string{"twice", "folded", "moved", "new"}) ||
		fmt.Sprint(free) != "map[b:true]" {
		t.Fatalf("reopened %v %d, post %v, free %v", p.reopened, n, titles(post), free)
	}
	gone[1].Line = 7
	seen := slices.DeleteFunc(slices.Clone(gone), func(t forge.Thread) bool { return free[t.ID] })
	if _, _, folded := forge.Split(review.Result{Comments: []review.Comment{{Path: "b.go", Line: 7, Title: "folded", Again: at(1), Fold: true}}}, seen, nil); len(folded) != 1 {
		t.Fatalf("folded at its thread's line: %v", folded)
	}
	if post, n, free := reopen(&reopenPR{refuse: true}, gone, "abcdef1", cs); n != 0 || len(post) != len(cs) || fmt.Sprint(free) != "map[a:true b:true]" {
		t.Fatalf("refused %v: %d, post %v", free, n, titles(post))
	}
}

func TestFailing(t *testing.T) {
	ran := map[string]string{"TestA": "fail", "TestA/x": "fail", "TestB": "pass", "TestC": "fail"}
	if n := failing(checks.Tests{Ran: ran, Broken: []string{"pkg"}}); n != 3 {
		t.Fatal("failing:", n)
	}
}

// The thread ids carry the keys the report looks findings up by: the open threads' and the posted ones, not a resolved one's.
func TestThreadIDs(t *testing.T) {
	open := forge.Thread{ID: "a", Comment: 11, Path: "a.go", Line: 5, Body: "_🟠 Major_ · **x**"}
	resolved := forge.Thread{ID: "b", Comment: 12, Path: "b.go", Line: 5, Body: "_🟠 Major_ · **y**", Resolved: true}
	fresh := review.Comment{Path: "c.go", Line: 1, Severity: "major", Title: "z"}
	threads := []forge.Thread{open, resolved}
	ids := threadIDs(threads, map[string]int64{report.ThreadKey(fresh): 5})
	for _, c := range openFindings(threads, nil, review.Result{Comments: []review.Comment{fresh}}) {
		if id := ids[report.ThreadKey(c)]; id != 11 && id != 5 {
			t.Errorf("%v: id %d", c, id)
		}
		if c.Earlier != (c.Path == "a.go") { // the open thread's comes from an earlier review, the fresh one doesn't
			t.Errorf("%v: earlier %v", c, c.Earlier)
		}
	}
	if len(ids) != 2 {
		t.Errorf("ids %v", ids)
	}
}

func TestStillOpen(t *testing.T) {
	major := forge.Thread{ID: "a", Path: "a.go", Line: 5, Body: "_🟠 Major_ · **x**"}
	resolved := forge.Thread{ID: "b", Path: "b.go", Line: 5, Resolved: true}
	lines := map[string]string{"a.go:5": "", "b.go:5": "", "c.go:1": ""}
	again := review.Comment{Path: "a.go", Line: 5, Severity: "major"}
	for _, tc := range []struct {
		name string
		cs   []review.Comment
		fix  []int
		want string
	}{
		{"repeat of an open thread", []review.Comment{again}, nil, "🟡 3/5 · 1 major open"},
		{"repeat on a resolved thread", []review.Comment{{Path: "b.go", Line: 5, Severity: "critical"}}, nil, "🟡 3/5 · 1 major open"},
		{"new one posted", []review.Comment{{Path: "c.go", Line: 1, Severity: "major"}}, nil, "🔴 4/5 · 2 majors open"},
		{"open one fixed", nil, []int{0}, "🟢 0/5 · nothing open"},
	} {
		r := review.Result{Comments: tc.cs, Fixed: tc.fix}
		threads := []forge.Thread{major, resolved}
		cs := stillOpen(threads, []forge.Thread{major}, r, r, threads, lines, true)
		if got := forge.Risked(cs, 0).String(); got != tc.want {
			t.Errorf("%s: %q, want %q", tc.name, got, tc.want)
		}
	}
	// reopened (not in post) counts, an unposted incremental review adds nothing
	r := review.Result{Comments: []review.Comment{again}}
	if cs := stillOpen(nil, nil, r, review.Result{}, nil, lines, false); len(cs) != 1 {
		t.Errorf("reopened: %v", cs)
	}
	if cs := stillOpen(nil, nil, r, r, nil, lines, false); len(cs) != 0 {
		t.Errorf("not posted: %v", cs)
	}
}

// Two rounds of the walkthrough's list. A full review posts two findings, both new. A push then fixes one, brings
// back one our reply had resolved, leaves one open (no tag now) and finds two: one in its own lines, one in code an
// earlier round read. The fixed one is resolved with the push's commit, one a person resolved just resolved.
func TestFindingRows(t *testing.T) {
	at := func(i int) *int { return &i }
	tags := func(rs []forge.Row) string {
		var out []string
		for _, r := range rs {
			out = append(out, fmt.Sprintf("%s:%d:%s:%s", r.Title, r.ID, r.Tag, r.Fixed))
		}
		return strings.Join(out, " | ")
	}
	a := review.Comment{Path: "a.go", Line: 5, Severity: "major", Title: "A", Body: "a"}
	b := review.Comment{Path: "b.go", Line: 3, Severity: "minor", Title: "B", Body: "b"}
	lines := map[string]string{"a.go:5": "", "b.go:3": "", "c.go:1": "", "c.go:20": "", "e.go:9": ""}
	r := review.Result{Comments: []review.Comment{a, b}}
	ids := threadIDs(nil, map[string]int64{report.ThreadKey(a): 101, report.ThreadKey(b): 102})
	cs := stillOpen(nil, nil, r, r, nil, lines, true)
	opened, resolved := findingRows(nil, nil, nil, cs, r, r, ids, nil, "1111111aaa")
	if got := tags(opened); got != "A:101:new: | B:102:new:" || resolved != nil {
		t.Fatalf("first round: %s / %s", got, tags(resolved))
	}

	thread := func(id string, n int64, c review.Comment) forge.Thread {
		return forge.Thread{ID: id, Comment: n, Path: c.Path, Line: c.Line, Body: forge.Format(forge.Finding{Comment: c}, "") + forge.Seal(forge.Finding{})}
	}
	c := review.Comment{Path: "c.go", Line: 1, Severity: "major", Title: "C", Body: "c"}
	d := review.Comment{Path: "d.go", Line: 2, Severity: "nit", Title: "D", Body: "d"}
	ta, tb, tc, td := thread("a", 101, a), thread("b", 102, b), thread("c", 103, c), thread("d", 104, d)
	tc.Resolved, tc.Addressed, tc.Notes = true, true, []forge.Note{{Ours: true, Body: forge.AddressedIn("0000000bbb")}}
	td.Resolved = true
	threads := []forge.Thread{ta, tb, tc, td}
	open, gone := []forge.Thread{ta, tb}, []forge.Thread{tc}
	back := c
	back.Again = at(0)
	e := review.Comment{Path: "e.go", Line: 9, Severity: "major", Title: "E", Body: "e"}
	f := review.Comment{Path: "c.go", Line: 20, Severity: "minor", Title: "F", Body: "f"}
	near := diff.RightLines("diff --git a/c.go b/c.go\n--- a/c.go\n+++ b/c.go\n@@ -20,0 +20,1 @@\n+x\n", true)
	r = review.Result{Comments: review.Fresh([]review.Comment{back, e, f}, near), Fixed: []int{0}}
	post := r
	post.Comments, _, _ = reopen(&reopenPR{}, gone, "2222222ccc", r.Comments)
	ids = threadIDs(threads, map[string]int64{report.ThreadKey(e): 105, report.ThreadKey(f): 106})
	cs = stillOpen(threads, open, r, post, threads, lines, true)
	opened, resolved = findingRows(threads, open, gone, cs, r, post, ids, near, "2222222ccc")
	opened, _ = forge.Rows(opened)
	resolved, _ = forge.Rows(resolved)
	if got := tags(opened); got != "C:103:back: | E:105:new, in code from an earlier round: | B:102:: | F:106:new:" {
		t.Errorf("open: %s", got)
	}
	if got := tags(resolved); got != "A:101::2222222 | D:104::" {
		t.Errorf("resolved: %s", got)
	}
	// a thread our reply resolved in an earlier round keeps that commit
	if got := forge.FixedIn(tc); got != "0000000" {
		t.Errorf("FixedIn: %q", got)
	}
	// a full review has no earlier-round tag
	if opened, _ := findingRows(threads, open, gone, cs, r, post, ids, nil, "2222222ccc"); tags(opened[2:]) != "E:105:new: | F:106:new:" {
		t.Errorf("full: %s", tags(opened))
	}
}

// giveForge opens a PR whose Refresh moves the head, as a stale queued event's does.
type giveForge struct {
	forge.Forge
	pr *givePR
}

func (giveForge) Bot() string                           { return "bot" }
func (f giveForge) Open(*forge.Event) (forge.PR, error) { return f.pr, nil }

type givePR struct {
	*skipPR
	e         *forge.Event
	head, now string // now: the PR's state on Refresh
	noteErr   error
}

func (p *givePR) Refresh() error {
	p.e.PullRequest.Head.SHA, p.e.PullRequest.State = p.head, p.now
	return nil
}

func (p *givePR) Note(id int64, b string) (int64, error) {
	if p.noteErr != nil {
		return 0, p.noteErr
	}
	return p.skipPR.Note(id, b)
}

// GiveUp marks the queued head failed; a note it couldn't post is its error, so the server keeps the review pending.
// A head that moved since is ErrMoved (the runs that stopped were on another), a closed PR needs nothing.
func TestGiveUp(t *testing.T) {
	e := &forge.Event{}
	a := strings.Repeat("a", 40)
	e.PullRequest.Head.SHA = a
	pr := &givePR{skipPR: &skipPR{}, e: e, head: a, now: "open"}
	if err := GiveUp(giveForge{pr: pr}, e, 3); err != nil || len(pr.notes) != 1 || !strings.Contains(pr.notes[0], "Review of `aaaaaaa` not retried") ||
		pr.status != "success Review failed: the server stopped during it" { // allow_failure's default
		t.Fatalf("%v %q %q", err, pr.notes, pr.status)
	}
	pr.noteErr = errors.New("forge down")
	if err := GiveUp(giveForge{pr: pr}, e, 3); err == nil {
		t.Fatal("a note that isn't out is no error")
	}
	pr.noteErr, pr.notes, pr.head = nil, nil, strings.Repeat("b", 40)
	if err := GiveUp(giveForge{pr: pr}, e, 3); !errors.Is(err, ErrMoved) || len(pr.notes) != 0 {
		t.Fatalf("moved head: %v %q", err, pr.notes)
	}
	pr.now = "closed"
	if err := GiveUp(giveForge{pr: pr}, e, 3); err != nil || len(pr.notes) != 0 {
		t.Fatalf("closed PR: %v %q", err, pr.notes)
	}
}

// A PR whose diff adds, changes or deletes review.json says the change applies after the merge, and why a broken one
// fails. One that leaves it alone says nothing, also when the base branch got one after the PR branched.
func TestConfigNote(t *testing.T) {
	const (
		other   = "diff --git a/main.go b/main.go\n--- a/main.go\n+++ b/main.go\n@@ -1 +1 @@\n-a\n+b\n"
		changed = "diff --git a/review.json b/review.json\n--- a/review.json\n+++ b/review.json\n@@ -1 +1 @@\n-{}\n+{\"tests\":true}\n"
		added   = "diff --git a/review.json b/review.json\nnew file mode 100644\n--- /dev/null\n+++ b/review.json\n@@ -0,0 +1 @@\n+{}\n"
		deleted = "diff --git a/review.json b/review.json\ndeleted file mode 100644\n--- a/review.json\n+++ /dev/null\n@@ -1 +0,0 @@\n-{}\n"
		changes = " · ⚠️ review.json changes in this MR and applies after the merge; this review used "
	)
	no := func(review.Settings) bool { return false }
	wider := func(h review.Settings) bool { return h.Parts(false) > 4 }
	for _, c := range []struct {
		name, raw, used, head string
		wider                 func(review.Settings) bool
		want                  string
	}{
		{"unchanged", other, "`main`'s", `{"tests":false}`, no, ""},
		{"added on the base after branching", other, "`main`'s", "", no, ""},
		{"changed", other + changed, "`main`'s", `{"tests":true}`, no, changes + "`main`'s"},
		{"head only", added, "the defaults", `{"large_pr":"all"}`, no, changes + "the defaults"},
		{"deleted", deleted, "`main`'s", "none", no, changes + "`main`'s"},
		{"broken head", added, "the defaults", `{"ignore":`, no, changes + "the defaults; the new one is broken: unexpected end of JSON input"},
		{"emptied", changed, "`main`'s", "", no, changes + "`main`'s"},
		{"head gone", changed, "`main`'s", "none", wider, changes + "`main`'s; the new one couldn't be read to check it"},
		{"wider", changed, "the defaults", `{"max_parts":"auto"}`, wider, changes + "the defaults; the new one would review more of its files"},
	} {
		head := func(n string) (string, error) {
			if n != "review.json" || c.head == "none" {
				return "", fs.ErrNotExist
			}
			return c.head, nil
		}
		if got := configNote(c.raw, c.used, "MR", head, c.wider); got != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
}

// With YAML around: moving over from JSON is one change, and JSON edited beside YAML never applies.
func TestConfigNoteYAML(t *testing.T) {
	wider := func(h review.Settings) bool { return h.Parts(false) > 4 }
	add := func(n string) string {
		return "diff --git a/" + n + " b/" + n + "\nnew file mode 100644\n--- /dev/null\n+++ b/" + n + "\n@@ -0,0 +1 @@\n+x\n"
	}
	edit := func(n string) string {
		return "diff --git a/" + n + " b/" + n + "\n--- a/" + n + "\n+++ b/" + n + "\n@@ -1 +1 @@\n-x\n+y\n"
	}
	const empty = "diff --git a/review.yaml b/review.yaml\nnew file mode 100644\nindex 0000000..e69de29\n"
	const renamed = "diff --git a/review.json b/review.yaml\nsimilarity index 100%\nrename from review.json\nrename to review.yaml\n"
	gone := "diff --git a/review.json b/review.json\ndeleted file mode 100644\n--- a/review.json\n+++ /dev/null\n@@ -1 +0,0 @@\n-{}\n"
	goneYAML := strings.ReplaceAll(gone, "review.json", "review.yaml")
	const left = " · ⚠️ review.yaml changes in this PR and applies after the merge; this review used `main`'s"
	const unknown = " · ⚠️ review.json changes in this PR; whether it applies after the merge is unknown: review.yaml couldn't be read; this review used `main`'s"
	for _, c := range []struct{ name, raw, yaml, yml, json, want string }{
		{"moved", add("review.yaml") + gone, "profile: quiet", "", "", " · ⚠️ review.yaml and review.json change in this PR and apply after the merge; this review used `main`'s"},
		{"broken", add("review.yaml"), "routes: [{name: a, when: riksy}]", "", "{}", " · ⚠️ review.yaml changes in this PR and applies after the merge; this review used `main`'s; the new one is broken: route a: when: undeclared reference to 'riksy' (did you mean 'risky'?) (line 1, column 1); review.json no longer counts then"},
		{"added beside json", add("review.yaml"), "profile: quiet", "", "{}", left + "; review.json no longer counts then"},
		{"added beside yml and json", add("review.yaml"), "profile: quiet", "a: b", "{}", left + "; review.yml no longer counts then"},
		{"added beside an edited yml", add("review.yaml") + edit("review.yml"), "profile: quiet", "a: b", "{}", left + "; review.yml changes without effect: review.yaml overrides it"},
		{"edited beside json", edit("review.yaml"), "profile: quiet", "", "{}", left},
		{"added empty", empty, "empty", "", "{}", left + "; review.json no longer counts then"},
		{"renamed", renamed, "{}", "", "", " · ⚠️ review.yaml and review.json change in this PR and apply after the merge; this review used `main`'s"},
		{"yaml deleted, json edited, yml stays", goneYAML + edit("review.json"), "", "profile: quiet", "{}", left + "; review.yml counts then; review.json changes without effect: review.yml overrides it"},
		{"yaml left alone and unreadable", edit("review.json"), "502", "", "{}", unknown},
		{"yaml left alone and unreadable, json deleted", gone, "502", "", "", unknown},
		{"yaml deleted, json edited, yml unreadable", goneYAML + edit("review.json"), "", "502", "{}", " · ⚠️ review.yaml and review.json change in this PR; whether they apply after the merge is unknown: review.yml couldn't be read; this review used `main`'s"},
		{"yaml deleted, yml unreadable", goneYAML, "", "502", "", left + "; review.yml couldn't be read to check it"},
		{"both deleted", goneYAML + gone, "", "", "", " · ⚠️ review.yaml and review.json change in this PR and apply after the merge; this review used `main`'s"},
		{"json counts again", goneYAML, "", "", "{}", left + "; review.json counts then"},
		{"json counts again, broken", goneYAML, "", "", "{", left + "; review.json, which then counts, is broken: unexpected end of JSON input"},
		{"json counts again, wider", goneYAML, "", "", `{"max_parts":"auto"}`, left + "; review.json, which then counts, would review more of its files"},
		{"deleted beside yaml", gone, "profile: quiet", "", "", " · ⚠️ review.json changes in this PR without effect: review.yaml overrides it"},
		{"unreadable beside json", add("review.yaml"), "502", "", "{}", left + "; the new one couldn't be read to check it"},
		{"both changed", add("review.yaml") + add("review.json"), "profile: quiet", "", "{}", left + "; review.json changes without effect: review.yaml overrides it"},
		{"both changed, yaml broken", add("review.yaml") + add("review.json"), "a: [", "", "{}", left + "; the new one is broken: yaml: line 1: did not find expected node content; review.json changes without effect: review.yaml overrides it"},
		{"both changed, yaml unreadable", add("review.yaml") + add("review.json"), "502", "", "{}", left + "; the new one couldn't be read to check it; review.json changes without effect: review.yaml overrides it"},
		{"overridden", add("review.json"), "profile: quiet", "", "{}", " · ⚠️ review.json changes in this PR without effect: review.yaml overrides it"},
	} {
		head := func(n string) (string, error) {
			switch s := map[string]string{"review.yaml": c.yaml, "review.yml": c.yml, "review.json": c.json}[n]; s {
			case "": // no file
				return "", fs.ErrNotExist
			case "502":
				return "", errors.New(s)
			case "empty":
				return "", nil
			default:
				return s, nil
			}
		}
		if got := configNote(c.raw, "`main`'s", "PR", head, wider); got != c.want {
			t.Errorf("%s: %q", c.name, got)
		}
	}
}

// Whose PR may have its issues read, and the repo's address they are named by.
func TestIssues(t *testing.T) {
	none := review.Settings{Tickets: []string{}}
	for _, c := range []struct {
		forge, vis, url string
		cfg             review.Settings
		own, want       bool
		repo            string
	}{
		{"github", "private", "https://github.com/o/pull/pull/7", review.Settings{}, true, true, "https://github.com/o/pull"},
		{"github", "public", "https://github.com/o/r/pull/7", review.Settings{}, false, true, "https://github.com/o/r"},
		{"github", "public", "https://github.com/o/r/pull/7", none, true, false, ""},
		{"gitlab", "private", "https://gl/g/s/p/-/merge_requests/3", review.Settings{}, true, true, "https://gl/g/s/p"},
		{"gitlab", "public", "https://gl/g/s/p/-/merge_requests/3", review.Settings{}, false, false, ""},
		{"forgejo", "public", "https://f/o/r/pulls/7", review.Settings{}, false, true, "https://f/o/r"},
		{"forgejo", "private", "https://f/o/r/pulls/7", review.Settings{}, false, false, ""},
	} {
		e := &forge.Event{Forge: c.forge}
		e.PullRequest.HTMLURL, e.PullRequest.Base.Repo.Visibility = c.url, c.vis
		if is := issues(&skipPR{}, e, c.cfg, c.own); (is.Get != nil) != c.want || is.Repo != c.repo {
			t.Errorf("%+v: read %v, repo %q", c, is.Get != nil, is.Repo)
		}
	}
}
