package server

import (
	"bytes"
	"compress/gzip"
	"context"
	"diffharbor/internal/forge"
	"diffharbor/internal/forge/github"
	"diffharbor/internal/job"
	"diffharbor/internal/proc"
	"diffharbor/internal/report"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestStop(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	p := newPool(1, nil)
	p.running[prKey(ev("o/r", 1, ""))] = &task{review: false, cancel: cancel}
	p.stop(ev("o/r", 2, ""))
	if ctx.Err() != nil {
		t.Fatal("stopped the wrong job")
	}
	p.stop(ev("o/r", 1, "")) // closing the PR stops everything on it, an answer too
	if ctx.Err() == nil {
		t.Fatal("not stopped")
	}
}

// queue is a pool's add on q: false once q is full.
func queue(q chan *forge.Event) func(*forge.Event) bool {
	return func(e *forge.Event) bool {
		select {
		case q <- e:
			return true
		default:
			return false
		}
	}
}

func TestPendingResume(t *testing.T) {
	proc.DataDir = t.TempDir()
	key := "o/r#7"
	forges["github"], forges["gitlab"] = &github.Hub{}, nil
	defer clear(forges)
	gh := &forge.Event{Forge: "github", Kind: "pull_request", Action: "synchronize"}
	gh.Repository.FullName, gh.PullRequest.Number, gh.PullRequest.Head.SHA = "o/r", 7, "abc"
	gl := &forge.Event{Forge: "gitlab", Action: "opened"} // its forge is off: stays on disk
	gl.Repository.FullName, gl.PullRequest.Number = "g/s/p", 1
	latest.Lock()
	save(pendingFile(gh.Key()), gh)
	save(pendingFile(gl.Key()), gl)
	latest.Unlock()
	q := make(chan *forge.Event, 2)
	resume(queue(q))
	if e := <-q; e.Kind != "pull_request" || e.Key() != key || e.Action != "synchronize" || e.Forge != "github" || latest.m[key].sha != "abc" || len(q) != 0 {
		t.Fatalf("%+v", e)
	}
	if _, err := os.Stat(pendingFile("gitlab/g/s/p#1")); err != nil {
		t.Fatal(err)
	}
	latest.m[key] = push{sha: "def"} // a newer push waits
	done(key)
	if _, err := os.Stat(pendingFile(key)); err != nil {
		t.Fatal("dropped a waiting push:", err)
	}
	delete(latest.m, key)
	done(key)
	if _, err := os.Stat(pendingFile(key)); !os.IsNotExist(err) {
		t.Fatal("kept after its review:", err)
	}
}

// A deletingFile a converted_to_draft saved before drafts kept the reports is still a delete, not a review that never
// drains it.
func TestRetryDropsOldDraft(t *testing.T) {
	proc.DataDir = t.TempDir()
	e := &forge.Event{Forge: "github", Kind: "pull_request", Action: "converted_to_draft"}
	e.Repository.FullName, e.PullRequest.Number = "o/r", 7
	latest.Lock()
	save(deletingFile(e.Key()), e)
	latest.Unlock()
	q := make(chan *forge.Event, 1)
	if retryDrops(queue(q)); len(q) != 1 || !closing(<-q) {
		t.Fatal("not queued as a delete")
	}
}

// A closed PR's reports go through a job; its deletingFile stays until they did, for retryDrops, and without
// it (reopened since) a close deletes nothing.
func TestDrop(t *testing.T) {
	proc.DataDir = t.TempDir()
	e := &forge.Event{Forge: "github", Kind: "pull_request", Action: "closed"}
	e.Repository.ID = 1
	e.Repository.FullName, e.PullRequest.Number, e.PullRequest.HTMLURL = "o/r", 7, "https://github.com/o/r/pull/7"
	dir := "github.com/o/r/7/" + secret
	job.Reports().Put(dir+"/versions.json", []byte(`[{"sha":"a"}]`))
	latest.Lock()
	save(deletingFile(e.Key()), e)
	latest.Unlock()
	q := make(chan *forge.Event, 1)
	retryDrops(queue(q)) // after a restart
	r := <-q
	if !closing(r) || r.Key() != e.Key() {
		t.Fatalf("%+v", r)
	}
	newPool(1, runJob).exec(t.Context(), r, &task{cancel: func() {}})
	if vs, err := job.Versions(dir); err != nil || len(vs) != 0 {
		t.Fatal("kept its reports:", vs, err)
	}
	if retryDrops(queue(q)); len(q) != 0 {
		t.Fatal("retries a done delete")
	}
	job.Reports().Put(dir+"/versions.json", []byte(`[{"sha":"a"}]`)) // reopened, reviewed again
	if err := drop(t.Context(), r); err != nil {
		t.Fatal(err)
	}
	if vs, _ := job.Versions(dir); len(vs) != 1 {
		t.Fatal("a stale close deleted the reopened PR's report")
	}
}

// A repo deleted and recreated under its name has PRs of the old numbers. The old one's late close (Redeliver resends
// one for hours) skips none of the new PR's reviews and deletes none of its reports, nor does one without the repo's
// id: it has the name's.
func TestLateCloseRecreatedRepo(t *testing.T) {
	proc.DataDir = t.TempDir()
	forges["github"] = &github.Hub{}
	defer clear(forges)
	pr := func(id int64, action string) *forge.Event {
		e := &forge.Event{Forge: "github", Kind: "pull_request", Action: action}
		e.Repository.ID, e.Repository.FullName, e.PullRequest.Number = id, "o/r", 7
		e.PullRequest.HTMLURL, e.PullRequest.Head.SHA = "https://github.com/o/r/pull/7", "abc"
		return e
	}
	recreated, old, noID := pr(2, "opened"), pr(1, "closed"), pr(0, "closed")
	ours, theirs, named := "github.com/id:2/7/"+secret, "github.com/id:1/7/"+secret, "github.com/o/r/7/"+secret
	for _, dir := range []string{ours, theirs, named} {
		job.Reports().Put(dir+"/versions.json", []byte(`[{"sha":"a"}]`))
	}
	if err := errors.Join(pushed(recreated), closed(old), closed(noID)); err != nil {
		t.Fatal(err)
	}
	latest.Lock()
	sha := latest.m[prKey(recreated)].sha
	latest.Unlock()
	if sha != "abc" || !proc.Exists(pendingFile(prKey(recreated))) {
		t.Fatal("the old close dropped the new PR's queued review:", sha)
	}
	q := make(chan *forge.Event, 3)
	if retryDrops(queue(q)); len(q) != 2 {
		t.Fatal("deletes queued:", len(q))
	}
	for range 2 {
		if err := drop(t.Context(), <-q); err != nil {
			t.Fatal(err)
		}
	}
	for dir, keep := range map[string]bool{ours: true, theirs: false, named: false} {
		if vs, err := job.Versions(dir); err != nil || (len(vs) == 1) != keep {
			t.Error(dir, "kept:", len(vs) == 1, err)
		}
	}
	ran := false
	if review(recreated, nil, func() error { ran = true; return nil }); !ran {
		t.Fatal("the new PR's review skipped")
	}
}

// Pending and deleting files a restart finds named by the repo's name, from before prKey took its id, are renamed:
// the push's review and the close's delete still run, and a later reopen or push finds them.
func TestResumeRenamesNameKeyed(t *testing.T) {
	proc.DataDir = t.TempDir()
	forges["github"] = &github.Hub{}
	defer clear(forges)
	push := &forge.Event{Forge: "github", Kind: "pull_request", Action: "synchronize"}
	push.Repository.ID, push.Repository.FullName, push.PullRequest.Number, push.PullRequest.Head.SHA = 2, "o/r", 7, "abc"
	shut := &forge.Event{Forge: "github", Kind: "pull_request", Action: "closed"}
	shut.Repository.ID, shut.Repository.FullName, shut.PullRequest.Number = 3, "o/x", 8
	latest.Lock()
	save(pendingFile(push.Key()), push)
	save(deletingFile(shut.Key()), shut)
	latest.Unlock()
	t.Cleanup(func() { latest.Lock(); delete(latest.m, prKey(push)); latest.Unlock() })
	q := make(chan *forge.Event, 2)
	resume(queue(q))
	retryDrops(queue(q))
	if len(q) != 2 || prKey(push) == push.Key() || proc.Exists(pendingFile(push.Key())) || proc.Exists(deletingFile(shut.Key())) ||
		!proc.Exists(pendingFile(prKey(push))) || !proc.Exists(deletingFile(prKey(shut))) {
		t.Fatal("not renamed:", len(q))
	}
}

// A reopen removes a deleting file by the repo's name too: retryDrops, which may have read it already, queues no stale
// close that deletes the reopened PR's next reports.
func TestReopenBeatsNamedClose(t *testing.T) {
	proc.DataDir = t.TempDir()
	forges["github"] = &github.Hub{}
	defer clear(forges)
	e := &forge.Event{Forge: "github", Kind: "pull_request", Action: "closed"}
	e.Repository.ID, e.Repository.FullName, e.PullRequest.Number, e.PullRequest.Head.SHA = 2, "o/r", 7, "abc"
	latest.Lock()
	save(deletingFile(e.Key()), e)
	latest.Unlock()
	t.Cleanup(func() { latest.Lock(); delete(latest.m, prKey(e)); latest.Unlock() })
	reopen := *e
	reopen.Action = "reopened"
	if err := pushed(&reopen); err != nil {
		t.Fatal(err)
	}
	q := make(chan *forge.Event, 1)
	if retryDrops(queue(q)); len(q) != 0 || proc.Exists(deletingFile(prKey(e))) {
		t.Fatal("queued the stale close")
	}
}

// A pending file by the repo's name that can't be renamed isn't queued: done would remove only the new name's, and
// each start would run its review again.
func TestResumeRenameFails(t *testing.T) {
	proc.DataDir = t.TempDir()
	forges["github"] = &github.Hub{}
	defer clear(forges)
	e := &forge.Event{Forge: "github", Kind: "pull_request", Action: "synchronize"}
	e.Repository.ID, e.Repository.FullName, e.PullRequest.Number, e.PullRequest.Head.SHA = 2, "o/r", 7, "abc"
	latest.Lock()
	save(pendingFile(e.Key()), e)
	latest.Unlock()
	if os.Geteuid() == 0 {
		t.Skip("root renames in a read-only folder")
	}
	dir := filepath.Dir(pendingFile(e.Key()))
	os.Chmod(dir, 0o500)
	t.Cleanup(func() { os.Chmod(dir, 0o700) })
	q := make(chan *forge.Event, 1)
	if resume(queue(q)); len(q) != 0 || !proc.Exists(pendingFile(e.Key())) {
		t.Fatal("queued without its file")
	}
}

// A pending file by the repo's name beside one by its id is older: only this version writes the id's. resume queues the
// id's and drops the name's, not the other way round.
func TestResumeKeepsNewer(t *testing.T) {
	proc.DataDir = t.TempDir()
	forges["github"] = &github.Hub{}
	defer clear(forges)
	e := &forge.Event{Forge: "github", Kind: "pull_request", Action: "synchronize"}
	e.Repository.ID, e.Repository.FullName, e.PullRequest.Number, e.PullRequest.Head.SHA = 2, "o/r", 7, "old"
	latest.Lock()
	save(pendingFile(e.Key()), e)
	e.PullRequest.Head.SHA = "new"
	save(pendingFile(prKey(e)), e)
	latest.Unlock()
	t.Cleanup(func() { latest.Lock(); delete(latest.m, prKey(e)); latest.Unlock() })
	q := make(chan *forge.Event, 2)
	resume(func(e *forge.Event) bool { // the id's review is done at once: the name's file is no less stale
		os.Remove(pendingFile(prKey(e)))
		return queue(q)(e)
	})
	if len(q) != 1 || (<-q).PullRequest.Head.SHA != "new" || proc.Exists(pendingFile(e.Key())) {
		t.Fatal("the name's file won")
	}
}

// A report folder's secret, as job makes them.
const secret = "S5Z7AW3ODLIRWVDOPHJJLO772I"

// /r/ serves a PR's newest report, a version by its SHA, and their list, under its secret; nothing outside its
// folder, nothing without the secret or with another, nothing at a path from before the secret.
func TestServeReport(t *testing.T) {
	proc.DataDir = t.TempDir()
	sha := func(i int) string { return fmt.Sprintf("%040x", i) }
	put := func(dir string, shas ...string) {
		var vs []report.Version
		for _, s := range shas {
			vs = append(vs, report.Version{SHA: s})
			var z bytes.Buffer
			zw := gzip.NewWriter(&z)
			zw.Write([]byte(`<html data-sha="` + s + `">`))
			zw.Close()
			job.Reports().Put(dir+"/"+s+".html.gz", z.Bytes())
		}
		b, _ := json.Marshal(vs)
		job.Reports().Put(dir+"/versions.json", b)
	}
	gh, gl := "/github.com/id:5/7/"+secret, "/gitlab.example.com/g/s/p/3/"+secret // by the repo's id; by its name, from before
	put(gh[1:], sha(5), sha(3))
	job.Reports().Put(gl[1:]+"/"+sha(1)+".html", []byte(`<html data-sha="`+sha(1)+`">`)) // from before .html.gz
	job.Reports().Put(gl[1:]+"/versions.json", []byte(`[{"sha":"`+sha(1)+`"}]`))         // a project in a subgroup
	put("github.com/o/r/7", sha(4))                                                      // from before the secret
	put("github.com/o/123/45", sha(4))                                                   // the same, in a repository named like a number
	mux := http.NewServeMux()
	mux.HandleFunc("GET /r/{path...}", serveReport)
	get := func(p string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequest(http.MethodGet, p, nil))
		return w
	}
	if w := get("/r" + gh); w.Code != 200 || !strings.Contains(w.Body.String(), `data-sha="`+sha(5)) ||
		!strings.Contains(w.Header().Get("Content-Security-Policy"), "connect-src 'self'") || w.Header().Get("Referrer-Policy") != "no-referrer" {
		t.Fatal(w.Code, w.Header())
	}
	if w := get("/r" + gh + "/" + sha(3)); w.Code != 200 || !strings.Contains(w.Body.String(), `data-sha="`+sha(3)) {
		t.Fatal("a version:", w.Code)
	}
	gzipped := func(p, want string) {
		t.Helper()
		w := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, p, nil)
		req.Header.Set("Accept-Encoding", "gzip, br")
		mux.ServeHTTP(w, req)
		if zr, err := gzip.NewReader(w.Body); err != nil || w.Header().Get("Content-Encoding") != "gzip" {
			t.Fatal("gzip:", p, err, w.Header())
		} else if b, _ := io.ReadAll(zr); !strings.Contains(string(b), `data-sha="`+want) {
			t.Fatal("gzip:", p, string(b))
		}
	}
	gzipped("/r"+gh, sha(5)) // as stored
	gzipped("/r"+gl, sha(1)) // compressed on the way
	if w := get("/r" + gh + "/versions"); w.Code != 200 || strings.Count(w.Body.String(), `"sha"`) != 2 {
		t.Fatal("list:", w.Code, w.Body)
	}
	if w := get("/r" + gh + "/" + sha(0)); w.Code != 404 {
		t.Fatal("a version not kept:", w.Code)
	}
	missing := get("/r/github.com/o/r/8/" + secret)
	other := "/r/github.com/o/r/7/" + strings.Repeat("A", len(secret))
	for _, p := range []string{
		"/r/o/r/7/" + secret, "/r/github.com/o/r/0/" + secret, "/r" + gh + "/" + sha(5) + "/x",
		other, other + "/versions", other + "/" + sha(5), "/r/github.com/o/r/" + secret, // another secret, none
		"/r/github.com/o/r/7", "/r/github.com/o/r/7/versions", "/r/github.com/o/r/7/" + sha(4), "/r/github.com/o/123/45", // before the secret
	} {
		if w := get(p); w.Code != 404 || w.Body.String() != missing.Body.String() || fmt.Sprint(w.Header()) != fmt.Sprint(missing.Header()) {
			t.Fatal(p, w.Code, w.Header())
		}
	}
	if missing.Code != 404 {
		t.Fatal("missing:", missing.Code)
	}
	moved := "/github.com/o/old/7/" + secret // a link from before the repo id, its reports moved (job.adopt)
	job.Reports().Put(moved[1:]+"/moved", []byte(gh[1:]))
	for p, to := range map[string]string{moved: gh, moved + "/" + sha(3): gh + "/" + sha(3)} {
		if w := get("/r" + p); w.Code != http.StatusMovedPermanently || w.Header().Get("Location") != job.ReportURL+"/r"+to {
			t.Fatal("redirect:", p, w.Code, w.Header().Get("Location"))
		}
	}
	if w := get("/r" + gl + "/" + sha(1)); w.Code != 200 || !strings.Contains(w.Body.String(), `data-sha="`+sha(1)) {
		t.Fatal("gitlab:", w.Code)
	}
	job.Reports().Put("github.com/o/r/9/"+secret+"/versions.json", []byte("{")) // unreadable is no "none"
	if w := get("/r/github.com/o/r/9/" + secret); w.Code != http.StatusBadGateway {
		t.Fatal("unreadable list:", w.Code)
	}
}

