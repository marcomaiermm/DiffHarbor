package forgejo

import (
	"crypto/hmac"
	"crypto/sha256"
	"diffharbor/internal/forge"
	"diffharbor/internal/report"
	"diffharbor/internal/review"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"path"
	"reflect"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func serve(t *testing.T, h http.HandlerFunc) {
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	APIURL, Bot = srv.URL, "dhbot"
}

func signed(body string) http.Header {
	m := hmac.New(sha256.New, []byte("s"))
	m.Write([]byte(body))
	return http.Header{"X-Forgejo-Signature": {hex.EncodeToString(m.Sum(nil))}}
}

// the payloads as Forgejo 17 sends them, cut to what Parse reads
const (
	repo   = `"repository":{"id":1,"full_name":"owner/demo","clone_url":"http://fj/owner/demo.git","default_branch":"main","private":true}`
	pull   = `"pull_request":{"number":3,"title":"Add a","draft":false,"state":"open","mergeable":false,"html_url":"http://fj/owner/demo/pulls/3","user":{"login":"dev"},"head":{"sha":"abc","ref":"feat","repo":{"id":1}},"base":{"sha":"def","ref":"main"}}`
	thread = `[{"id":5,"user":{"login":"dhbot"},"path":"a.go","position":8,"body":"finding <!-- diffharbor -->","pull_request_review_id":9},
{"id":7,"user":{"login":"dev"},"path":"a.go","position":8,"body":"why?","pull_request_review_id":9},
{"id":6,"user":{"login":"dhbot"},"path":"b.go","position":2,"body":"other <!-- diffharbor -->","pull_request_review_id":9}]`
)

// Read tells a file that isn't there (404) from one the forge didn't give; an empty one is there.
func TestRead(t *testing.T) {
	status := 0
	serve(t, func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(status) })
	p := &pr{repo: "/repos/o/r"}
	for _, status = range []int{200, 404, 401, 403, 501} {
		if _, err := p.Read("base", "review.yaml"); (err == nil) != (status == 200) || errors.Is(err, fs.ErrNotExist) != (status == 404) {
			t.Errorf("%d: %v", status, err)
		}
	}
}

