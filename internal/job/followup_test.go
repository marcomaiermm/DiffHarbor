package job

import (
	"diffharbor/internal/forge"
	"diffharbor/internal/proc"
	"diffharbor/internal/review"
	"diffharbor/internal/ticket"
	"errors"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"regexp"
	"strings"
	"testing"
)

// ticketPR is a PR with a walkthrough whose issues are taken, or refused.
type ticketPR struct {
	chatPR
	opened []string
	refuse error
}

func (p *ticketPR) OpenIssue(title, body string) (string, error) {
	if p.refuse != nil {
		return "", p.refuse
	}
	p.opened = append(p.opened, title+"\n"+body)
	return "https://f/o/r/issues/7", nil
}

type ticketForge struct {
	chatForge
	pr *ticketPR
}

func (f ticketForge) Open(*forge.Event) (forge.PR, error) { return f.pr, nil }

// A follow-up's box, `@bot issue 1` or a maintainer's words get its ticket in the repo's template: opened and linked in
// the walkthrough, or to copy where the forge refuses. Nobody else's do.
func TestChatTicket(t *testing.T) {
	defer func(pi bool, a review.Agent) { proc.AsPi, chatAgent = pi, a }(proc.AsPi, chatAgent)
	proc.AsPi, proc.DataDir = false, t.TempDir()
	origin := t.TempDir()
	c := exec.Command("sh", "-c", `set -e; git init -q -b main; git config uploadpack.allowAnySHA1InWant true; git config uploadpack.allowFilter true
mkdir -p .github/ISSUE_TEMPLATE; echo 'blank_issues_enabled: false' > .github/ISSUE_TEMPLATE/config.yml
echo '## A wish' > .github/ISSUE_TEMPLATE/a_feature.md; echo '## What breaks' > .github/ISSUE_TEMPLATE/bug.md
echo 1 > a.txt; git add .; git commit -q -m base; git rev-parse main; git checkout -q -b pr; echo 2 > a.txt
echo '## From the PR' > .github/ISSUE_TEMPLATE/bug.md; git commit -q -am pr; git rev-parse pr`)
	c.Dir = origin
	c.Env = append(c.Environ(), "GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@t", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@t")
	out, err := c.Output()
	if err != nil {
		t.Fatal(err)
	}
	shas := strings.Fields(string(out))
	const wrote = `{"reply":"","ticket":{"title":"Retry loses the order","body":"## What breaks\n\nb.go:9"}}`

	for _, tc := range []struct {
		name, comment, reply string
		tick, thread, write  bool
		refuse               error
		opened, prompted     bool
		said, line           string // in the reply ("" = none), in the walkthrough
	}{
		{name: "box", tick: true, write: true, reply: wrote, opened: true, prompted: true, line: "- **1.** Retry · `b.go:9` · [#7](https://f/o/r/issues/7)\n- [ ] **2.** Log"},
		{name: "number", comment: "@bot issue 1", write: true, reply: wrote, opened: true, prompted: true, said: "🎫 Opened [#7](", line: "[#7](https://f/o/r/issues/7)"},
		{
			name: "refused", tick: true, write: true, reply: wrote, refuse: errors.New("403"), prompted: true,
			said: "🎫 **Issue to copy** · I couldn't open an issue here, I may lack the permission\n\n**Title**\n\n````\nRetry loses the order\n````\n\n**Description**\n\n````\n## What breaks", line: "- [ ] **1.** Retry",
		},
		{name: "fixed since", tick: true, write: true, reply: `{"reply":"Fixed in a.txt."}`, prompted: true, said: "Fixed in a.txt.", line: "- [ ] **1.** Retry"},
		{name: "unknown number", comment: "@bot issue 5", write: true, said: "lists no follow-up 5", line: "- [ ] **1.** Retry"},
		{name: "no access", comment: "@bot issue 1", said: "only for people with write access", line: "- [ ] **1.** Retry"},
		{name: "words", comment: "@bot dafür bitte ein Issue anlegen", write: true, reply: wrote, opened: true, prompted: true, said: "🎫 Opened", line: "- [ ] **1.** Retry"},
		{name: "words, no access", comment: "@bot open an issue for it", reply: wrote, line: "- [ ] **1.** Retry"},
		{name: "thread", thread: true, comment: "out of scope, make it a ticket", write: true, reply: wrote, opened: true, prompted: true, said: "🎫 Opened"},
		{name: "thread, our offer taken", thread: true, comment: "issue", write: true, reply: wrote, opened: true, prompted: true, said: "🎫 Opened"},
		{name: "thread, no ticket meant", thread: true, comment: "that is no issue, the file is generated", write: true, reply: wrote},
	} {
		t.Run(tc.name, func(t *testing.T) {
			pr := &ticketPR{chatPR: chatPR{write: tc.write}, refuse: tc.refuse}
			s, err := forge.LoadSticky(pr)
			if err != nil {
				t.Fatal(err)
			}
			s.State = forge.State{SHA: shas[1], Offer: "Tick one.", FollowUps: []forge.FollowUp{{Title: "Retry", Path: "b.go", Line: 9, Body: "x"}, {Title: "Log", Path: "c.go", Line: 1, Body: "y"}}}
			if err := s.Post("", "foot"); err != nil {
				t.Fatal(err)
			}
			fake := &systemFake{chatFake: chatFake{reply: tc.reply}}
			chatAgent = fake
			e := &forge.Event{Kind: "issue_comment", Forge: "github", Action: "created"}
			e.Repository.ID, e.Repository.CloneURL = 1, "file://"+origin
			e.PullRequest.Head.SHA, e.PullRequest.Base.SHA, e.PullRequest.Base.Ref = shas[1], shas[0], "main"
			e.PullRequest.Head.Ref, e.PullRequest.HTMLURL = "feat/step-2", "https://f/o/r/pull/3"
			e.Comment.ID, e.Comment.Body, e.Comment.User.Login, e.Sender.Login = 2, tc.comment, "ann", "ann"
			if tc.thread {
				e.Kind = "pull_request_review_comment"
				pr.last = tc.comment
			}
			if tc.tick {
				from := pr.notes[0]
				e.Action, e.Changes.Body.From, e.Comment.Body = "edited", from, strings.Replace(from, "- [ ] **1.**", "- [x] **1.**", 1)
				pr.notes = []string{e.Comment.Body}
			}
			mention := regexp.MustCompile(`@bot`)
			if AsksReview(mention, e) {
				t.Fatal("queued as a review")
			}
			if err := Chat(t.Context(), ticketForge{pr: pr}, mention, e); err != nil {
				t.Fatal(err)
			}
			if (len(pr.opened) > 0) != tc.opened || tc.opened && !strings.HasSuffix(pr.opened[0], "b.go:9\n\nFrom the review of https://f/o/r/pull/3") {
				t.Errorf("opened %q", pr.opened)
			}
			// the templates of the base, never the PR's; the bug's first, no config
			if at := strings.Index(fake.system, "## What breaks"); (at > 0) != tc.prompted || tc.prompted && (at > strings.Index(fake.system, "## A wish") ||
				strings.Contains(fake.system, "From the PR") || strings.Contains(fake.system, "blank_issues")) {
				t.Errorf("system prompt: %s", fake.system)
			}
			if got := strings.Join(pr.log, "\n"); !strings.Contains(got, tc.said) || tc.said == "" && strings.Contains(got, "🎫") {
				t.Errorf("said %q", got)
			}
			if now := pr.notes[len(pr.notes)-1]; !strings.Contains(now, tc.line) || strings.Contains(now, "[x]") || !strings.Contains(now, "foot") {
				t.Errorf("walkthrough: %s", now)
			}
		})
	}
}

// A PR that names a ticket in our own template gets its Outcome, Notes and Done when checked.
func TestOwnTemplate(t *testing.T) {
	filled := regexp.MustCompile(`<[^>]+>`).ReplaceAllString(ownTemplate, "x")
	issues := ticket.Issues{Path: "o/r", Repo: "https://f/o/r", Get: func(int) (*ticket.Ticket, error) { return ticket.Issue("t", filled, "open", ""), nil }}
	f := ticket.Lookup(t.Context(), nil, issues, "Fixes #1", "", "", "")
	if len(f.Tickets) != 1 || f.Tickets[0].Outcome != "x" || f.Tickets[0].Notes != "- x" || len(f.Tickets[0].DoneWhen) != 1 {
		t.Fatalf("read back %+v", f)
	}
}

// The tracker first; the repo's issues where there is none or it doesn't take it, saying so.
func TestTicketsTo(t *testing.T) {
	srv := httptest.NewServer(http.NotFoundHandler())
	defer srv.Close()
	defer func(u, k string) { ticket.URL, ticket.APIKey = u, k }(ticket.URL, ticket.APIKey)
	for _, c := range []struct {
		tracker bool
		cfg     review.Settings
		found   ticket.Found
		want    ticketTo
	}{
		{want: ticketTo{Issues: true}},
		{cfg: review.Settings{Tickets: []string{"PROJ"}}, want: ticketTo{Issues: true}},
		{cfg: review.Settings{Tickets: []string{}}},
		{cfg: review.Settings{FollowUps: "text"}, tracker: true, found: ticket.Found{ID: "WID-1"}},
		{tracker: true, found: ticket.Found{ID: "WID-1"}, cfg: review.Settings{Tickets: []string{"OPS", "WID"}}, want: ticketTo{"WID", true}},
		{tracker: true, found: ticket.Found{ID: "#4"}, cfg: review.Settings{Tickets: []string{"ops"}}, want: ticketTo{"OPS", true}},
		{tracker: true, found: ticket.Found{ID: "#4"}, want: ticketTo{Issues: true}},
	} {
		ticket.URL, ticket.APIKey = "", ""
		if c.tracker {
			ticket.URL, ticket.APIKey = srv.URL, "k"
		}
		if got := ticketsTo(c.cfg, c.found); got != c.want {
			t.Errorf("%+v: got %+v, want %+v", c, got, c.want)
		}
	}
	ticket.URL, ticket.APIKey = srv.URL, "k"
	pr := &ticketPR{}
	if link, _, said := (ticketTo{"WID", true}).open(t.Context(), pr, "k", ticketText{"T", "b"}, "u"); link != "[#7](https://f/o/r/issues/7)" ||
		said != "🎫 Opened "+link+": T · my key may not open one in WID" {
		t.Errorf("link %q, said %q", link, said)
	}
	pr.refuse = errors.New("403")
	if link, _, said := (ticketTo{"WID", true}).open(t.Context(), pr, "k", ticketText{"T", "b"}, "u"); link != "" ||
		!strings.HasPrefix(said, "🎫 **Issue to copy** · my key may not open one in WID; I couldn't open an issue here, I may lack the permission\n\n**Title**") {
		t.Errorf("link %q, said %q", link, said)
	}
}