// A secret ends the reports' folder: before it the PR's, whatever repository path it sits in.
func TestReportRoute(t *testing.T) {
	for p, want := range map[string]string{
		"gitlab.example.com/g/s/p/3/" + secret + "/versions": "gitlab.example.com/g/s/p/3/" + secret + " versions",
		"github.com/o/r/7/" + secret + "/":                   "github.com/o/r/7/" + secret + " ",
		"github.com/o/r/7/../7/" + secret:                    "!",
		"github.com/o/r/x/" + secret:                         "!",
		"github.com/id:5/7/" + secret:                        "github.com/id:5/7/" + secret + " ",
		"github.com/7/" + secret:                             "!",
	} {
		dir, sha, ok := reportRoute(p)
		if got := dir + " " + sha; !ok && want != "!" || ok && got != want {
			t.Error(p, got, ok)
		}
	}
}

// Each lighthouse file is an SVG with a CSP: GitHub picks -light or -dark by its theme, the rest gets the plain one.
func TestServeLighthouse(t *testing.T) {
	for _, name := range []string{"reviewing.svg", "reviewing-light.svg", "reviewing-dark.svg"} {
		w := httptest.NewRecorder()
		serveLighthouse(w, httptest.NewRequest(http.MethodGet, "/"+name, nil))
		if w.Code != 200 || w.Header().Get("Content-Type") != "image/svg+xml" || w.Header().Get("Content-Security-Policy") == "" ||
			!strings.HasPrefix(w.Body.String(), "<svg") {
			t.Fatal(name, w.Code, w.Header())
		}
	}
}