func TestParse(t *testing.T) {
	permission := http.StatusOK
	serve(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/repos/owner/demo/issues/comments/4":
			fmt.Fprint(w, `{"id":4}`)
		case "/repos/owner/demo/issues/comments/7": // a review comment: Forgejo answers 204
			w.WriteHeader(http.StatusNoContent)
		case "/repos/owner/demo/pulls/3/reviews":
			fmt.Fprint(w, `[{"id":9,"comments_count":3},{"id":10,"comments_count":0}]`)
		case "/repos/owner/demo/pulls/3/reviews/9/comments":
			fmt.Fprint(w, thread)
		case "/repos/owner/demo/collaborators/dev/permission":
			w.WriteHeader(permission)
			fmt.Fprint(w, `{"permission":"admin"}`)
		case "/repos/owner/demo/teams": // a user's repo
			w.WriteHeader(http.StatusMethodNotAllowed)
		case "/repos/owner/demo/assignees":
			fmt.Fprint(w, `[{"login":"owner"},{"login":"dev"}]`)
		default:
			t.Errorf("unexpected %s", r.URL)
			http.NotFound(w, r)
		}
	})
	h := &Hub{"s"}
	parse := func(event, body string) *forge.Event {
		t.Helper()
		hd := signed(body)
		hd.Set("X-Forgejo-Event", event)
		e, err := h.Parse(hd, []byte(body))
		if err != nil {
			t.Fatalf("%s: %v", body, err)
		}
		return e
	}
	if _, err := h.Parse(http.Header{"X-Forgejo-Signature": {"00"}}, []byte(`{}`)); !errors.Is(err, forge.ErrSignature) {
		t.Fatal("signature not checked")
	}

	e := parse("pull_request", `{"action":"synchronized",`+pull+`,`+repo+`}`)
	if e.Kind != "pull_request" || e.Action != "synchronize" || e.Key() != "forgejo/owner/demo#3" || e.PullRequest.Head.SHA != "abc" ||
		e.PullRequest.Mergeable != nil || !e.Private() || e.PullRequest.Head.Repo.ID != 1 {
		t.Fatalf("push: %+v", e)
	}
	if e := parse("pull_request", `{"action":"edited","changes":{"title":{"from":"WIP: Add a"}},`+pull+`,`+repo+`}`); e.Action != "ready_for_review" {
		t.Errorf("WIP dropped: %q", e.Action)
	}
	if e := parse("pull_request", `{"action":"edited","changes":{"title":{"from":"Add"}},`+pull+`,`+repo+`}`); e != nil {
		t.Errorf("a title edit: %+v", e)
	}
	if e := parse("pull_request", `{"action":"edited","changes":{"ref":{"from":"dev"}},`+pull+`,`+repo+`}`); e.Action != "edited" || e.Changes.Base.Ref.From != "dev" {
		t.Errorf("retargeted: %+v", e)
	}

	comment := func(id int, body string) string {
		return fmt.Sprintf(`{"action":"created","is_pull":true,"issue":{"number":3,"pull_request":{}},"comment":{"id":%d,"body":%q,"user":{"login":"dev"}},%s,"sender":{"login":"dev"}}`, id, body, repo) // no pull_request: Forgejo's has none
	}
	if e := parse("issue_comment", comment(4, "@dhbot review")); e.Kind != "issue_comment" || e.Comment.AuthorAssociation != "MEMBER" || e.Issue.PullRequest == nil {
		t.Errorf("mention: %+v", e.Comment)
	}
	// a reply in our thread, no mention: a review comment on the thread's first
	e = parse("issue_comment", comment(7, "why?"))
	if e.Kind != "pull_request_review_comment" || e.Comment.InReplyTo != 5 || e.Comment.Path != "a.go" || e.Comment.Discussion != "9:8:a.go" {
		t.Errorf("reply: %s %+v", e.Kind, e.Comment)
	}
	if e.PullRequest.Number != 3 {
		t.Errorf("reply's PR: %d", e.PullRequest.Number)
	}
	// a bot that writes only, not admin: Forgejo hides the level, the assignees say who writes
	permission = http.StatusForbidden
	if e := parse("issue_comment", comment(4, "@dhbot review")); e.Comment.AuthorAssociation != "COLLABORATOR" {
		t.Errorf("fallback: %q", e.Comment.AuthorAssociation)
	}
	bot := strings.Replace(comment(4, "@dhbot review"), `"user":{"login":"dev"}`, `"user":{"login":"renovate","is_bot":true}`, 1)
	if e := parse("issue_comment", bot); e.Comment.User.Type != "Bot" {
		t.Errorf("another bot: %+v", e.Comment.User)
	}
	if e := parse("pull_request_comment", `{"action":"reviewed",`+pull+`,`+repo+`}`); e != nil {
		t.Errorf("a review's own event: %+v", e)
	}
}

func TestThreads(t *testing.T) {
	serve(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/repos/owner/demo/pulls/3/reviews":
			fmt.Fprint(w, `[{"id":9,"comments_count":4}]`)
		case "/repos/owner/demo/pulls/3/reviews/9/comments":
			fmt.Fprint(w, strings.Replace(thread, `]`, `,{"id":8,"user":{"login":"dhbot"},"path":"b.go","position":2,"body":"✅ Addressed in `+"`abcdef1`"+`\n\n<!-- diffharbor -->","pull_request_review_id":9}]`, 1))
		default:
			http.NotFound(w, r)
		}
	})
	e := &forge.Event{Forge: "forgejo"}
	e.Repository.FullName, e.PullRequest.Number = "owner/demo", 3
	p, _ := (&Hub{}).Open(e)
	ts, err := p.Threads()
	if err != nil || len(ts) != 2 {
		t.Fatalf("%+v %v", ts, err)
	}
	if a := ts[0]; a.ID != "9:8:a.go" || a.Comment != 5 || a.Resolved || len(a.Notes) != 1 || a.Notes[0].Login != "dev" {
		t.Errorf("open: %+v", a)
	}
	if b := ts[1]; !b.Resolved || !b.Addressed { // the API can't resolve: our answer counts
		t.Errorf("addressed: %+v", b)
	}
}

