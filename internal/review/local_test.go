package review

import (
	"context"
	"diffharbor/internal/diff"
	"diffharbor/internal/proc"
	"os/exec"
	"strings"
	"testing"
)

// The fork point lies past historyDepth on the base side: the shallow fetch finds no merge-base, unshallowing does.
// The diff leaves out what the base changed since.
func TestCheckout(t *testing.T) {
	defer func(pi bool) { proc.AsPi = pi }(proc.AsPi)
	proc.AsPi = false
	origin := t.TempDir()
	sh := func(script string) string {
		c := exec.Command("sh", "-c", "set -e\n"+script)
		c.Dir = origin
		c.Env = append(c.Environ(), "GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@t", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@t")
		var stderr strings.Builder
		c.Stderr = &stderr // git warnings stay out of the output (rev-parse)
		out, err := c.Output()
		if err != nil {
			t.Fatalf("%v: %s", err, stderr.String())
		}
		return strings.TrimSpace(string(out))
	}
	head := sh(`git init -q -b main
git config uploadpack.allowFilter true; git config uploadpack.allowAnySHA1InWant true # as GitHub and GitLab
git config maintenance.auto false; git config gc.auto 0 # no background rewrite of the commit graph while we fetch
echo 1 > a.txt; echo 1 > b.txt; git add .; git commit -q -m fork
git checkout -q -b pr; echo 2 > a.txt; git commit -q -am pr
git checkout -q main; echo 2 > b.txt; git commit -q -am base
i=0; while [ $i -lt 300 ]; do git commit -q --allow-empty -m $i; i=$((i+1)); done
git rev-parse pr`)
	sb := &proc.Sandbox{Dir: t.TempDir()}
	d, err := Checkout(context.Background(), sb, "file://"+origin, head, "refs/heads/main", "t")
	if err != nil {
		t.Fatal(err)
	}
	if p := diff.Paths(d); len(p) != 1 || p[0] != "a.txt" || !strings.Contains(d, "+2") {
		t.Fatalf("diff:\n%s", d)
	}
	// the base moved on: 300 empty commits, and the one before them changed b.txt
	if b := Behind(context.Background(), sb); len(b) != 301 || b[300].Subject != "base" || strings.Join(b[300].Paths, ",") != "b.txt" || len(b[0].Paths) > 0 {
		t.Fatalf("Behind: %d commits, last %+v", len(b), b[len(b)-1])
	}
	if m := Messages(context.Background(), sb); m != "- pr" {
		t.Fatalf("Messages: %q", m)
	}
	// a push on top: Since is its change only; a head it can't fetch, none
	next := sh("git checkout -q pr; echo 3 > b.txt; git commit -q -am push; git rev-parse HEAD")
	sb = &proc.Sandbox{Dir: t.TempDir()}
	if _, err := Checkout(context.Background(), sb, "file://"+origin, next, "refs/heads/main", "t"); err != nil {
		t.Fatal(err)
	}
	if d, err := Since(context.Background(), sb, head, "t"); err != nil || strings.Join(diff.Paths(d), ",") != "b.txt" || !strings.Contains(d, "+3") {
		t.Fatalf("Since:\n%s", d)
	}
	if d, err := Since(context.Background(), sb, strings.Repeat("ab", 20), "t"); d != "" || err != nil {
		t.Fatalf("Since an unknown head: %q", d)
	}
}

// A name git would quote (a quote, a tab) is the file's name as it is.
func TestChangesQuotedName(t *testing.T) {
	defer func(pi bool) { proc.AsPi = pi }(proc.AsPi)
	proc.AsPi = false
	sb := &proc.Sandbox{Dir: t.TempDir()}
	c := exec.Command("sh", "-c", `set -e
git init -q "$0"; cd "$0"
git commit -q --allow-empty -m base; git update-ref refs/base HEAD
echo 1 > 'a"b.txt'; printf 1 > "$(printf 'c\td.txt')"; echo 1 > e.txt; git add .; git commit -q -m pr`, sb.Repo())
	c.Env = append(c.Environ(), "GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@t", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@t")
	if out, err := c.CombinedOutput(); err != nil {
		t.Fatal(err, string(out))
	}
	if cs := Changes(context.Background(), sb); len(cs) != 1 || strings.Join(cs[0].Paths, ",") != "a\"b.txt,c\td.txt,e.txt" {
		t.Fatalf("Changes: %+v", cs)
	}
}

// Commits' prefetch brings every blob git log -p reads in one fetch: none is left for git to fetch one by one.
func TestPrefetch(t *testing.T) {
	defer func(pi bool) { proc.AsPi = pi }(proc.AsPi)
	proc.AsPi = false
	origin := t.TempDir()
	c := exec.Command("sh", "-c", `set -e
git init -q -b main
git config uploadpack.allowFilter true; git config uploadpack.allowAnySHA1InWant true
echo 0 > a.txt; echo 0 > b.txt; git add .; git commit -q -m base
git checkout -q -b pr
for i in 1 2 3 4 5; do echo a$i > a.txt; echo $i > c$i.txt; git add .; git commit -q -m $i; done
git rm -q b.txt; git commit -q -m rm; git rev-parse HEAD`)
	c.Dir = origin
	c.Env = append(c.Environ(), "GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@t", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@t")
	out, err := c.Output()
	if err != nil {
		t.Fatal(err)
	}
	sb := &proc.Sandbox{Dir: t.TempDir()}
	if _, err := Checkout(context.Background(), sb, "file://"+origin, strings.TrimSpace(string(out)), "refs/heads/main", "t"); err != nil {
		t.Fatal(err)
	}
	offline := func() error {
		_, err := proc.Run(sb.Command(context.Background(), sb.Repo(), []string{"GIT_NO_LAZY_FETCH=1"}, "git", "log", "-p", "refs/base..HEAD"))
		return err
	}
	if offline() == nil {
		t.Fatal("the checkout has every blob already: nothing to test")
	}
	prefetch(context.Background(), sb, "t", "refs/base..HEAD")
	if err := offline(); err != nil {
		t.Fatal(err)
	}
	if cs := Commits(context.Background(), sb, "t"); len(cs) != 6 || cs[0].Add != 2 || cs[5].Del != 1 {
		t.Fatalf("Commits: %+v", cs)
	}
}