// fakeJobs is p's run that holds each job until its ctx ends or it is let go, and records what ran at once.
type fakeJobs struct {
	p       *pool
	mu      sync.Mutex
	repos   map[string]int // running jobs by repo
	most    int            // running jobs at once, at most
	twice   string         // a repo or PR that ran two jobs at once
	started chan string
	finish  chan error // a job ends with what it gets, or with its ctx
	panics  string     // the PR whose job panics
}

// newFakeJobs runs f's jobs in a pool of limit.
func newFakeJobs(limit int) *fakeJobs {
	f := &fakeJobs{repos: map[string]int{}, started: make(chan string, 100), finish: make(chan error)}
	f.p = newPool(limit, f.run)
	return f
}

func (f *fakeJobs) run(ctx context.Context, e *forge.Event) error {
	f.mu.Lock()
	repo := repoOf(e)
	f.repos[repo]++
	f.p.mu.Lock()
	if f.repos[repo] > 1 || f.p.running[prKey(e)] == nil {
		f.twice = e.Key()
	}
	f.p.mu.Unlock()
	n := 0
	for _, c := range f.repos {
		n += c
	}
	f.most = max(f.most, n)
	f.mu.Unlock()
	defer func() {
		f.mu.Lock()
		f.repos[repo]--
		f.mu.Unlock()
	}()
	f.started <- e.Key()
	if e.Key() == f.panics {
		panic("bug")
	}
	select {
	case err := <-f.finish:
		return err
	case <-ctx.Done():
		return ctx.Err()
	}
}