func TestPost(t *testing.T) {
	var sent map[string]any
	var replies []string
	serve(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.Method + " " + r.URL.Path {
		case "POST /repos/owner/demo/pulls/3/reviews":
			_ = json.NewDecoder(r.Body).Decode(&sent)
			fmt.Fprint(w, `{"id":11}`)
		case "GET /repos/owner/demo/pulls/3/reviews/11/comments":
			fmt.Fprint(w, `[{"id":21,"path":"a.go","position":2}]`)
		case "POST /repos/owner/demo/pulls/3/reviews/9/comments":
			b, _ := io.ReadAll(r.Body)
			replies = append(replies, string(b))
		case "POST /repos/owner/demo/pulls/comments/31/resolve":
		default:
			t.Errorf("unexpected %s %s", r.Method, r.URL)
		}
	})
	e := &forge.Event{Forge: "forgejo"}
	e.Repository.FullName, e.PullRequest.Number = "owner/demo", 3
	p, _ := (&Hub{}).Open(e)
	raw := "diff --git a/a.go b/a.go\n--- a/a.go\n+++ b/a.go\n@@ -1,1 +1,2 @@\n x\n+y\n"
	c := review.Comment{Path: "a.go", Line: 2, Severity: "major", Title: "bug", Body: "it breaks"}
	same := review.Comment{Path: "a.go", Line: 2, Severity: "minor", Title: "other", Body: "also"} // one thread a line: in the body
	n, err := p.Post("abc", review.Result{Comments: []review.Comment{c, same}}, nil, raw, "")
	if err != nil || n != 2 {
		t.Fatalf("%d %v", n, err)
	}
	cs, _ := sent["comments"].([]any)
	if sent["commit_id"] != "abc" || sent["event"] != "COMMENT" || len(cs) != 1 || !strings.Contains(sent["body"].(string), "other") {
		t.Fatalf("review: %+v", sent)
	}
	if at := cs[0].(map[string]any); at["path"] != "a.go" || at["new_position"] != 2.0 || !strings.HasSuffix(at["body"].(string), forge.Mark) {
		t.Errorf("comment: %+v", at)
	}
	if id := p.Posted()[report.ThreadKey(c)]; id != 21 {
		t.Errorf("read back: %d", id)
	}
	p.Resolve(forge.Thread{ID: "9:8:dir/a:b.go", Comment: 31}, "abcdef1234")
	if len(replies) != 1 || !strings.Contains(replies[0], `"path":"dir/a:b.go"`) || !strings.Contains(replies[0], `"new_position":8`) {
		t.Errorf("resolve: %v", replies)
	}
}

func TestDiffs(t *testing.T) {
	serve(t, func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprint(w, "diff --git a/a.go b/a.go\nindex 1..2 100644\n--- a/a.go\n+++ b/a.go\n@@ -1 +1 @@\n-x\n+y\n"+
			"diff --git a/p.png b/p.png\nnew file mode 100644\nBinary files /dev/null and b/p.png differ\n")
	})
	p := &pr{repo: "/repos/owner/demo"}
	ps, err := p.diffs(4)
	if err != nil || ps["a.go"] != "@@ -1 +1 @@\n-x\n+y\n" {
		t.Fatalf("%q %v", ps, err)
	}
}

func TestMembers(t *testing.T) {
	serve(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/repos/owner/demo/collaborators":
			fmt.Fprint(w, `[{"login":"dev"},{"login":"dhbot"}]`)
		case "/repos/owner/demo/teams": // a user's repo
			w.WriteHeader(http.StatusMethodNotAllowed)
		default:
			http.NotFound(w, r)
		}
	})
	e := &forge.Event{}
	e.Repository.FullName = "owner/demo"
	p := &pr{e: e, repo: "/repos/owner/demo"}
	ms, err := p.Members()
	if err != nil || !slices.Equal(ms, []string{"dev", "owner"}) {
		t.Fatalf("%v %v", ms, err)
	}
}

// Denied the exact level (the bot isn't a repo admin), only the owner counts, and on a user's repo its assignees:
// an org's include read-only teams. The assignees API ignores page and limit.
func TestPermission(t *testing.T) {
	org := false
	serve(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/repos/acme/app/collaborators/admin/permission":
			fmt.Fprint(w, `{"permission":"admin"}`)
		case "/repos/acme/app/collaborators/dev/permission", "/repos/acme/app/collaborators/acme/permission":
			w.WriteHeader(http.StatusForbidden)
		case "/repos/acme/app/teams": // 405 on a user's repo, the teams on an org's
			if !org {
				w.WriteHeader(http.StatusMethodNotAllowed)
				return
			}
			fmt.Fprint(w, `[]`)
		case "/repos/acme/app/assignees":
			if r.URL.RawQuery != "" {
				t.Errorf("paged: %s", r.URL)
			}
			fmt.Fprint(w, `[{"login":"dev"}]`)
		default:
			t.Errorf("unexpected %s", r.URL)
		}
	})
	for _, c := range []struct {
		login, want string
		org         bool
	}{{"admin", "admin", false}, {"acme", "owner", true}, {"dev", "write", false}, {"dev", "", true}} {
		org = c.org
		if got, err := permission("/repos/acme/app", c.login); err != nil || got != c.want {
			t.Errorf("%s (org %v): %q %v", c.login, c.org, got, err)
		}
	}
}

