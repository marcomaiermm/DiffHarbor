package forgejo

import (
	"cmp"
	"diffharbor/internal/diff"
	"diffharbor/internal/forge"
	"diffharbor/internal/knowledge"
	"diffharbor/internal/proc"
	"diffharbor/internal/report"
	"diffharbor/internal/review"
	"diffharbor/internal/ticket"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"maps"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
)

// pr is a pull request; the bot's token reaches every repo its user may write to.
type pr struct {
	e       *forge.Event
	repo    string // /repos/<owner>/<repo>
	n       int
	patches map[int]map[string]string // the diffs Others read, by PR, for Patches
	posted  map[string]int64
}

// Open needs no token per repo: Forgejo's is one bot user's. git clones from FORGEJO_URL, not the payload's
// clone_url: anyone with the shared webhook secret could point that, and the read token, at another host.
func (*Hub) Open(e *forge.Event) (forge.PR, error) {
	e.Repository.CloneURL = strings.TrimSuffix(APIURL, "/api/v1") + "/" + e.Repository.FullName + ".git"
	return &pr{e: e, repo: "/repos/" + e.Repository.FullName, n: e.PullRequest.Number}, nil
}

// escape makes a repo path safe in a URL, its slashes kept.
func escape(p string) string { return (&url.URL{Path: p}).EscapedPath() }

func (p *pr) Refresh() error {
	p.e.PullRequest.Body = "" // a cleared description is null, which keeps the old text
	var vis struct {
		Base struct {
			Repo struct{ Private, Internal bool }
		}
	}
	b, _, err := do("GET", fmt.Sprintf("%s/pulls/%d", p.repo, p.n), nil)
	if err == nil {
		err = json.Unmarshal(b, &p.e.PullRequest)
	}
	if err == nil {
		err = json.Unmarshal(b, &vis)
	}
	if err != nil {
		return err
	}
	p.e.PullRequest.Mergeable = nil // false while Forgejo still checks it
	r := &p.e.PullRequest.Base.Repo
	switch r.Visibility = "public"; {
	case vis.Base.Repo.Private:
		r.Visibility = "private"
	case vis.Base.Repo.Internal:
		r.Visibility = "internal"
	}
	return nil
}

func (p *pr) Status(sha, state, desc string) {
	if err := call("POST", p.repo+"/statuses/"+sha, map[string]string{"state": state, "context": "diffharbor", "description": desc}, nil); err != nil {
		log.Println("status:", err)
	}
}

func (p *pr) ReadToken() (string, error) { return cmp.Or(readToken, token), nil }

func (p *pr) File(ref string, names ...string) string {
	return forge.First(names, func(n string) (string, error) { return p.Read(ref, n) })
}

func (p *pr) Read(ref, name string) (string, error) {
	b, _, err := do("GET", p.repo+"/raw/"+escape(name)+"?ref="+url.QueryEscape(ref), nil)
	return string(b), err
}

type entry struct {
	Name, Path, Type, Target, Content, Encoding string
}

// contents lists a dir at ref, or reads a file (one entry).
func (p *pr) contents(ref, dir string) ([]entry, error) {
	b, _, err := do("GET", p.repo+"/contents/"+escape(dir)+"?ref="+url.QueryEscape(ref), nil)
	if err != nil || len(b) == 0 {
		return nil, err
	}
	if b[0] != '[' {
		var e entry
		return []entry{e}, json.Unmarshal(b, &e)
	}
	var es []entry
	return es, json.Unmarshal(b, &es)
}

// NestedRules lists each dir above files, at most 40 of them: a tree of the whole repo comes in pages.
func (p *pr) NestedRules(ref string, files []string) string {
	dirs := forge.RuleDirs(files)
	pick := map[string]string{}
	for _, d := range dirs[:min(len(dirs), 40)] {
		es, _ := p.contents(ref, d)
		for _, e := range es {
			if e.Type == "file" && (e.Name == "AGENTS.md" || e.Name == "CLAUDE.md" && pick[d] == "") {
				pick[d] = e.Path
			}
		}
	}
	return forge.Rules(pick, func(f string) string { return p.File(ref, f) })
}