// next is the job that starts next, "" when none does within seconds: a loaded CI machine is slow.
func (f *fakeJobs) next() string { return f.within(10 * time.Second) }

// quiet is a job that starts within a moment, "": none, as it should be. Short: it waits whenever the test passes.
func (f *fakeJobs) quiet() string { return f.within(200 * time.Millisecond) }

func (f *fakeJobs) within(d time.Duration) string {
	select {
	case k := <-f.started:
		return k
	case <-time.After(d):
		return ""
	}
}

// end ends a running job, failing when none takes it within seconds: a job that never started doesn't hang the test.
func (f *fakeJobs) end(t *testing.T) {
	t.Helper()
	select {
	case f.finish <- nil:
	case <-time.After(10 * time.Second):
		t.Fatal("no job running to end")
	}
}

// waitFor waits until ok, under the pool's lock, for seconds at most.
func (f *fakeJobs) waitFor(t *testing.T, ok func() bool) {
	t.Helper()
	for end := time.Now().Add(10 * time.Second); time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
		f.p.mu.Lock()
		yes := ok()
		f.p.mu.Unlock()
		if yes {
			return
		}
	}
	t.Fatal("timed out")
}

// idle waits until no job runs, their done included: the next test sets proc.DataDir.
func (f *fakeJobs) idle(t *testing.T) { f.waitFor(t, func() bool { return len(f.p.running) == 0 }) }