// Our answers stand for resolving: "Addressed in" and chat's resolving answer resolve, "Back in" reopens, a reply
// after them changes nothing.
func TestResolved(t *testing.T) {
	ours := func(body string) forge.Note { return forge.Note{Ours: true, Body: body} }
	thanks := forge.Note{Login: "dev", Body: "thanks"}
	addressed := ours(forge.AddressedIn("abcdef1234"))
	back := ours(forge.BackIn("abcdef1234", forge.Finding{}, func(forge.Finding) string { return "" }))
	person := comment{Resolver: &struct {
		Login string `json:"login"`
	}{"dev"}}
	for name, c := range map[string]struct {
		first comment
		rs    []forge.Note
		want  bool
	}{
		"open":              {comment{}, []forge.Note{thanks}, false},
		"addressed":         {comment{}, []forge.Note{addressed}, true},
		"thanks after":      {comment{}, []forge.Note{addressed, thanks}, true},
		"back in":           {comment{}, []forge.Note{addressed, back}, false},
		"chat resolved":     {comment{}, []forge.Note{thanks, ours("yes, fixed\n\n" + forge.ThreadResolved)}, true},
		"person resolved":   {person, []forge.Note{thanks}, true},
		"person after back": {person, []forge.Note{back}, true}, // Reopen refuses a person's: this resolve came after
		"back quoting it":   {comment{}, []forge.Note{addressed, ours(back.Body + forge.ThreadResolved)}, false},
		"not ours":          {comment{}, []forge.Note{{Body: addressed.Body}}, false},
	} {
		if got := resolved(c.first, c.rs); got != c.want {
			t.Errorf("%s: %v", name, got)
		}
	}
}

// Lists the API doesn't page come whole on every page: Notes reads them once.
func TestNotesUnpaged(t *testing.T) {
	var cs []string
	for i := range 60 {
		cs = append(cs, fmt.Sprintf(`{"id":%d,"body":"c","user":{"login":"dev"}}`, i+1))
	}
	serve(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.RawQuery != "" {
			t.Errorf("paged: %s", r.URL)
		}
		fmt.Fprint(w, "["+strings.Join(cs, ",")+"]")
	})
	p := &pr{repo: "/repos/owner/demo", n: 3}
	if ns, err := p.Notes(); err != nil || len(ns) != 60 {
		t.Fatalf("%d %v", len(ns), err)
	}
}

// The bot's login in another case is still ours: an admin renamed dhbot to DHBot while we ran, and its walkthrough
// must not count as a stranger's (a new one each push, every review full).
func TestNotesOursIgnoresCase(t *testing.T) {
	serve(t, func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `[{"id":1,"body":"w","user":{"login":"DHBot"}},{"id":2,"body":"c","user":{"login":"dev"}}]`)
	})
	p := &pr{repo: "/repos/owner/demo", n: 3}
	ns, err := p.Notes()
	if err != nil || len(ns) != 2 || !ns[0].Ours || ns[1].Ours {
		t.Fatalf("%+v %v", ns, err)
	}
}

// A thread on the old side keys on its old line, negative, and is answered there.
func TestOldSide(t *testing.T) {
	var reply map[string]any
	serve(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.Method + " " + r.URL.Path {
		case "GET /repos/owner/demo/pulls/3/reviews":
			fmt.Fprint(w, `[{"id":9,"comments_count":2}]`)
		case "GET /repos/owner/demo/pulls/3/reviews/9/comments":
			fmt.Fprint(w, `[{"id":1,"path":"a.go","position":0,"original_position":4},{"id":2,"path":"a.go","position":0,"original_position":9}]`)
		case "POST /repos/owner/demo/pulls/3/reviews/9/comments":
			_ = json.NewDecoder(r.Body).Decode(&reply)
		default:
			t.Errorf("unexpected %s %s", r.Method, r.URL)
		}
	})
	ts, err := conversations("/repos/owner/demo", 3)
	if err != nil || len(ts) != 2 || ts[0].id() != "9:-4:a.go" {
		t.Fatalf("%+v %v", ts, err)
	}
	p := &pr{repo: "/repos/owner/demo", n: 3}
	if err := p.reply(ts[0].id(), "x"); err != nil || reply["old_position"] != 4.0 || reply["new_position"] != nil {
		t.Errorf("%v %v", reply, err)
	}
}

