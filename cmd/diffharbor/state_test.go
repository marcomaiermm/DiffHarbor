package main

import (
	"context"
	"diffharbor/cmd/diffharbor/tui"
	"diffharbor/internal/review"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"strconv"
	"testing"
	"time"
)

// reviewServer answers reviews with answer's result line and keeps what each sent of the last one; caps is GET /cli's.
func reviewServer(t *testing.T, caps string, answer func(n int) string) (target, *[]review.Earlier) {
	t.Helper()
	var got []review.Earlier
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/cli" {
			fmt.Fprint(w, caps)
			return
		}
		var e review.Earlier
		if n, _ := strconv.Atoi(r.URL.Query().Get("earlier")); n > 0 {
			b := make([]byte, n)
			if _, err := io.ReadFull(r.Body, b); err != nil {
				t.Error(err)
			}
			if err := json.Unmarshal(b, &e); err != nil {
				t.Error(err)
			}
		}
		_, _ = io.Copy(io.Discard, r.Body)
		got = append(got, e)
		fmt.Fprintln(w, answer(len(got)))
	}))
	t.Cleanup(srv.Close)
	return target{URL: srv.URL, Token: "t"}, &got
}

// branchRepo is a checkout on branch feat with a change, the working directory of the test.
func branchRepo(t *testing.T) {
	t.Helper()
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Chdir(t.TempDir())
	c := exec.Command("sh", "-c", `set -e; git init -q -b main; git config user.name t; git config user.email t@t
echo 1 > a.txt; echo 1 > b.txt; git add .; git commit -q -m base; git checkout -q -b feat; echo 2 > a.txt`)
	if out, err := c.CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
}