// Jobs of different repos run at once, up to the limit; a repo's never do.
func TestPoolParallel(t *testing.T) {
	proc.DataDir = t.TempDir()
	f := newFakeJobs(2)
	for _, e := range []*forge.Event{ev("a", 1, ""), ev("a", 2, ""), ev("b", 1, ""), ev("c", 1, "")} {
		if !f.p.add(e) {
			t.Fatal("full")
		}
	}
	if got := []string{f.next(), f.next(), f.quiet()}; !slices.Contains(got, "a#1") || !slices.Contains(got, "b#1") || got[2] != "" {
		t.Fatal(got) // a#2 waits for a#1, c#1 for a slot
	}
	f.p.stop(ev("a", 1, "")) // each one let go starts the next; by key: a started one doesn't take the other's finish
	f.p.stop(ev("b", 1, ""))
	if got := []string{f.next(), f.next()}; !slices.Contains(got, "c#1") || !slices.Contains(got, "a#2") {
		t.Fatal(got)
	}
	f.end(t)
	f.end(t)
	f.idle(t)
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.most != 2 || f.twice != "" {
		t.Fatal(f.most, f.twice)
	}
}

// A panicking job ends as a failed one: the job beside it runs on, its repo and slot are free, its review isn't
// pending for the next start.
func TestPoolPanic(t *testing.T) {
	proc.DataDir = t.TempDir()
	f := newFakeJobs(2)
	f.panics = "a#1"
	latest.Lock()
	save(pendingFile("a#1"), ev("a", 1, ""))
	latest.Unlock()
	f.p.add(ev("b", 1, ""))
	if b := f.next(); b != "b#1" {
		t.Fatal(b)
	}
	f.p.add(ev("a", 1, ""))
	f.p.add(ev("a", 2, ""))
	if a1, a2 := f.next(), f.next(); a1 != "a#1" || a2 != "a#2" {
		t.Fatal(a1, a2)
	}
	if _, err := os.Stat(pendingFile("a#1")); !os.IsNotExist(err) {
		t.Fatal("stays pending:", err)
	}
	f.p.mu.Lock()
	b := f.p.running["b#1"]
	f.p.mu.Unlock()
	if b == nil {
		t.Fatal("b's job ended with a's")
	}
	f.end(t)
	f.end(t)
	f.idle(t)
}

// stop cancels only its PR's job, a push's spares an answer.
func TestPoolStop(t *testing.T) {
	proc.DataDir = t.TempDir()
	f := newFakeJobs(3)
	f.p.add(ev("a", 1, ""))
	f.p.add(ev("b", 1, ""))
	f.p.add(ev("c", 1, "issue_comment"))
	for range 3 {
		f.next()
	}
	f.p.add(ev("c", 1, "")) // a push spares the answer; its review waits for it
	f.p.stop(ev("a", 1, ""))
	f.waitFor(t, func() bool { return f.p.running["a#1"] == nil }) // a's job ends on its ctx
	f.p.mu.Lock()
	b, c := f.p.running["b#1"], f.p.running["c#1"]
	f.p.mu.Unlock()
	if b == nil || c == nil {
		t.Fatal("stopped another job", b, c)
	}
	for range 3 { // b, c's answer, then c's review
		f.end(t)
	}
	f.idle(t)
}

// A review that couldn't clean up before it started stays pending: the next push or a restart retries it. Any other
// failure is done.
func TestReviewCleanupKeepsPending(t *testing.T) {
	proc.DataDir = t.TempDir()
	e := ev("o/r", 9, "")
	e.PullRequest.Head.SHA = "abc"
	latest.Lock()
	latest.m[e.Key()] = push{"abc", e}
	save(pendingFile(e.Key()), e)
	latest.Unlock()
	if err := review(e, nil, func() error { return fmt.Errorf("uid 10001: %w: busy", proc.ErrCleanup) }); err == nil {
		t.Fatal("no error")
	}
	done(e.Key())
	if _, err := os.Stat(pendingFile(e.Key())); err != nil {
		t.Fatal("not kept:", err)
	}
	review(e, nil, func() error { return errors.New("failed") })
	done(e.Key())
	if _, err := os.Stat(pendingFile(e.Key())); !os.IsNotExist(err) {
		t.Fatal("kept:", err)
	}
}

// A repo recreated under the old name waits for the old one's job, a PR of the same number too: they share the
// state keyed by name. A close stops only its repo's.
func TestPoolRecreatedRepo(t *testing.T) {
	proc.DataDir = t.TempDir()
	forges["github"] = &github.Hub{}
	defer clear(forges)
	f := newFakeJobs(2)
	old, recreated := ev("a", 1, ""), ev("a", 1, "")
	old.Forge, recreated.Forge = "github", "github"
	old.Repository.ID, recreated.Repository.ID = 1, 2
	f.p.add(old)
	f.p.add(recreated)
	f.next()
	if r := f.quiet(); r != "" {
		t.Fatal("ran beside the old repo's job")
	}
	f.p.stop(old)
	f.next()
	f.waitFor(t, func() bool { return f.p.running[prKey(old)] == nil })
	f.p.mu.Lock()
	r := f.p.running[prKey(recreated)]
	f.p.mu.Unlock()
	if r == nil {
		t.Fatal("stopped the recreated repo's job")
	}
	f.end(t)
	f.idle(t)
	if f.twice != "" {
		t.Fatal(f.twice)
	}
}