// git clones from FORGEJO_URL whatever clone_url a payload names: the shared webhook secret mustn't send the read
// token elsewhere.
func TestOpenCloneURL(t *testing.T) {
	APIURL = "https://fj.example/api/v1"
	e := &forge.Event{}
	e.Repository.FullName, e.Repository.CloneURL = "owner/demo", "https://evil.example/x.git"
	if _, err := (&Hub{}).Open(e); err != nil || e.Repository.CloneURL != "https://fj.example/owner/demo.git" {
		t.Fatalf("%q %v", e.Repository.CloneURL, err)
	}
}

// Forgejo 18 resolves and reopens on the page; before it the resolve route is a 404 and the answers stand for it.
func TestResolveOnPage(t *testing.T) {
	var calls []string
	modern, replyFails := true, false
	serve(t, func(w http.ResponseWriter, r *http.Request) {
		call := r.Method + " " + r.URL.Path
		switch call {
		case "GET /repos/owner/demo/pulls/3/reviews/9/comments":
			fmt.Fprint(w, `[{"id":21,"path":"a.go","position":8,"resolver":{"login":"dev"}},{"id":22,"path":"b.go","position":8}]`)
		case "POST /repos/owner/demo/pulls/3/reviews/9/comments":
			if replyFails {
				http.Error(w, "down", http.StatusBadGateway)
			}
		case "POST /repos/owner/demo/pulls/comments/21/resolve", "POST /repos/owner/demo/pulls/comments/21/unresolve":
			if !modern {
				http.NotFound(w, r)
				return
			}
		default:
			t.Errorf("unexpected %s", call)
		}
		calls = append(calls, call)
	})
	e := &forge.Event{Forge: "forgejo"}
	e.Repository.FullName, e.PullRequest.Number = "owner/demo", 3
	p, _ := (&Hub{}).Open(e)
	reply, resolve, unresolve := "POST /repos/owner/demo/pulls/3/reviews/9/comments", "POST /repos/owner/demo/pulls/comments/21/resolve",
		"POST /repos/owner/demo/pulls/comments/21/unresolve"
	get := "GET /repos/owner/demo/pulls/3/reviews/9/comments"
	run := func(name string, f func(), want ...string) {
		t.Helper()
		calls = nil
		f()
		if !slices.Equal(calls, want) {
			t.Errorf("%s: %q", name, calls)
		}
	}
	a := forge.Thread{ID: "9:8:a.go", Comment: 21}
	run("resolve", func() { p.Resolve(a, "abcdef1234") }, reply, resolve)
	run("reopen resolved", func() {
		if err := p.Reopen(a, "abcdef1234", forge.Finding{}); err != nil {
			t.Error(err)
		}
	}, get, unresolve, reply)
	run("reopen ours", func() {
		if err := p.Reopen(forge.Thread{ID: "9:8:b.go", Comment: 22}, "abcdef1234", forge.Finding{}); err != nil {
			t.Error(err)
		}
	}, get, reply)
	replyFails = true
	run("resolve, answer failed", func() { p.Resolve(a, "abcdef1234") }, reply)
	run("reopen resolved, answer failed", func() {
		if err := p.Reopen(a, "abcdef1234", forge.Finding{}); err == nil {
			t.Error("no error")
		}
	}, get, unresolve, reply, resolve) // resolved again: the finding is posted anew
	replyFails = false
	modern = false
	run("resolve, old", func() { p.Resolve(a, "abcdef1234") }, reply)
	run("reopen resolved, old", func() {
		if err := p.Reopen(a, "abc", forge.Finding{}); err == nil {
			t.Error("reopened what the page keeps resolved")
		}
	}, get)
}