// Skills copies the repo's skills to dst/repo. Forgejo has no owner-wide .github repo: no shared skills.
func (p *pr) Skills(ref string, dirs []string, dst string) {
	calls := 60 // API calls: bounds symlink loops and big skill folders
	for _, d := range dirs {
		if p.copy(ref, d, filepath.Join(dst, "repo"), &calls); proc.Exists(filepath.Join(dst, "repo")) {
			return
		}
	}
}

// copy copies the file or dir at path at ref to dst and follows symlinks that stay inside the repo.
func (p *pr) copy(ref, at, dst string, calls *int) {
	if *calls--; *calls < 0 {
		return
	}
	es, err := p.contents(ref, at)
	if err != nil || len(es) == 0 {
		return
	}
	if len(es) > 1 || es[0].Path != at { // a dir
		if os.MkdirAll(dst, 0o755) != nil {
			return
		}
		for _, x := range es {
			if (x.Type == "file" || x.Type == "dir" || x.Type == "symlink") && filepath.IsLocal(x.Name) && !strings.ContainsAny(x.Name, "/\\") {
				p.copy(ref, x.Path, filepath.Join(dst, x.Name), calls)
			}
		}
		return
	}
	switch f := es[0]; {
	case f.Type == "symlink": // inside the repo and not an ancestor (a loop); other loops end with the budget
		t := path.Join(path.Dir(at), f.Target)
		if !path.IsAbs(f.Target) && t != ".." && !strings.HasPrefix(t, "../") && t != "." && !strings.HasPrefix(at+"/", t+"/") {
			p.copy(ref, t, dst, calls)
		}
	case f.Type == "file" && f.Encoding == "base64":
		b, err := base64.StdEncoding.DecodeString(strings.ReplaceAll(f.Content, "\n", ""))
		if err == nil {
			err = os.MkdirAll(filepath.Dir(dst), 0o755)
		}
		if err == nil {
			err = os.WriteFile(dst, b, 0o644)
		}
		if err != nil {
			log.Println("skill", at+":", err)
		}
	}
}

func (p *pr) Issue(n int) (*ticket.Ticket, error) {
	var is struct {
		Title, Body, State string
		URL                string    `json:"html_url"`
		PR                 *struct{} `json:"pull_request"`
	}
	err := call("GET", fmt.Sprintf("%s/issues/%d", p.repo, n), nil, &is)
	if errors.Is(err, errNotFound) {
		return nil, nil
	}
	if err != nil || is.PR != nil {
		return nil, err
	}
	return ticket.Issue(is.Title, forge.Redact(is.Body), is.State, is.URL), nil
}

func (p *pr) OpenIssue(title, body string) (string, error) {
	var is struct {
		URL string `json:"html_url"`
	}
	err := call("POST", p.repo+"/issues", map[string]string{"title": title, "body": body}, &is)
	return is.URL, err
}