// A job is stoppable from the moment it is picked: a close before its goroutine ran stops it too, an answer as well.
func TestPoolStopPicked(t *testing.T) {
	proc.DataDir = t.TempDir()
	f := newFakeJobs(2)
	f.p.add(ev("a", 1, ""))
	f.p.add(ev("b", 1, "issue_comment"))
	f.p.stop(ev("a", 1, ""))
	f.p.stop(ev("b", 1, ""))
	f.next()
	f.next()
	f.idle(t) // both end on their ctx, no finish sent
}

// Two pushes' handlers queue in the other order than they set latest: the newer review stays, the older is dropped.
func TestPoolOlderPush(t *testing.T) {
	proc.DataDir = t.TempDir()
	f := newFakeJobs(1)
	f.p.add(ev("a", 2, "")) // keeps a busy
	f.next()
	older, newer := ev("a", 1, ""), ev("a", 1, "")
	older.PullRequest.Head.SHA, newer.PullRequest.Head.SHA = "old", "new"
	latest.Lock()
	latest.m["a#1"] = push{"new", newer}
	latest.Unlock()
	t.Cleanup(func() { latest.Lock(); delete(latest.m, "a#1"); latest.Unlock() })
	if !f.p.add(newer) || !f.p.add(older) {
		t.Fatal("full")
	}
	f.p.mu.Lock()
	q := f.p.s.waiting["a"]
	f.p.mu.Unlock()
	if len(q) != 1 || q[0] != newer {
		t.Fatal(q)
	}
	f.end(t)
	f.next()
	f.end(t)
	f.idle(t)
}

// An unset limit is one job at a time, not none.
func TestPoolNoLimit(t *testing.T) {
	proc.DataDir = t.TempDir()
	f := newFakeJobs(0)
	f.p.add(ev("a", 1, ""))
	if f.next() != "a#1" {
		t.Fatal("never started")
	}
	f.end(t)
	f.idle(t)
}

// A push stops the PR's running review, but an older push's handler that comes late neither stops nor replaces the
// newer one's.
func TestPoolPushStops(t *testing.T) {
	proc.DataDir = t.TempDir()
	f := newFakeJobs(1)
	push := func(sha string) *forge.Event {
		e := ev("a", 1, "")
		e.PullRequest.Head.SHA = sha
		latest.Lock()
		latest.m["a#1"] = push{sha, e}
		latest.Unlock()
		return e
	}
	t.Cleanup(func() { latest.Lock(); delete(latest.m, "a#1"); latest.Unlock() })
	old := push("old")
	f.p.add(push("new"))
	f.next()
	f.p.add(old) // its handler set latest before the newer one's
	select {
	case f.finish <- nil:
	case <-time.After(5 * time.Second):
		t.Fatal("the older push stopped the newer review")
	}
	f.idle(t)
	f.p.add(push("x"))
	f.next()
	f.p.add(push("y"))
	if f.next() != "a#1" { // x's review ended on its ctx, y's started
		t.Fatal("not stopped")
	}
	f.end(t)
	f.idle(t)
}

// An event for the head under review (a retarget, ready for review) stops its run and reviews again: the stopped
// run's cleanup leaves the new one queued.
func TestPoolSameHeadStops(t *testing.T) {
	proc.DataDir = t.TempDir()
	f := newFakeJobs(1)
	f.p.run = func(ctx context.Context, e *forge.Event) error {
		return review(e, nil, func() error { return f.run(ctx, e) })
	}
	t.Cleanup(func() { latest.Lock(); delete(latest.m, "a#1"); latest.Unlock() })
	sync := ev("a", 1, "")
	sync.Action, sync.PullRequest.Head.SHA = "synchronize", "abc"
	pushed(sync)
	f.p.add(sync)
	f.next()
	retarget := *sync
	retarget.Action, retarget.Changes.Base.Ref.From = "edited", "dev"
	pushed(&retarget)
	f.p.add(&retarget)
	if f.next() != "a#1" {
		t.Fatal("the retarget's review skipped")
	}
	f.end(t)
	f.idle(t)
}

// A close's handler that stops late, after a reopen started the PR's review, leaves that review running.
func TestPoolStopAfterReopen(t *testing.T) {
	proc.DataDir = t.TempDir()
	f := newFakeJobs(1)
	e := ev("a", 1, "")
	e.Action = "closed"
	closed(e)
	reopen := ev("a", 1, "")
	reopen.Action, reopen.PullRequest.Head.SHA = "reopened", "abc"
	pushed(reopen)
	t.Cleanup(func() { latest.Lock(); delete(latest.m, "a#1"); latest.Unlock() })
	f.p.add(reopen)
	if got := f.next(); got != "a#1" {
		t.Fatalf("the reopen's review did not start: %q", got)
	}
	f.p.stop(e)
	f.end(t) // still running: it takes the finish
	f.idle(t)
	closed(e) // closed again: stopped
	f.p.add(ev("a", 1, ""))
	if got := f.next(); got != "a#1" {
		t.Fatalf("the second review did not start: %q", got)
	}
	f.p.stop(e)
	f.idle(t)
}

