// Package forge is what the review and chat jobs need from a code host: GitHub (forge/github) or GitLab
// (forge/gitlab). It also holds what both render the same: the walkthrough comment and the findings.
package forge

import (
	"diffharbor/internal/knowledge"
	"diffharbor/internal/report"
	"diffharbor/internal/review"
	"diffharbor/internal/text"
	"diffharbor/internal/ticket"
	"errors"
	"fmt"
	"log"
	"maps"
	"net/http"
	"net/url"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Mark tags everything the bot posts: its threads, replies and reviews.
const Mark = "<!-- diffharbor -->"

// ErrSignature is a webhook whose signature or token doesn't match.
var ErrSignature = errors.New("bad webhook signature")

// ErrDenied is a call the forge refused the token for (401, 403): its API errors match it with errors.Is.
var ErrDenied = errors.New("the forge refused the token")

// Forge is one code host the server takes webhooks from.
type Forge interface {
	// Bot is the bot's handle: @Bot in a comment talks to it.
	Bot() string
	// Parse checks a webhook and reads it into an Event; nil, nil for events the bot ignores.
	Parse(h http.Header, body []byte) (*Event, error)
	// Open gets the access the jobs need for the event's PR.
	Open(e *Event) (PR, error)
	// Boxes reports whether everyone who may ask for a review can tick a box in our comment (AskLarge); on GitLab
	// only the maintainers can.
	Boxes() bool
	// Instance is the host the forge's API is on: two GitLabs can each have a project 5.
	Instance() string
}

// RepoID names e's repo for good: its forge, the forge's instance and the repo's ID, which survive a rename and
// differ for a new repo of the old name.
func RepoID(f Forge, e *Event) (string, error) {
	if e.Repository.ID == 0 {
		return "", fmt.Errorf("%s: no repository id", e.Repo())
	}
	return fmt.Sprintf("%s:%s:%d", e.Forge, f.Instance(), e.Repository.ID), nil
}

// PR is one pull or merge request, opened for a job.
type PR interface {
	// Refresh reloads the event's PullRequest: a redelivered or long-queued event can be stale.
	Refresh() error
	// Status sets the commit status: pending, success or error. Failures only log.
	Status(sha, state, desc string)
	// ReadToken reads the repo: what git fetches with, through the vault as root (git runs next to the PR's code).
	ReadToken() (string, error)
	// File returns the first of names that can be read at ref (the base, so the PR can't change it), "" without one.
	File(ref string, names ...string) string
	// Read returns the file name at ref. The error is fs.ErrNotExist only when the forge says there is none.
	Read(ref, name string) (string, error)
	// NestedRules returns the AGENTS.md (or CLAUDE.md) at ref in the dirs above files, below the root.
	NestedRules(ref string, files []string) string
	// Skills copies the review skills at ref, from the first of dirs that exists, under dst.
	Skills(ref string, dirs []string, dst string)
	// Wiki returns the repo's wiki pages (markdown), none when the forge can't read them.
	Wiki() ([]knowledge.File, error)
	// Issue reads issue n of the repo; nil when there is none, or none to show: a confidential one, a PR's number.
	Issue(n int) (*ticket.Ticket, error)
	// OpenIssue opens an issue in the repo and returns its address.
	OpenIssue(title, body string) (string, error)
	// Notes are the PR's top-level comments, oldest first.
	Notes() ([]Note, error)
	// Note posts a top-level comment (id 0) or edits ours, and returns its id.
	Note(id int64, body string) (int64, error)
	// Threads are our inline findings on the PR.
	Threads() ([]Thread, error)
	// Voted is Threads with Up and Down filled: who reacted 👍 and 👎 on each finding. Only the outcome collection
	// reads reactions; they cost a call per thread on GitLab.
	Voted() ([]Thread, error)
	// Configure takes the repo's review.yaml, before Resolve and Post.
	Configure(cfg review.Settings)
	// Resolve answers a thread whose finding sha fixed, then resolves it. On GitLab the answer may wait for Post or
	// Publish, to go out with the review.
	Resolve(t Thread, sha string)
	// Reopen answers a resolved thread with c, a finding a commit (sha) brought back, and reopens it. An error:
	// nothing was posted.
	Reopen(t Thread, sha string, c Finding) error
	// Publish sends what Resolve held back when no Post follows.
	Publish()
	// Post sends the findings of a review of sha: on lines of the PR's diff raw inline, the rest in one comment.
	// Returns how many it posted, the folded ones (Comment.Fold) not.
	Post(sha string, r review.Result, threads []Thread, raw, footer string) (int, error)
	// Discussion is the thread of the event's review comment.
	Discussion() (Discussion, error)
	// Reply answers the event's comment: in its thread, or on the PR.
	Reply(body string) error
	// ResolveDiscussion resolves the thread of the event's review comment.
	ResolveDiscussion() error
	// React puts 👀 on the event's comment.
	React()
	// CanWrite reports whether login may push to the repo.
	CanWrite(login string) (bool, error)
	// Others are the repo's open PRs but this one, the 50 updated last, with the files they change (no Clash).
	Others() ([]report.Other, error)
	// Patches is PR n's diff by file: hunks only, none for binary or huge files.
	Patches(n int) (map[string]string, error)
	// Summaries are the texts of the reviews Post sent, as they read now, and what else it lists beside them: Prune
	// picks ours. Revise rewrites one of them.
	Summaries() ([]Note, error)
	Revise(id int64, body string) error
	// Posted is the comment id of each finding Post sent inline, by report.ThreadKey; none for one the forge didn't
	// place, or when it couldn't read the ids back.
	Posted() map[string]int64
	// Links is how the forge links what a report points to.
	Links() report.Forge
	// Checks are the CI's checks of sha, the latest of each, without our own "diffharbor" status.
	Checks(sha string) ([]report.Check, error)
	// Members are the logins of the people with access to the repo, bots left out, sorted.
	Members() ([]string, error)
}

// Note is a comment.
type Note struct {
	ID    int64
	Login string
	Body  string
	Ours  bool // the bot wrote it, as its user now or as an alias
	// Alias: Ours, but by a former bot user (GitLab's GITLAB_BOT_ALIASES): read like ours, not ours to edit.
	Alias bool
	// Edited after it was posted: chat skips edits, so what it says now was never queued.
	Edited bool
}

// Thread is one of our inline review threads.
type Thread struct {
	ID       string // GitHub: GraphQL node id; GitLab: discussion id
	Comment  int64  // id of the first comment
	Resolved bool
	Path     string
	Line     int // 0 when the line is outdated
	Original int
	Body     string
	Replies  string // Answers(): the last replies, where a maintainer declines what the finding or our answer said
	Notes    []Note // the replies after the first comment (GitHub: the last 10): the outcome count reads who decided what
	// Addressed(): resolved by our "✅ Addressed in", nobody replied since. A commit fixed it: one bringing it back
	// reopens it.
	Addressed bool
	Up, Down  []string // Voted(): logins that reacted 👍 and 👎 on the finding
}

// AddressedIn is Resolve's answer: sha fixed the thread's finding.
func AddressedIn(sha string) string { return fmt.Sprintf("%s`%s`\n\n%s", addressed, sha[:7], Mark) }

const addressed = "✅ Addressed in "

// Addressed reports whether a thread's last reply (ns) is our AddressedIn.
func Addressed(ns []Note) bool {
	return len(ns) > 0 && ns[len(ns)-1].Ours && strings.HasPrefix(ns[len(ns)-1].Body, addressed)
}

var addressedSHA = regexp.MustCompile("^" + addressed + "`([0-9a-f]{7})`")

// FixedIn is the commit t's AddressedIn names, "" when its last reply is none.
func FixedIn(t Thread) string {
	if !t.Addressed || len(t.Notes) == 0 {
		return ""
	}
	if m := addressedSHA.FindStringSubmatch(t.Notes[len(t.Notes)-1].Body); m != nil {
		return m[1]
	}
	return ""
}

// ThreadResolved ends chat's answer that resolves its thread: on Forgejo, whose API can't resolve one, the answer
// stands for it.
const ThreadResolved = "✅ _Thread resolved._"

// BackIn is Reopen's answer: the finding c, back in sha. format is the forge's Format, made safe for it.
func BackIn(sha string, c Finding, format func(Finding) string) string {
	return fmt.Sprintf("🔁 Back in `%s`, at `%s:%d`\n\n%s\n\n%s", sha[:7], c.Path, c.Line, format(c), Mark)
}

// Answers are a thread's last replies after its first comment, cleaned and cut short for a prompt.
func Answers(ns []Note) string {
	var b strings.Builder
	for _, n := range ns[max(0, len(ns)-3):] {
		fmt.Fprintf(&b, "\n\n**@%s**: %s", n.Login, text.Truncate(Clean(n.Body), 300))
	}
	return b.String()
}

// Discussion is a review thread with what it is about.
type Discussion struct {
	Ours     bool   // we started it: chat may resolve it
	Resolved bool   // someone resolved it already
	About    string // markdown: the file and its hunk
	Notes    []Note
}

// RuleDirs are the dirs above files, below the root, whose AGENTS.md applies to them.
func RuleDirs(files []string) []string {
	want := map[string]bool{}
	for _, f := range files {
		for d := path.Dir(f); d != "."; d = path.Dir(d) {
			want[d] = true
		}
	}
	return slices.Sorted(maps.Keys(want))
}

// Rules joins the rules files of pick (dir -> its AGENTS.md or CLAUDE.md): at most 5 files and 6000 chars.
func Rules(pick map[string]string, read func(string) string) string {
	var b strings.Builder
	for _, d := range slices.Sorted(maps.Keys(pick))[:min(len(pick), 5)] {
		if s := strings.TrimSpace(read(pick[d])); s != "" {
			fmt.Fprintf(&b, "\n\n### %s (for changes under %s/)\n\n%s", pick[d], d, s)
		}
	}
	return text.Truncate(b.String(), 6000)
}

// reportSecret is a report link's secret (job.Secret) in a comment, also percent-encoded: /r/ decodes it.
var reportSecret = regexp.MustCompile(`(?:/|%2[Ff])(?:[A-Z2-7]|%[0-9A-Fa-f]{2}){26}\b`)

// First is PR.File by way of read, PR.Read at a ref.
func First(names []string, read func(name string) (string, error)) string {
	for _, n := range names {
		if s, err := read(n); err == nil {
			return s
		}
	}
	return ""
}

// Redact cuts report links' secrets from text for a prompt: they are the PR's readers', not the model's.
func Redact(s string) string { return reportSecret.ReplaceAllString(s, "/…") }

// Fold is a block that opens on a click, for a reply.
func Fold(summary, body string, open bool) string { return fold(summary, body, open, false) }

// Checked says which commit a reply checked: a push the forge hasn't taken into the PR yet reads as "not fixed"
// otherwise. With calls, what the answer read and ran (agent.Calls), folded under it.
func Checked(sha string, calls []string) string {
	sha = sha[:min(7, len(sha))]
	if len(calls) == 0 {
		return "🔎 _Checked at " + sha + "._"
	}
	var b strings.Builder
	for _, c := range calls[:min(len(calls), maxCalls)] { // model output about untrusted code: bounded, and it can't end the block
		b.WriteString(strings.ReplaceAll(text.OneLine(c, 160), "`", "'") + "\n")
	}
	if len(calls) > maxCalls {
		fmt.Fprintf(&b, "… %d more\n", len(calls)-maxCalls)
	}
	return fold(checkedAt+sha, "```text\n"+b.String()+"```", false, false)
}

const (
	maxCalls  = 15
	checkedAt = "🔎 Checked at "
)

// checkedCalls is Checked's fold: a later prompt needs the answer, not how it was found.
var checkedCalls = regexp.MustCompile(`(?s)<details>\n<summary>` + checkedAt + `.*?</details>\s*`)

// Clean drops our hidden markers and state from a comment before it goes into a prompt, and report links' secrets.
func Clean(s string) string {
	s = checkedCalls.ReplaceAllString(Redact(s), "")
	return text.Truncate(strings.TrimSpace(stateTag.ReplaceAllString(strings.NewReplacer(Mark, "", stickyMark, "").Replace(runTag.ReplaceAllString(s, "")), "")), 3000)
}

// MentionOf matches @handle for any of handles as a whole login (not @handle-other).
func MentionOf(handles ...string) *regexp.Regexp {
	for i, h := range handles {
		handles[i] = regexp.QuoteMeta(h)
	}
	// dots end a sentence, not a GitLab username: @bot. yes, @bot.ann no
	return regexp.MustCompile(`(?i)(^|[^\w.+-])@(` + strings.Join(handles, "|") + `)\.*([^\w.-]|$)`)
}

// Send sends req with c. A GET goes again, up to twice, on a network error, a 5xx or a rate limit (429, GitHub's 403
// with Retry-After) of at most 30 s: a forge's hiccup shouldn't fail a review that already paid for its model passes.
// A longer limit is returned as is, as are writes and GraphQL reads (POSTs): sent twice, a comment posts twice.
func Send(c *http.Client, req *http.Request) (*http.Response, error) {
	for try := 0; ; try++ {
		res, err := c.Do(req) //nolint:gosec // the forge clients' own API URLs
		if req.Method != http.MethodGet || try == 2 || err == nil && !retried(res) {
			return res, err
		}
		wait := time.Second << (2 * try) // 1 s, 4 s
		if err == nil {
			if s, e := strconv.Atoi(res.Header.Get("Retry-After")); e == nil {
				if wait = time.Duration(s) * time.Second; wait > 30*time.Second {
					return res, nil // the job's other calls would hit it too
				}
			}
			res.Body.Close()
		}
		// the path alone: a query could carry a token, so the error's URL is left out too
		var why any = err
		if ue := (*url.Error)(nil); errors.As(err, &ue) {
			why = ue.Err
		} else if err == nil {
			why = res.Status
		}
		log.Printf("forge: retrying GET %s%s in %s: %v", req.URL.Host, req.URL.Path, wait, why)
		select {
		case <-req.Context().Done(): // a stopped job doesn't wait out the forge
			return nil, req.Context().Err()
		case <-time.After(wait):
		}
	}
}

func retried(res *http.Response) bool {
	return res.StatusCode >= 500 || res.StatusCode == http.StatusTooManyRequests ||
		res.StatusCode == http.StatusForbidden && res.Header.Get("Retry-After") != ""
}