// Wiki reads the repo's wiki pages, the first 50: one call each. None when the wiki is off.
func (p *pr) Wiki() ([]knowledge.File, error) {
	var ps []struct {
		Title string `json:"title"`
		Sub   string `json:"sub_url"`
	}
	err := call("GET", p.repo+"/wiki/pages?limit=50", nil, &ps)
	if errors.Is(err, errNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var fs []knowledge.File
	for _, w := range ps {
		var page struct {
			Content string `json:"content_base64"`
			HTMLURL string `json:"html_url"`
		}
		if err := call("GET", p.repo+"/wiki/page/"+w.Sub, nil, &page); err != nil {
			return fs, err
		}
		b, err := base64.StdEncoding.DecodeString(page.Content)
		if err != nil {
			return fs, err
		}
		fs = append(fs, knowledge.File{ID: "wiki/" + w.Sub, Title: "wiki: " + w.Title, URL: page.HTMLURL, Text: string(b)})
	}
	return fs, nil
}

func (p *pr) Notes() ([]forge.Note, error) {
	cs, err := list[comment](fmt.Sprintf("%s/issues/%d/comments", p.repo, p.n))
	ns := make([]forge.Note, len(cs))
	for i, c := range cs {
		ns[i] = c.note()
	}
	return ns, err
}

func (p *pr) Note(id int64, body string) (int64, error) {
	b := map[string]string{"body": body}
	if id != 0 {
		return id, call("PATCH", fmt.Sprintf("%s/issues/comments/%d", p.repo, id), b, nil)
	}
	var c comment
	err := call("POST", fmt.Sprintf("%s/issues/%d/comments", p.repo, p.n), b, &c)
	if err == nil && c.ID == 0 { // id 0 would post a new comment where the caller means to edit this one
		err = errors.New("note: Forgejo's answer has no id")
	}
	return c.ID, err
}

// Threads are our findings' threads. Before Forgejo 18 the API can't resolve one: our "Addressed in" reply counts as
// resolved, as resolving on the page does.
func (p *pr) Threads() ([]forge.Thread, error) {
	cs, err := conversations(p.repo, p.n)
	if err != nil {
		return nil, err
	}
	var ts []forge.Thread
	for _, c := range cs {
		first := c.comments[0]
		if !ours(first.User.Login) || !strings.Contains(first.Body, forge.Mark) {
			continue
		}
		var rs []forge.Note
		for _, r := range c.comments[1:] {
			rs = append(rs, r.note())
		}
		ts = append(ts, forge.Thread{
			ID: c.id(), Comment: first.ID, Resolved: resolved(first, rs), Path: c.path, Line: c.line,
			Original: c.line, Body: first.Body, Replies: forge.Answers(rs), Notes: rs, Addressed: forge.Addressed(rs),
		})
	}
	return ts, nil
}

// resolved reports whether a thread is resolved. Resolving on the page always counts: Reopen reopens it there first or
// leaves it alone, so no "Back in" follows it. Otherwise our answers stand for it, an older Forgejo can't resolve one:
// "Addressed in" and chat's resolving answer resolve it, "Back in" reopens it, anyone else's reply leaves it as it was.
func resolved(first comment, rs []forge.Note) bool {
	if first.Resolver != nil {
		return true
	}
	r := false
	for i, n := range rs {
		switch {
		case !n.Ours:
		case strings.HasPrefix(n.Body, backIn): // first: the finding it quotes may hold the marker
			r = false
		case forge.Addressed(rs[i:i+1]) || strings.Contains(n.Body, forge.ThreadResolved):
			r = true
		}
	}
	return r
}

// backIn starts forge.BackIn's answer.
const backIn = "🔁 Back in "

// Voted reads the reactions of each of our finding comments, but of an addressed one: that outcome is set.
func (p *pr) Voted() ([]forge.Thread, error) {
	ts, err := p.Threads()
	for i, t := range ts {
		if t.Addressed {
			continue
		}
		rs, err := list[struct {
			Content string `json:"content"`
			User    struct {
				Login string `json:"login"`
			} `json:"user"`
		}](fmt.Sprintf("%s/issues/comments/%d/reactions", p.repo, t.Comment))
		if err != nil {
			return nil, err
		}
		for _, r := range rs {
			switch r.Content {
			case "+1":
				ts[i].Up = append(ts[i].Up, r.User.Login)
			case "-1":
				ts[i].Down = append(ts[i].Down, r.User.Login)
			}
		}
	}
	return ts, err
}

// reply answers in the thread id: a comment of the thread's review on its line.
func (p *pr) reply(id, body string) error {
	parts := strings.SplitN(id, ":", 3)
	if len(parts) != 3 {
		return fmt.Errorf("thread %q: not review:line:path", id)
	}
	line, _ := strconv.Atoi(parts[1])
	at := map[string]any{"path": parts[2], "new_position": line, "body": body}
	if line < 0 {
		at = map[string]any{"path": parts[2], "old_position": -line, "body": body}
	}
	return call("POST", fmt.Sprintf("%s/pulls/%d/reviews/%s/comments", p.repo, p.n, parts[0]), at, nil)
}

// Configure: Forgejo posts the same for every repo.
func (*pr) Configure(review.Settings) {}

// Publish has nothing to send: Resolve answers at once.
func (*pr) Publish() {}

// mark resolves the thread of comment id on the page, or with "unresolve" reopens it. Forgejo before 18 has no API
// for it and answers errNotFound: there our answers alone stand for it in Threads.
func (p *pr) mark(id int64, action string) error {
	return call("POST", fmt.Sprintf("%s/pulls/comments/%d/%s", p.repo, id, action), nil, nil)
}

// Resolve answers the thread, which resolves it for Threads, and resolves it on the page where Forgejo can.
func (p *pr) Resolve(t forge.Thread, sha string) {
	if err := p.reply(t.ID, forge.AddressedIn(sha)); err != nil {
		log.Println("resolve:", err)
		return
	}
	if err := p.mark(t.Comment, "resolve"); err != nil && !errors.Is(err, errNotFound) {
		log.Println("resolve:", err)
	}
}

// Reopen answers the thread with the finding a commit brought back, which reopens it for Threads. One resolved on the
// page it reopens there first; where Forgejo can't, it refuses, and the finding is posted anew. A failed answer
// resolves it again: the finding is posted anew, the thread stays as it was.
func (p *pr) Reopen(t forge.Thread, sha string, c forge.Finding) error {
	review, _, _ := strings.Cut(t.ID, ":")
	var cs []comment
	if err := call("GET", fmt.Sprintf("%s/pulls/%d/reviews/%s/comments", p.repo, p.n, review), nil, &cs); err != nil {
		return err
	}
	reopened := false
	for _, x := range cs {
		if x.ID == t.Comment && x.Resolver != nil {
			if err := p.mark(t.Comment, "unresolve"); err != nil {
				return fmt.Errorf("thread %s: resolved on the page, reopening it: %w", t.ID, err)
			}
			reopened = true
		}
	}
	err := p.reply(t.ID, forge.BackIn(sha, c, func(c forge.Finding) string { return forge.Format(c, "") }))
	if err != nil && reopened {
		if e := p.mark(t.Comment, "resolve"); e != nil {
			log.Println("reopen: resolving again:", e)
		}
	}
	return err
}

// Post sends one review: findings on diff lines inline, the rest in its body. Forgejo has no suggestion ranges: a
// fix shows as code.
func (p *pr) Post(sha string, r review.Result, threads []forge.Thread, raw, footer string) (int, error) {
	p.posted = nil
	all, rest, folded := forge.Split(r, threads, diff.NewLines(raw))
	// a thread is a review's comments on one line: a second finding there would read as the first's reply
	var inline []forge.Finding
	on := map[string]bool{}
	for _, c := range all {
		if k := fmt.Sprintf("%d:%s", c.Line, c.Path); on[k] {
			rest = append(rest, c)
		} else {
			on[k] = true
			inline = append(inline, c)
		}
	}
	cs := make([]map[string]any, 0, len(inline))
	for _, c := range inline {
		cs = append(cs, map[string]any{"path": c.Path, "new_position": c.Line, "body": forge.Format(c, "") + forge.Seal(c)})
	}
	var rev struct{ ID int64 }
	err := call("POST", fmt.Sprintf("%s/pulls/%d/reviews", p.repo, p.n), map[string]any{
		"commit_id": sha, "event": "COMMENT", "body": forge.Summary(inline, rest, folded, footer), "comments": cs,
	}, &rev)
	if err != nil {
		return 0, err
	}
	p.readBack(rev.ID, inline)
	return len(inline) + len(rest), nil
}

// readBack keeps the comment id of each finding the review posted, by file and line: they only link the report.
func (p *pr) readBack(review int64, fs []forge.Finding) {
	if review == 0 || len(fs) == 0 {
		return
	}
	var got []comment
	if err := call("GET", fmt.Sprintf("%s/pulls/%d/reviews/%d/comments", p.repo, p.n, review), nil, &got); err != nil {
		log.Println(p.e.Key(), "review comments:", err)
		return
	}
	p.posted = map[string]int64{}
	for _, f := range fs {
		for i, g := range got {
			if g.Path == f.Path && g.Position == f.Line {
				p.posted[report.ThreadKey(f.Comment)] = g.ID
				got = slices.Delete(got, i, i+1)
				break
			}
		}
	}
}

// Posted is the comment ids Post read back.
func (p *pr) Posted() map[string]int64 { return p.posted }

// Summaries are the PR's reviews as its timeline has them: a review's text is a comment there, which the page shows
// and Revise edits like any other. The reviews API keeps the text as first sent and has no way to change it.
func (p *pr) Summaries() ([]forge.Note, error) {
	var ns []forge.Note
	for page := 1; page <= 30; page++ { // to the first empty page: a short one needn't be the last
		cs, err := list[comment](fmt.Sprintf("%s/issues/%d/timeline?limit=50&page=%d", p.repo, p.n, page))
		if err != nil || len(cs) == 0 {
			return ns, err
		}
		for _, c := range cs {
			if c.Type == "review" {
				ns = append(ns, c.note())
			}
		}
	}
	return ns, nil
}

func (p *pr) Revise(id int64, body string) error {
	_, err := p.Note(id, body)
	return err
}

// thread is the conversation of the event's review comment.
func (p *pr) thread() (conversation, error) {
	cs, err := conversations(p.repo, p.n)
	for _, c := range cs {
		if c.id() == p.e.Comment.Discussion {
			return c, nil
		}
	}
	return conversation{}, cmp.Or(err, fmt.Errorf("thread %s: gone", p.e.Comment.Discussion))
}

func (p *pr) Discussion() (forge.Discussion, error) {
	var d forge.Discussion
	t, err := p.thread()
	if err != nil {
		return d, err
	}
	first := t.comments[0]
	for _, c := range t.comments {
		d.Notes = append(d.Notes, c.note())
	}
	d.Ours = ours(first.User.Login) && strings.Contains(first.Body, forge.Mark)
	d.Resolved = resolved(first, d.Notes[1:])
	d.About = fmt.Sprintf("## `%s`\n\n```diff\n%s\n```\n\n", t.path, first.DiffHunk)
	return d, nil
}

func (p *pr) Reply(body string) error {
	if p.e.Kind == "issue_comment" || p.e.Comment.Discussion == "" {
		return call("POST", fmt.Sprintf("%s/issues/%d/comments", p.repo, p.n), map[string]string{"body": body}, nil)
	}
	return p.reply(p.e.Comment.Discussion, body)
}

// ResolveDiscussion resolves the thread on the page. Before Forgejo 18 it can't: chat's answer ending in
// forge.ThreadResolved resolves it for Threads.
func (p *pr) ResolveDiscussion() error {
	t, err := p.thread()
	if err != nil {
		return err
	}
	if err := p.mark(t.comments[0].ID, "resolve"); err != nil && !errors.Is(err, errNotFound) {
		return err
	}
	return nil
}

func (p *pr) React() {
	if err := call("POST", fmt.Sprintf("%s/issues/comments/%d/reactions", p.repo, p.e.Comment.ID), map[string]string{"content": "eyes"}, nil); err != nil {
		log.Println(p.e.Key(), "reaction:", err)
	}
}

func (p *pr) CanWrite(login string) (bool, error) {
	perm, err := permission(p.repo, login)
	return perm == "owner" || perm == "admin" || perm == "write", err
}

// Others reads each PR's diff for its files, Forgejo's list has none; Patches reuses them. The list comes from the
// issues API: the pulls list touches git for every PR and took minutes on a busy host, the issues one reads the
// database only. fetches diffs at a time keep a slow host's 2-4 s each from adding up.
func (p *pr) Others() ([]report.Other, error) {
	var ps []struct {
		Number  int    `json:"number"`
		Title   string `json:"title"`
		HTMLURL string `json:"html_url"`
		User    struct {
			Login string `json:"login"`
		} `json:"user"`
		PR struct {
			Draft bool `json:"draft"`
		} `json:"pull_request"`
	}
	if err := call("GET", p.repo+"/issues?type=pulls&state=open&sort=recentupdate&limit=50", nil, &ps); err != nil {
		return nil, err
	}
	fs, errs := make([]map[string]string, len(ps)), make([]error, len(ps))
	var wg sync.WaitGroup
	slots := make(chan struct{}, fetches)
	for i, o := range ps {
		if o.Number != p.n {
			wg.Go(func() {
				slots <- struct{}{}
				defer func() { <-slots }()
				fs[i], errs[i] = p.diffs(o.Number)
			})
		}
	}
	wg.Wait()
	if i := slices.IndexFunc(errs, func(e error) bool { return e != nil }); i >= 0 {
		return nil, errs[i]
	}
	p.patches = map[int]map[string]string{}
	var out []report.Other
	for i, o := range ps {
		if o.Number == p.n {
			continue
		}
		p.patches[o.Number] = fs[i]
		out = append(out, report.Other{Number: o.Number, Title: o.Title, URL: o.HTMLURL, Author: o.User.Login, Draft: o.PR.Draft, Files: slices.Sorted(maps.Keys(fs[i]))})
	}
	return out, nil
}

func (p *pr) Patches(n int) (map[string]string, error) {
	if ps, ok := p.patches[n]; ok {
		return ps, nil
	}
	return p.diffs(n)
}

// diffs is PR n's diff by file, hunks only as GitHub's files API has them: none for a binary file.
func (p *pr) diffs(n int) (map[string]string, error) {
	b, _, err := do("GET", fmt.Sprintf("%s/pulls/%d.diff", p.repo, n), nil)
	if err != nil {
		return nil, err
	}
	ps := map[string]string{}
	diff.EachFile(string(b), func(path, f string) {
		if i := strings.Index(f, "\n@@"); i >= 0 {
			ps[path] = f[i+1:]
		} else {
			ps[path] = ""
		}
	})
	return ps, nil
}

func (p *pr) Links() report.Forge {
	pr := p.e.PullRequest
	web, _, _ := strings.Cut(pr.HTMLURL, "/pulls/")
	return report.Forge{
		Name: "Forgejo", Ref: "#", Blob: web + "/src/commit/" + pr.Head.SHA + "/", Thread: pr.HTMLURL + "#issuecomment-",
		Commit: web + "/commit/", PRCommit: pr.HTMLURL + "/commits/", Search: web + "/search?q=",
	}
}

// conclusions maps a commit status onto a check's conclusion; pending is no conclusion.
var conclusions = map[string]string{"success": "success", "failure": "failure", "error": "failure", "warning": "neutral"}

// Checks are sha's commit statuses, the latest of each context: Forgejo Actions' jobs post theirs as
// "<workflow> / <job> (<event>)".
func (p *pr) Checks(sha string) ([]report.Check, error) {
	var s struct {
		Statuses []struct {
			Context string `json:"context"`
			Status  string `json:"status"`
			URL     string `json:"target_url"`
		} `json:"statuses"`
	}
	if err := call("GET", fmt.Sprintf("%s/commits/%s/status", p.repo, url.PathEscape(sha)), nil, &s); err != nil {
		return nil, err
	}
	var cs []report.Check
	for _, st := range s.Statuses {
		if st.Context == "diffharbor" {
			continue
		}
		c := report.Check{Name: st.Context, Status: "pending", URL: st.URL}
		if w, job, ok := strings.Cut(st.Context, " / "); ok {
			c.Workflow, c.Name = w, job
		}
		if con, ok := conclusions[st.Status]; ok {
			c.Status, c.Conclusion = "completed", con
		}
		cs = append(cs, c)
	}
	return cs, nil
}

// userRepo is the teams API's answer for a user's repo: 405, "repo is not owned by an organization".
func userRepo(err error) bool {
	var ae *apiError
	return errors.As(err, &ae) && ae.status == http.StatusMethodNotAllowed
}

// Members are the repo's collaborators, its owner when that is a user, and the members of its teams; ours left out.
func (p *pr) Members() ([]string, error) {
	type user struct {
		Login string `json:"login"`
	}
	us, err := all[user](p.repo + "/collaborators?")
	if err != nil {
		return nil, err
	}
	teams, err := list[struct {
		ID int64 `json:"id"`
	}](p.repo + "/teams")
	switch {
	case userRepo(err): // no teams; the owner has access
		owner, _, _ := strings.Cut(p.e.Repository.FullName, "/")
		us = append(us, user{owner})
	case err != nil:
		return nil, err
	}
	for _, t := range teams {
		ms, err := all[user](fmt.Sprintf("/teams/%d/members?", t.ID))
		if errors.Is(err, forge.ErrDenied) || errors.Is(err, errNotFound) { // read:organization, or the bot isn't in the org
			continue
		}
		if err != nil {
			return nil, err
		}
		us = append(us, ms...)
	}
	var ls []string
	for _, u := range us {
		if !ours(u.Login) {
			ls = append(ls, u.Login)
		}
	}
	slices.Sort(ls)
	return slices.Compact(ls), nil
}