// A close without the repo's id deletes too: it takes turns with its repo's reviews by name (scheduler).
func TestDropNoID(t *testing.T) {
	proc.DataDir = t.TempDir()
	e := &forge.Event{Forge: "github", Kind: "pull_request", Action: "closed"}
	e.Repository.FullName, e.PullRequest.Number, e.PullRequest.HTMLURL = "o/r", 8, "https://github.com/o/r/pull/8"
	dir := "github.com/o/r/8/" + secret
	job.Reports().Put(dir+"/versions.json", []byte(`[{"sha":"a"}]`))
	latest.Lock()
	save(deletingFile(e.Key()), e)
	latest.Unlock()
	if err := drop(t.Context(), e); err != nil || proc.Exists(deletingFile(e.Key())) {
		t.Fatal(err, "or retried")
	}
	if vs, err := job.Versions(dir); err != nil || len(vs) != 0 {
		t.Fatal("kept its reports:", vs, err)
	}
}

// GitHub's edited PR: a new base reviews (a stacked PR moved to main), a new title doesn't.
func TestReviews(t *testing.T) {
	for body, want := range map[string]bool{
		`{"action":"edited","pull_request":{"number":1},"changes":{"base":{"ref":{"from":"feat"},"sha":{"from":"a1"}}}}`: true,
		`{"action":"edited","pull_request":{"number":1},"changes":{"title":{"from":"old"}}}`:                             false,
		`{"action":"synchronize","pull_request":{"number":1}}`:                                                           true,
		`{"action":"labeled","pull_request":{"number":1}}`:                                                               false,
	} {
		var e forge.Event
		if err := json.Unmarshal([]byte(body), &e); err != nil {
			t.Fatal(err)
		}
		e.Kind = "pull_request"
		if Reviews(&e) != want {
			t.Errorf("%s: reviews %v", body, !want)
		}
	}
}

// A head whose review the server stopped during on each of its last maxStarts starts gives up on the next: it is
// marked failed instead; a give-up that failed stays pending for the next restart. A review that couldn't clean up
// never started; one that ran, or a new push, starts over.
func TestReviewGivesUp(t *testing.T) {
	proc.DataDir = t.TempDir()
	e := ev("o/r", 9, "")
	e.PullRequest.Head.SHA = "abc"
	key := prKey(e)
	t.Cleanup(func() { latest.Lock(); delete(latest.m, key); latest.Unlock() })
	pushed(e)
	var giveErr error
	moveTo := "" // GiveUp's refresh finds this head
	run := func(work func() error) (ran, gave bool) {
		latest.Lock()
		latest.m[key] = push{e.PullRequest.Head.SHA, e} // as resume does after each restart
		latest.Unlock()
		giveUp := func() error {
			gave = true
			if moveTo != "" {
				e.PullRequest.Head.SHA = moveTo
				return job.ErrMoved
			}
			return giveErr
		}
		review(e, giveUp, func() error { ran = true; return work() })
		return ran, gave
	}
	stop := func() error { return nil } // the server stops mid-run: done never runs
	starts := func(n int) {
		t.Helper()
		for i := range n {
			if ran, gave := run(stop); !ran || gave {
				t.Fatalf("start %d: ran %v, gave up %v", i+1, ran, gave)
			}
		}
	}
	if _, gave := run(func() error { return proc.ErrCleanup }); gave {
		t.Fatal("gave up")
	}
	starts(maxStarts)
	giveErr = errors.New("forge down")
	if ran, gave := run(stop); ran || !gave {
		t.Fatalf("after %d starts: ran %v, gave up %v", maxStarts, ran, gave)
	}
	if done(key); !proc.Exists(pendingFile(key)) {
		t.Fatal("a failed give-up dropped the pending review")
	}
	giveErr = nil
	if _, gave := run(stop); !gave {
		t.Fatal("not given up again")
	}
	if done(key); proc.Exists(pendingFile(key)) {
		t.Fatal("given up, still pending")
	}
	pushed(e) // the same head again: a retarget, ready for review
	starts(maxStarts - 1)
	run(stop)
	done(key) // that run finished: the count goes with its pending file
	starts(maxStarts)
	e.PullRequest.Head.SHA = "def"
	pushed(e)
	starts(maxStarts)
	moveTo = "ghi" // the head moved while the server was down: its review runs, its count starts over
	if ran, gave := run(stop); !ran || !gave || pendingStarts(t, key) != 1 || e.PullRequest.Head.SHA != "ghi" {
		t.Fatalf("moved head: ran %v, gave %v, starts %d", ran, gave, pendingStarts(t, key))
	}
	moveTo = ""
	starts(maxStarts - 1)
	// a start whose count can't be saved doesn't run: a review that stops the server would run on every start
	_ = os.Remove(pendingFile(key))
	if err := os.MkdirAll(pendingFile(key), 0o700); err != nil {
		t.Fatal(err)
	}
	if ran, _ := run(stop); ran {
		t.Fatal("ran uncounted")
	}
}

func pendingStarts(t *testing.T, key string) int {
	t.Helper()
	p := pending{Event: &forge.Event{}}
	b, _ := os.ReadFile(pendingFile(key))
	_ = json.Unmarshal(b, &p)
	return p.Starts
}