// A review's text is the timeline's comment of type review, edited as a comment; the timeline is read to its first
// empty page, a short one isn't the last.
func TestSummaries(t *testing.T) {
	var patched string
	serve(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.Method + " " + r.URL.Path + "?" + r.URL.Query().Get("page") {
		case "GET /repos/owner/demo/issues/3/timeline?1":
			fmt.Fprint(w, `[{"id":1,"type":"comment","user":{"login":"dhbot"},"body":"walkthrough"},{"id":2,"type":"review","user":{"login":"DHbot"},"body":"first"}]`)
		case "GET /repos/owner/demo/issues/3/timeline?2":
			fmt.Fprint(w, `[{"id":3,"type":"review","user":{"login":"ann"},"body":"lgtm"},{"id":4,"type":"pull_push","body":"{}"}]`)
		case "GET /repos/owner/demo/issues/3/timeline?3":
			fmt.Fprint(w, `[]`)
		case "PATCH /repos/owner/demo/issues/comments/2?":
			b, _ := io.ReadAll(r.Body)
			patched = string(b)
		default:
			http.NotFound(w, r)
		}
	})
	e := &forge.Event{Forge: "forgejo"}
	e.Repository.FullName, e.PullRequest.Number = "owner/demo", 3
	p, _ := (&Hub{}).Open(e)
	ns, err := p.Summaries()
	if err != nil || len(ns) != 2 || ns[0].ID != 2 || !ns[0].Ours || ns[0].Body != "first" || ns[1].Ours {
		t.Fatalf("%+v %v", ns, err)
	}
	if err := p.Revise(2, "second"); err != nil || patched != `{"body":"second"}` {
		t.Fatalf("%v %q", err, patched)
	}
}

// Others lists the open PRs from the issues API, skips this one and keeps the list's order however the diffs finish.
func TestOthers(t *testing.T) {
	serve(t, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/repos/owner/demo/issues" && r.URL.Query().Get("type") == "pulls" && r.URL.Query().Get("sort") == "recentupdate":
			fmt.Fprint(w, `[{"number":7,"title":"B","html_url":"http://fj/owner/demo/pulls/7","user":{"login":"bo"},"pull_request":{"draft":true}},
{"number":3,"title":"self","html_url":"x","user":{"login":"dev"},"pull_request":{"draft":false}},
{"number":5,"title":"A","html_url":"http://fj/owner/demo/pulls/5","user":{"login":"al"},"pull_request":{"draft":false}}]`)
		case strings.HasSuffix(r.URL.Path, ".diff"):
			n := strings.TrimSuffix(path.Base(r.URL.Path), ".diff")
			fmt.Fprintf(w, "diff --git a/f%[1]s.go b/f%[1]s.go\n--- a/f%[1]s.go\n+++ b/f%[1]s.go\n@@ -1 +1 @@\n-x\n+y\n", n)
		default:
			http.NotFound(w, r)
		}
	})
	p := &pr{repo: "/repos/owner/demo", n: 3}
	got, err := p.Others()
	want := []report.Other{
		{Number: 7, Title: "B", URL: "http://fj/owner/demo/pulls/7", Author: "bo", Draft: true, Files: []string{"f7.go"}},
		{Number: 5, Title: "A", URL: "http://fj/owner/demo/pulls/5", Author: "al", Files: []string{"f5.go"}},
	}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("%+v %v", got, err)
	}
	if ps, _ := p.Patches(5); ps["f5.go"] == "" {
		t.Errorf("patches not kept: %v", ps)
	}
}

