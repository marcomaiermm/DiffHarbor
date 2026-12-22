package main

import (
	"bufio"
	"bytes"
	"context"
	"diffharbor/internal/diff"
	"diffharbor/internal/proc"
	"diffharbor/internal/review"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestParseReview(t *testing.T) {
	o, err := parseReview([]string{"--base", "develop", "--agent"})
	if err != nil || o != (reviewOpts{base: "develop", format: "agent"}) {
		t.Fatalf("%+v %v", o, err)
	}
	if o, err := parseReview(nil); err != nil || o.format != "text" {
		t.Fatalf("defaults: %+v %v", o, err)
	}
	for _, args := range [][]string{{"--uncommitted", "--base", "main"}, {"--json", "--agent"}, {"main"}, {"--nope"}} {
		if _, err := parseReview(args); err == nil {
			t.Fatalf("%q: no error", args)
		}
	}
}

var result = review.Result{
	Summary: "Adds a cache.",
	Comments: []review.Comment{
		{Path: "b.go", Line: 9, Severity: "minor", Title: "Name", Body: "Say what it is."},
		{Path: "a.go", Line: 30, Severity: "nit", Title: "Typo", Body: "teh"},
		{Path: "a.go", Line: 12, Severity: "critical", Title: "Nil map", Body: "Writes to a nil map <panics>.", Fix: "m := map[string]int{}"},
		{Path: "b.go", Line: 3, Severity: "major", Title: "Leak", Body: "The file stays open."},
	},
	FollowUps: []review.Comment{{Path: "d.go", Line: 7, Severity: "major", Title: "Old race", Body: "Two writers."}},
	Failed:    []string{"c.go"},
}

// Text: the file with the worst finding first, in a file by severity; agent: the most severe first, then a summary
// line, each a JSON object with < as it is; json: the Result.
func TestShow(t *testing.T) {
	var b bytes.Buffer
	if err := show(&b, result, "text", false); err != nil {
		t.Fatal(err)
	}
	want := `Adds a cache.

a.go
  critical :12  Nil map
    Writes to a nil map <panics>.
    fix:
      m := map[string]int{}
  nit      :30  Typo
    teh

b.go
  major    :3  Leak
    The file stays open.
  minor    :9  Name
    Say what it is.

4 finding(s): 1 critical, 1 major, 1 minor, 1 nit

Out of scope, for an issue of its own:
  d.go :7  Old race
    Two writers.
Not reviewed, the review of their part failed: c.go
`
	if b.String() != want {
		t.Fatalf("text:\n%s", b.String())
	}

	b.Reset()
	if err := show(&b, result, "agent", false); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(b.String(), "nil map <panics>") {
		t.Fatalf("agent: escaped HTML: %s", b.String())
	}
	var got []map[string]any
	for sc := bufio.NewScanner(&b); sc.Scan(); {
		var m map[string]any
		if err := json.Unmarshal(sc.Bytes(), &m); err != nil {
			t.Fatalf("agent: %q: %v", sc.Text(), err)
		}
		got = append(got, m)
	}
	if len(got) != 5 || got[0]["severity"] != "critical" || got[0]["suggestion"] != "m := map[string]int{}" || got[1]["severity"] != "major" ||
		got[3]["path"] != "a.go" || got[3]["line"] != 30.0 || got[3]["suggestion"] != nil {
		t.Fatalf("agent findings: %v", got)
	}
	if s := got[4]; s["type"] != "summary" || s["findings"] != 4.0 || s["critical"] != 1.0 || s["nit"] != 1.0 || s["not_reviewed"].([]any)[0] != "c.go" {
		t.Fatalf("agent summary: %v", s)
	}

	b.Reset()
	var r review.Result
	if err := show(&b, result, "json", false); err != nil || json.Unmarshal(b.Bytes(), &r) != nil || len(r.Comments) != 4 || r.Summary != result.Summary {
		t.Fatalf("json: %v\n%s", err, b.String())
	}

	b.Reset()
	if err := show(&b, review.Result{}, "agent", false); err != nil || b.String() != `{"type":"summary","findings":0,"critical":0,"major":0,"minor":0,"nit":0}`+"\n" {
		t.Fatalf("agent, no findings: %q", b.String())
	}
}

// Claude Code's dir always, the dir agents share only where it exists.
func TestSkillInstall(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	if err := skillCmd([]string{"install"}); err != nil {
		t.Fatal(err)
	}
	if b, err := os.ReadFile(filepath.Join(home, ".claude/skills/diffharbor/SKILL.md")); err != nil || !strings.HasPrefix(string(b), "---\nname: diffharbor\n") {
		t.Fatalf("%v %q", err, b)
	}
	if _, err := os.Stat(filepath.Join(home, ".agents")); err == nil {
		t.Fatal("made ~/.agents")
	}
	if err := os.MkdirAll(filepath.Join(home, ".agents/skills"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := skillCmd([]string{"install"}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(home, ".agents/skills/diffharbor/SKILL.md")); err != nil {
		t.Fatal(err)
	}
}

// The binary is replaced only by one that matches checksums.txt.
func TestUpdate(t *testing.T) {
	asset := "diffharbor-" + runtime.GOOS + "-" + runtime.GOARCH
	bin, sums := "new binary", ""
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/checksums.txt":
			_, _ = w.Write([]byte(sums))
		case "/" + asset:
			_, _ = w.Write([]byte(bin))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	t.Setenv("DIFFHARBOR_DOWNLOAD", srv.URL)
	exe := filepath.Join(t.TempDir(), "diffharbor")
	if err := os.WriteFile(exe, []byte("old binary"), 0o755); err != nil {
		t.Fatal(err)
	}
	sums = sum([]byte("other")) + "  " + asset + "\n"
	if err := update(exe); err == nil {
		t.Fatal("a checksum mismatch updated")
	}
	sums = sum([]byte("x")) + "  diffharbor-plan9-mips\n" + sum([]byte(bin)) + "  " + asset + "\n"
	if err := update(exe); err != nil {
		t.Fatal(err)
	}
	if b, err := os.ReadFile(exe); err != nil || string(b) != bin {
		t.Fatalf("%q %v", b, err)
	}
	if fi, err := os.Stat(exe); err != nil || fi.Mode().Perm() != 0o755 {
		t.Fatalf("mode: %v", err)
	}
}

// A review's scopes: the branch since its merge-base with origin's default branch, or only what isn't committed,
// each with the work tree as it is, untracked files too, ignored ones not. The checkout is only read, also when it's
// a linked worktree whose objects live in another checkout. The server's first bundle of a repo needs the history,
// its next ones only what came since the base; the server's checkout is the snapshot.
func TestSnapshot(t *testing.T) {
	defer func(pi bool) { proc.AsPi = pi }(proc.AsPi)
	proc.AsPi = false
	dir := t.TempDir()
	c := exec.Command("sh", "-c", `set -e
git init -q -b main up; cd up
echo 1 > a.txt; echo keep > .env.example; echo '.env*' > .gitignore; git add a.txt .gitignore; git add -f .env.example
git commit -q -m base; cd ..
git clone -q up src; cd src
git checkout -q -b feat; echo 1 > b.txt; git add b.txt; git commit -q -m b
git worktree add -q -b wt ../wt
echo 2 >> a.txt; echo 1 > c.txt; echo secret > .env; echo staged > e.txt; git add e.txt
echo 'loc*' > '../excl '; git config core.excludesFile "$PWD/../excl "; echo x > local.txt # the checkout's own ignore file, its path as it is
cd ../wt; echo 1 > d.txt
chmod -R a-w ../up ../src ../wt`)
	c.Dir = dir
	c.Env = append(c.Environ(), "GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@t", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@t")
	if out, err := c.CombinedOutput(); err != nil {
		t.Fatal(err, string(out))
	}
	t.Cleanup(func() { _ = exec.Command("chmod", "-R", "u+w", dir).Run() })
	ctx := context.Background()
	cache := filepath.Join(t.TempDir(), "cli.git") // the server's, kept from review to review
	for i, tc := range []struct {
		src, ref    string
		uncommitted bool
		name, paths string
		history     bool // the server lacks the base: the first review
	}{
		{"src", "", false, "origin/main", "a.txt,b.txt,c.txt,e.txt", true},
		{"src", "main", false, "main", "a.txt,b.txt,c.txt,e.txt", false},
		{"src", "", true, "HEAD", "a.txt,c.txt,e.txt", false}, // HEAD came with the first
		{"wt", "", false, "origin/main", "b.txt,d.txt", false},
	} {
		g, err := openRepo(ctx, filepath.Join(dir, tc.src))
		if err != nil {
			t.Fatal(err)
		}
		defer os.RemoveAll(g.tmp)
		base, name, err := g.base(ctx, tc.ref, tc.uncommitted)
		if err != nil || name != tc.name {
			t.Fatalf("%+v: base %s %v", tc, name, err)
		}
		snap, n, err := g.snapshot(ctx, base)
		if err != nil || n != len(strings.Split(tc.paths, ",")) {
			t.Fatalf("%+v: %d files, %v", tc, n, err)
		}
		d, err := unbundle(ctx, t, g, cache, base, snap, false)
		if tc.history != errors.Is(err, review.ErrNeedHistory) {
			t.Fatalf("%+v: thin bundle: %v", tc, err)
		}
		if tc.history {
			d, err = unbundle(ctx, t, g, cache, base, snap, true)
		}
		if err != nil {
			t.Fatalf("%+v: %v", tc, err)
		}
		if p := strings.Join(diff.Paths(d), ","); p != tc.paths {
			t.Fatalf("%d %+v: diff of %s, want %s:\n%s", i, tc, p, tc.paths, d)
		}
	}
	if out, err := exec.Command("git", "-C", filepath.Join(dir, "src"), "status", "--porcelain").Output(); err != nil || string(out) != " M a.txt\nA  e.txt\n?? c.txt\n" {
		t.Fatalf("the checkout changed: %q %v", out, err)
	}
	if g, _ := openRepo(ctx, filepath.Join(dir, "src")); g.name() != "local/src" {
		t.Fatalf("name %q", g.name())
	}
}

// unbundle sends g's snapshot as send would, to review.Unbundle on cache, and returns the server's diff.
func unbundle(ctx context.Context, t *testing.T, g repo, cache, base, snap string, full bool) (string, error) {
	args := []string{"bundle", "create", "-q", filepath.Join(g.tmp, "b"), snapRef}
	if !full {
		args = append(args, "^"+base)
	}
	if _, err := g.git(ctx, g.env(), args...); err != nil {
		t.Fatal(err)
	}
	sb := &proc.Sandbox{Dir: t.TempDir()}
	return review.Unbundle(ctx, sb, cache, filepath.Join(g.tmp, "b"), base, snap)
}

// The server's name of a repo: its origin's host and path, without user or .git.
func TestRepoName(t *testing.T) {
	for origin, want := range map[string]string{
		"https://github.com/o/r.git":             "github.com/o/r",
		"https://x:tok@gitlab.example.com/g/s/r": "gitlab.example.com/g/s/r",
		"git@github.com:o/r.git":                 "github.com/o/r",
		"ssh://git@git.example.dev:2222/o/r.git": "git.example.dev:2222/o/r",
		"":                                       "local/my-dir",
	} {
		if got := (repo{origin: origin, top: "/x/my dir"}).name(); got != want {
			t.Errorf("%q: %q, want %q", origin, got, want)
		}
	}
}