// The second review sends what the first left and the person did, follows the server's word on it, and is what show
// opens; without a change none runs, and --full runs one anyway.
func TestReviewAgain(t *testing.T) {
	branchRepo(t)
	ctx := context.Background()
	var meanwhile func()
	s, got := reviewServer(t, `{"api":1,"earlier":1}`, func(n int) string {
		if n == 3 {
			meanwhile()
		}
		if n == 1 {
			return `{"type":"result","result":{"summary":"All.","comments":[{"path":"a.txt","line":1,"severity":"major","title":"one"},{"path":"a.txt","line":2,"severity":"major","title":"two"},{"path":"a.txt","line":3,"severity":"minor","title":"three"}]},"carry":{"patches":{"a.txt":"1"},"files":1}}`
		}
		return `{"type":"result","result":{"summary":"Little.","comments":[{"path":"b.txt","line":1,"severity":"nit","title":"four"}]},"carry":{"patches":{"a.txt":"2"},"incremental":true,"files":1,"fixed":[0],"moved":{"1":{"path":"a.txt","line":7}}}}`
	})
	first, err := reviewOn(ctx, s, reviewOpts{}, nil)
	if err != nil || len(first.last.Findings) != 3 || (*got)[0].Patches != nil {
		t.Fatalf("%+v %v", first.last, err)
	}
	if again, err := reviewOn(ctx, s, reviewOpts{}, nil); err != nil || !again.same || len(*got) != 1 {
		t.Fatalf("nothing changed: %+v %v, %d reviews", again, err, len(*got))
	}
	first.last.Findings[2].State = tui.Skipped
	if err := saveReview(first.last, true); err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile("b.txt", []byte("2\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	second, err := reviewOn(ctx, s, reviewOpts{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if e := (*got)[1]; e.Head != first.last.Head || e.Patches["a.txt"] != "1" || len(e.Findings) != 3 || e.Findings[2].State != "declined" || e.Findings[0].State != "open" {
		t.Fatalf("sent %+v", e)
	}
	open, _ := second.last.Open()
	if len(open) != 2 || open[0].Title != "two" || open[0].Line != 7 || !open[0].Earlier || open[1].Title != "four" || open[1].Earlier || second.last.Settled() != 1 || second.last.Summary != "All." {
		t.Fatalf("%+v", second.last)
	}
	g, err := openRepo(ctx, ".")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(g.tmp)
	if last, err := lastReview(g.common, "feat"); err != nil || last == nil || !last.Time.Equal(second.last.Time) {
		t.Fatalf("%+v %v", last, err)
	}
	if last, err := lastReview(g.common, "main"); err != nil || last != nil {
		t.Fatalf("another branch's: %+v %v", last, err)
	}
	if err := saveReview(first.last, true); !errors.Is(err, errNewer) {
		t.Fatalf("the older review over the newer one: %v", err)
	}
	meanwhile = func() { // the person decides while it runs
		second.last.Findings[3].State = tui.Skipped
		second.last.Findings[1].State, second.last.Findings[1].Off = tui.Applied, 2
		if err := saveReview(second.last, true); err != nil {
			t.Error(err)
		}
	}
	third, err := reviewOn(ctx, s, reviewOpts{full: true}, nil)
	if err != nil || len(*got) != 3 || !(*got)[2].Full {
		t.Fatalf("--full: %v, %d reviews", err, len(*got))
	}
	if third.last.Findings[3].State != tui.Skipped {
		t.Fatalf("the decision is lost: %+v", third.last.Findings)
	}
	if f := third.last.Findings[1]; f.State != tui.Applied || f.Line+f.Off != 9 {
		t.Fatalf("a fix written meanwhile moved like its finding: %+v", f)
	}
	if e := (*got)[2]; e.Findings[0].State != "fixed" {
		t.Fatalf("a settled finding goes along as %q", e.Findings[0].State)
	}
}

// An older server gets no last review and answers without a carry: each review is a full one.
func TestReviewOlderServer(t *testing.T) {
	branchRepo(t)
	s, got := reviewServer(t, `{"api":1}`, func(int) string {
		return `{"type":"result","result":{"summary":"All.","comments":[{"path":"a.txt","line":1,"severity":"major","title":"one"}]}}`
	})
	for i := range 2 {
		if err := os.WriteFile("b.txt", []byte(strconv.Itoa(i+5)+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		r, err := reviewOn(context.Background(), s, reviewOpts{}, nil)
		if err != nil || len(r.last.Findings) != 1 || r.last.Patches != nil || r.last.Findings[0].Earlier {
			t.Fatalf("%+v %v", r.last, err)
		}
	}
	if len(*got) != 2 || (*got)[1].Findings != nil {
		t.Fatalf("%+v", *got)
	}
}

// Another server reviews the same tree again, all of it. Detached checkouts don't share a review.
func TestReviewElsewhere(t *testing.T) {
	branchRepo(t)
	ctx := context.Background()
	answer := func(int) string {
		return `{"type":"result","result":{"walkthrough":{"a.txt":"w"},"comments":[]},"carry":{"patches":{"a.txt":"1"},"files":1}}`
	}
	a, _ := reviewServer(t, `{"api":1,"earlier":1}`, answer)
	b, got := reviewServer(t, `{"api":1,"earlier":1}`, answer)
	for _, s := range []target{a, b} {
		if r, err := reviewOn(ctx, s, reviewOpts{}, nil); err != nil || r.same || r.last.Result.Walkthrough["a.txt"] != "w" {
			t.Fatalf("%+v %v", r, err)
		}
	}
	if len(*got) != 1 || (*got)[0].Head != "" {
		t.Fatalf("%+v", *got)
	}
	if err := os.WriteFile("a.txt", []byte("1\n"), 0o600); err != nil { // all reverted, on the other server
		t.Fatal(err)
	}
	if r, err := reviewOn(ctx, a, reviewOpts{}, nil); err != nil || r.last != nil {
		t.Fatalf("%+v %v", r, err)
	}
	g, err := openRepo(ctx, ".")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(g.tmp)
	if last, err := lastReview(g.common, g.branch(ctx)); err != nil || last == nil || last.Server != b.URL {
		t.Fatalf("a review went over to another server: %+v %v", last, err)
	}
	if err := os.WriteFile("a.txt", []byte("2\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, git := range []string{"git checkout -q --detach && git commit -qam a", "git commit -q --allow-empty -m b"} {
		if out, err := exec.Command("sh", "-c", git).CombinedOutput(); err != nil {
			t.Fatalf("%v: %s", err, out)
		}
		g, err := openRepo(ctx, ".")
		if err != nil {
			t.Fatal(err)
		}
		names = append(names, g.branch(ctx))
		os.RemoveAll(g.tmp)
	}
	if names[0] == names[1] {
		t.Fatal(names)
	}
}

// What was committed since is no longer uncommitted work, but not fixed either: the next review starts anew.
func TestReviewUncommitted(t *testing.T) {
	branchRepo(t)
	s, got := reviewServer(t, `{"api":1,"earlier":1}`, func(int) string {
		return `{"type":"result","result":{"comments":[{"path":"a.txt","line":1,"severity":"major","title":"one"}]},"carry":{"patches":{"a.txt":"1"},"files":1}}`
	})
	o := reviewOpts{uncommitted: true}
	if _, err := reviewOn(context.Background(), s, o, nil); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command("sh", "-c", "git commit -qam a && echo 3 > b.txt").CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	r, err := reviewOn(context.Background(), s, o, nil)
	if err != nil || len(*got) != 2 || (*got)[1].Findings != nil || len(r.last.Findings) != 1 {
		t.Fatalf("%+v %+v %v", *got, r.last, err)
	}
	if out, err := exec.Command("git", "commit", "-qam", "b").CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	if none, err := reviewOn(context.Background(), s, o, nil); err != nil || none.last != nil {
		t.Fatalf("%+v %v", none, err)
	}
	last, err := lastReview(r.last.Repo, "feat")
	if err != nil || last == nil || len(last.Findings) != 0 {
		t.Fatalf("all is committed, still open: %+v %v", last, err)
	}
}

// Reviews nobody opened for long go; a broken file is no reason to fail.
func TestOldReviews(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	r := &tui.Review{Repo: "r", Branch: "b", Scope: "branch", Time: time.Now()}
	if err := saveReview(r, false); err != nil {
		t.Fatal(err)
	}
	f, _ := reviewFile("r", "b", "branch")
	if fi, err := os.Stat(f); err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatal(fi, err)
	}
	broken, _ := reviewFile("r", "b", "uncommitted")
	if err := os.WriteFile(broken, []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	if last, err := lastReview("r", "b"); err != nil || last == nil {
		t.Fatal(last, err)
	}
	old := time.Now().Add(-keepReviews - time.Hour)
	if err := os.Chtimes(f, old, old); err != nil {
		t.Fatal(err)
	}
	if last, err := lastReview("r", "b"); err != nil || last != nil {
		t.Fatal(last, err)
	}
}

// A change that is gone leaves nothing open for show, only what the person decided. A save after the file was lost
// brings it back, a broken one is named as that.
func TestReviewChangeGone(t *testing.T) {
	branchRepo(t)
	ctx := context.Background()
	s, got := reviewServer(t, `{"api":1,"earlier":1}`, func(int) string {
		return `{"type":"result","result":{"comments":[{"path":"a.txt","line":1,"severity":"major","title":"one"},{"path":"a.txt","line":2,"severity":"major","title":"two"}]},"carry":{"patches":{"a.txt":"1"},"files":1}}`
	})
	r, err := reviewOn(ctx, s, reviewOpts{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	r.last.Findings[1].State = tui.Skipped
	f, err := reviewFile(r.last.Repo, r.last.Branch, r.last.Scope)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(f, []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := saveReview(r.last, true); err == nil || errors.Is(err, errNewer) {
		t.Fatalf("over a broken file: %v", err)
	}
	if err := os.Remove(f); err != nil {
		t.Fatal(err)
	}
	if err := saveReview(r.last, true); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile("a.txt", []byte("1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if none, err := reviewOn(ctx, s, reviewOpts{}, nil); err != nil || none.last != nil || len(*got) != 1 {
		t.Fatalf("%+v %v", none, err)
	}
	last, err := lastReview(r.last.Repo, "feat")
	if err != nil {
		t.Fatal(err)
	}
	if open, _ := last.Open(); len(open) != 0 || len(last.Findings) != 1 || last.Findings[0].State != tui.Skipped || last.Patches != nil {
		t.Fatalf("%+v", last)
	}
}