// conversations loads the reviews' comments a few at a time, its threads still in review order, and fails as one call
// after the other would: with the first failing review's error.
func TestConversationsAtOnce(t *testing.T) {
	var (
		mu        sync.Mutex
		now, most int // calls at once, under mu
	)
	var failing atomic.Bool // then reviews 4 and 9 fail
	serve(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/repos/owner/demo/pulls/3/reviews" {
			var rs []string
			for id := 1; id <= 12; id++ {
				rs = append(rs, fmt.Sprintf(`{"id":%d,"comments_count":%d}`, id, min(id%6, 1))) // 6 and 12 have none
			}
			fmt.Fprint(w, "["+strings.Join(rs, ",")+"]")
			return
		}
		mu.Lock()
		now++
		most = max(most, now)
		mu.Unlock()
		defer func() { mu.Lock(); now--; mu.Unlock() }()
		time.Sleep(20 * time.Millisecond)
		id := strings.Split(r.URL.Path, "/")[7]
		if failing.Load() && (id == "4" || id == "9") {
			http.NotFound(w, r)
			return
		}
		fmt.Fprintf(w, `[{"id":%s,"user":{"login":"dev"},"path":"a.go","position":1,"pull_request_review_id":%s}]`, id, id)
	})
	ts, err := conversations("/repos/owner/demo", 3)
	if err != nil {
		t.Fatal(err)
	}
	var got []int64
	for _, c := range ts {
		got = append(got, c.review)
	}
	if want := []int64{1, 2, 3, 4, 5, 7, 8, 9, 10, 11}; !slices.Equal(got, want) {
		t.Errorf("order: %v, want %v", got, want)
	}
	if m := most; m < 2 || m > fetches {
		t.Errorf("%d at once, want 2 to %d", m, fetches)
	}
	failing.Store(true)
	if _, err := conversations("/repos/owner/demo", 3); err == nil || !strings.Contains(err.Error(), "reviews/4/comments") {
		t.Errorf("error: %v", err)
	}
}

// An answer of the API in broken JSON isn't a JSON error to the caller: the server takes those for a broken payload.
func TestCallBrokenAnswer(t *testing.T) {
	serve(t, func(w http.ResponseWriter, _ *http.Request) { fmt.Fprint(w, "<html>") })
	var out struct{}
	err := call("GET", "/x", nil, &out)
	var syntax *json.SyntaxError
	if err == nil || errors.As(err, &syntax) {
		t.Fatalf("err = %v", err)
	}
}

func TestIssue(t *testing.T) {
	serve(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/repos/owner/demo/issues/12":
			fmt.Fprint(w, `{"title":"Export","body":"CSV","state":"closed","html_url":"https://f/owner/demo/issues/12","pull_request":null}`)
		case "/repos/owner/demo/issues/13":
			fmt.Fprint(w, `{"title":"A PR","body":"","state":"open","pull_request":{"merged":false}}`)
		case "/repos/owner/demo/issues":
			w.WriteHeader(http.StatusCreated)
			fmt.Fprint(w, `{"html_url":"https://f/owner/demo/issues/15"}`)
		default:
			http.NotFound(w, r)
		}
	})
	e := &forge.Event{Forge: "forgejo"}
	e.Repository.FullName, e.PullRequest.Number = "owner/demo", 3
	p, _ := (&Hub{}).Open(e)
	if is, err := p.Issue(12); err != nil || is.Title != "Export" || is.Body != "CSV" || !is.Done || is.URL != "https://f/owner/demo/issues/12" {
		t.Fatalf("%+v %v", is, err)
	}
	if u, err := p.OpenIssue("t", "b"); u != "https://f/owner/demo/issues/15" || err != nil {
		t.Errorf("opened %q %v", u, err)
	}
	for _, n := range []int{13, 14} {
		if is, err := p.Issue(n); is != nil || err != nil {
			t.Errorf("%d: %+v %v", n, is, err)
		}
	}
}

// A box ticked in our walkthrough comes with the old body and who ticked it.
func TestTickedBox(t *testing.T) {
	bot := Bot
	Bot = "dhbot"
	t.Cleanup(func() { Bot = bot })
	box := forge.AskAgain(Bot)
	body, err := json.Marshal(map[string]any{
		"action": "edited", "is_pull": true,
		"issue":      map[string]any{"number": 3, "pull_request": map[string]any{}},
		"comment":    map[string]any{"id": 9, "body": strings.Replace(box, "[ ]", "[x]", 1), "user": map[string]any{"login": "dhbot"}},
		"changes":    map[string]any{"body": map[string]any{"from": box}},
		"repository": map[string]any{"id": 5, "full_name": "o/r"},
		"sender":     map[string]any{"login": "ann"},
	})
	if err != nil {
		t.Fatal(err)
	}
	hd := signed(string(body))
	hd.Set("X-Forgejo-Event", "issue_comment")
	e, err := (&Hub{"s"}).Parse(hd, body)
	if err != nil || e == nil {
		t.Fatal(e, err)
	}
	if !e.Comment.Ours || e.Sender.Login != "ann" || e.Sender.Type == "Bot" || !forge.AgainTicked(e.Changes.Body.From, e.Comment.Body) {
		t.Fatalf("%+v", e)
	}
}