// An older event of a head a newer one (a retarget) has in latest isn't queued: it would replace the newer one.
func TestPoolSkipsOlderSameHead(t *testing.T) {
	proc.DataDir = t.TempDir()
	older, newer := ev("o/r", 3, ""), ev("o/r", 3, "")
	older.PullRequest.Head.SHA, newer.PullRequest.Head.SHA = "abc", "abc"
	t.Cleanup(func() { latest.Lock(); delete(latest.m, prKey(newer)); latest.Unlock() })
	pushed(newer)
	p := newPool(1, func(context.Context, *forge.Event) error { t.Error("the older event ran"); return nil })
	if !p.add(older) {
		t.Fatal("full")
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if len(p.running) != 0 {
		t.Fatal("queued")
	}
}

// A comment queued before a restart is answered after it: each delivery's own file, until its job ran. One whose job
// started maxStarts times isn't run again; one for a forge that is off stays.
func TestResumeChat(t *testing.T) {
	proc.DataDir = t.TempDir()
	forges["github"] = &github.Hub{}
	defer clear(forges)
	var ran []*forge.Event
	p := newPool(1, func(_ context.Context, e *forge.Event) error { ran = append(ran, e); return nil })
	files := func() []string { fs, _ := filepath.Glob(filepath.Join(proc.DataDir, "chats", "*.json")); return fs }
	e := &forge.Event{Forge: "github", Kind: "issue_comment", Action: "created"}
	e.Repository.FullName, e.PullRequest.Number, e.Comment.ID = "o/r", 7, 42
	edit := *e // the same comment, edited while the first runs
	edit.Action = "edited"
	if asked(e) != nil || asked(&edit) != nil || len(files()) != 2 {
		t.Fatal("not one file per delivery:", files())
	}
	chats.Clear()
	q := make(chan *forge.Event, 2)
	if resume(queue(q)); len(q) != 2 || (<-q).Action != "created" || (<-q).Action != "edited" {
		t.Fatal("not resumed in the order they came")
	}
	chats.Store(e, files()[0])
	p.exec(t.Context(), e, &task{cancel: func() {}})
	if len(ran) != 1 || len(files()) != 1 {
		t.Fatal("the first's job removed the edit's file:", files())
	}
	chats.Clear() // a restart
	resume(queue(q))
	if len(q) != 1 || len(files()) != 1 {
		t.Fatal("not resumed, or off disk before it ran")
	}
	for range maxStarts { // the server stops during its job each time
		resumed := <-q
		countStart(files()[0], resumed)
		chats.Clear()
		resume(queue(q))
	}
	p.exec(t.Context(), <-q, &task{cancel: func() {}})
	if len(ran) != 1 || len(files()) != 0 {
		t.Fatalf("ran after %d starts: %d, files %v", maxStarts, len(ran), files())
	}
	asked(e)
	chats.Clear()
	delete(forges, "github")
	if resume(queue(q)); len(q) != 0 || len(files()) != 1 {
		t.Fatal("a comment for a forge that is off isn't kept")
	}
}

// A shutdown pauses the running jobs, whatever error they end with, and starts no queued one: the review's pending file and the comment's chat file
// stay for the next start, neither start counted against maxStarts.
func TestShutdownPauses(t *testing.T) {
	proc.DataDir = t.TempDir()
	started := make(chan string, 3)
	p := newPool(2, func(ctx context.Context, e *forge.Event) error {
		wait := func() { started <- e.Key(); <-ctx.Done() }
		if e.Kind != "pull_request" {
			wait()
			return errors.New("signal: killed") // a pass killed with its process group
		}
		// as runJob: an error from before Review's own pause (a failed Refresh) keeps the review too
		return review(e, nil, func() error { wait(); return paused(ctx, errors.New("refresh: EOF")) })
	})
	r, queued, c := ev("o/r", 1, ""), ev("o/q", 2, ""), ev("o/c", 3, "issue_comment")
	r.PullRequest.Head.SHA, queued.PullRequest.Head.SHA = "abc", "def"
	t.Cleanup(func() { latest.Lock(); clear(latest.m); latest.Unlock(); chats.Clear() })
	pushed(r)
	pushed(queued)
	if asked(c) != nil {
		t.Fatal("chat not saved")
	}
	chat, _ := chats.Load(c)
	p.add(r)
	p.add(c)
	p.add(queued)
	for range 2 {
		select {
		case <-started:
		case <-time.After(10 * time.Second):
			t.Fatal("jobs didn't start")
		}
	}
	if !p.close(10 * time.Second) {
		t.Fatal("jobs still running")
	}
	if len(started) != 0 {
		t.Fatal("a queued job started during the shutdown:", <-started)
	}
	if !proc.Exists(pendingFile(prKey(r))) || !proc.Exists(pendingFile(prKey(queued))) || !proc.Exists(chat.(string)) {
		t.Fatal("a paused or queued job is off disk")
	}
	if n := pendingStarts(t, prKey(r)); n != 0 {
		t.Fatal("the paused review counted a start:", n)
	}
	pc := pending{Event: &forge.Event{}}
	b, _ := os.ReadFile(chat.(string))
	if json.Unmarshal(b, &pc) != nil || pc.Starts != 0 || pc.PullRequest.Number != 3 {
		t.Fatalf("the paused chat: %s", b)
	}
}

// A payload that isn't JSON stays a 200: sent again it fails again. A forge call Parse made gets a 503, to be sent again.
func TestMalformed(t *testing.T) {
	var v any
	syntaxErr, typeErr := json.Unmarshal([]byte("{"), &v), json.Unmarshal([]byte(`{"action":1}`), &forge.Event{})
	if !malformed(syntaxErr) || !malformed(typeErr) || !malformed(fmt.Errorf("note: %w", syntaxErr)) {
		t.Errorf("malformed JSON: %v, %v", syntaxErr, typeErr)
	}
	if malformed(errors.New("GET /repos/o/r/issues/comments/7: 500 Internal Server Error")) {
		t.Error("an API failure counts as a bad payload")
	}
}
