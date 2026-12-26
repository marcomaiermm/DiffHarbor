package review

import (
	"context"
	"diffharbor/internal/diff"
	"diffharbor/internal/proc"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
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

// What the last review left goes where a PR's threads go: open ones at their line of now, the settled ones apart, and
// an open one whose file left the change counts as fixed.
func TestEarlier(t *testing.T) {
	at := func(path, title string, line int) Comment {
		return Comment{Path: path, Line: line, Title: title, Fix: "code"}
	}
	e := Earlier{Patches: map[string]string{"a.go": "1", "gone.go": "1"}, Findings: []Past{
		{at("a.go", "open", 5), "open"},
		{at("gone.go", "left", 1), "open"},
		{at("a.go", "done", 9), "fixed"},
		{at("a.go", "no", 9), "declined"},
		{at("a.go", "later", 9), "followup"},
		{at("a.go", "stays", 1), "open"},
	}}
	moved := func(p string, l int) (string, int) {
		if l == 5 {
			return p, 8
		}
		return p, l
	}
	var in Input
	var c Carry
	prior, addressed := e.earlier(&in, map[string]string{"a.go": "2"}, moved, true, &c)
	if !slices.Equal(prior, []int{0, 5}) || !slices.Equal(addressed, []int{2}) || !slices.Equal(c.Fixed, []int{1}) {
		t.Fatal(prior, addressed, c.Fixed)
	}
	if len(c.Moved) != 1 || c.Moved[0] != (Place{"a.go", 8}) || in.Prior[0].Line != 8 || in.Prior[0].Fix != "" {
		t.Fatal(c.Moved, in.Prior)
	}
	if len(in.Closed) != 1 || in.Closed[0].Title != "no" || len(in.Noted) != 1 || in.Noted[0].Title != "later" {
		t.Fatal(in.Closed, in.Noted)
	}

	// without the snapshot nothing says that a file is gone
	c = Carry{}
	if e.earlier(&Input{}, map[string]string{"a.go": "2"}, moved, false, &c); c.Fixed != nil {
		t.Fatal(c.Fixed)
	}

	// past the cap the settled ones stay out of the prompts first, all keep their places
	many := Earlier{Findings: []Past{{at("a.go", "open", 5), "open"}}}
	for range maxEarlier {
		many.Findings = append(many.Findings, Past{at("a.go", "done", 5), "fixed"})
	}
	in, c = Input{}, Carry{}
	prior, addressed = many.earlier(&in, nil, moved, true, &c)
	if !slices.Equal(prior, []int{0}) || len(addressed) != maxEarlier-1 || addressed[0] != 2 || len(c.Moved) != maxEarlier+1 {
		t.Fatal(prior, addressed, len(c.Moved))
	}
}

// A file no review has read is new as a whole, also when another one changed since or only a part of it.
func TestNear(t *testing.T) {
	file := func(p string) string {
		return "diff --git a/" + p + " b/" + p + "\n--- a/" + p + "\n+++ b/" + p + "\n@@ -1 +1,2 @@\n+x\n y\n"
	}
	more := strings.Replace(file("b.go"), "@@ -1 +1,2 @@", "@@ -30 +31,2 @@", 1)
	near := Earlier{Unread: []string{"a.go", "b.go", "d.go"}}.near(more, file("a.go")+file("b.go")+file("d.go")+file("e.go"), map[string]bool{"a.go": true, "b.go": true, "e.go": true})
	if !near["a.go:1"] || !near["b.go:2"] || !near["b.go:31"] || near["d.go:1"] || near["e.go:1"] {
		t.Fatal(near)
	}
	near = Earlier{Unread: []string{"old.go"}}.near("diff --git a/old.go b/new.go\nsimilarity index 100%\nrename from old.go\nrename to new.go\n", file("new.go"), map[string]bool{"new.go": true})
	if !near["new.go:1"] {
		t.Fatal("a file lost that it is unread with its name")
	}
	var c Carry
	c.reviewed(Earlier{Patches: map[string]string{"a.go": "1", "b.go": "1"}}, map[string]string{"a.go": "1", "b.go": "2", "c.go": "3", "d.go": "4"}, []string{"a.go", "c.go"}, []string{"a.go"})
	if !slices.Equal(c.Unread, []string{"a.go", "b.go", "d.go"}) {
		t.Fatal(c.Unread)
	}
}

// The CLI's second review of a branch: it reads the file that changed since only, settles the open finding the change
// fixed, moves the one below it, leaves out what lies off the change, and a third one with nothing new runs no pass.
func TestLocalAgain(t *testing.T) {
	defer func(pi bool) { proc.AsPi = pi }(proc.AsPi)
	proc.AsPi = false
	src, cache := t.TempDir(), filepath.Join(t.TempDir(), "c.git")
	sh := func(script string) string {
		c := exec.Command("sh", "-c", "set -e\n"+script)
		c.Dir = src
		c.Env = append(c.Environ(), "GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@t", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@t")
		out, err := c.Output()
		if err != nil {
			t.Fatal(err)
		}
		return strings.TrimSpace(string(out))
	}
	base := sh("git init -q -b diffharbor; echo x > z.md; git add .; git commit -q -m base; git rev-parse HEAD")
	f := &fakeAgent{}
	var steps []string
	run := func(e Earlier) (Result, Carry, string) {
		t.Helper()
		head := sh("git add .; git commit -q --allow-empty -m snap; git bundle create -q ../b refs/heads/diffharbor; git rev-parse HEAD")
		sb := &proc.Sandbox{Dir: t.TempDir()}
		d, err := Unbundle(context.Background(), sb, cache, filepath.Join(src, "..", "b"), base, head)
		if err != nil {
			t.Fatal(err)
		}
		read := func(p string) ([]byte, error) { return os.ReadFile(filepath.Join(sb.Repo(), p)) }
		r, c, _, err := local(context.Background(), Input{Sandbox: sb, Agent: f}, sb.Repo(), d, read, false, nil, e, func(s string) { steps = append(steps, s) })
		if err != nil {
			t.Fatal(err)
		}
		return r, c, head
	}
	line := func(n int, to string) { // in a.md; sed -i differs on macOS
		t.Helper()
		f := filepath.Join(src, "a.md")
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		ls := strings.Split(string(b), "\n")
		ls[n-1] = to
		if err := os.WriteFile(f, []byte(strings.Join(ls, "\n")), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	const keep = `{"verdicts":[{"i":0,"keep":true,"evidence":"seen","trigger":"x"},{"i":1,"keep":true,"evidence":"seen","trigger":"x"}],"fixed":[0]}`
	sh("seq 1 40 > a.md; seq 1 9 > b.md; echo c > c.md; echo d > d.md; echo e > e.md")
	f.replies = map[string][]string{"review": {`{"summary":"s","comments":[{"path":"a.md","line":3,"severity":"major","title":"first","body":"b"},{"path":"a.md","line":30,"severity":"major","title":"second","body":"b"}]}`}, "verify": {keep}}
	r, c, head := run(Earlier{})
	if len(r.Comments) != 2 || c.Incremental || c.Files != 5 || len(c.Patches) != 5 {
		t.Fatalf("%+v %+v", r.Comments, c)
	}

	if !slices.Equal(steps, []string{StepAll, "reading the change", "checking 2 finding(s) against the code"}) {
		t.Fatalf("steps %q", steps)
	}
	steps = nil

	e := Earlier{Head: head, Patches: c.Patches}
	for _, f := range r.Comments {
		e.Findings = append(e.Findings, Past{f, "open"})
	}
	slices.SortFunc(e.Findings, func(a, b Past) int { return a.Comment.Line - b.Comment.Line })
	line(3, "three\nnew")
	f.calls = nil
	f.replies = map[string][]string{"review": {`{"summary":"t","fixed":[0],"comments":[{"path":"a.md","line":4,"severity":"minor","title":"on it","body":"b"},{"path":"a.md","line":20,"severity":"minor","title":"off it","body":"b"}]}`}, "verify": {keep}}
	r, c, head = run(e)
	if len(r.Comments) != 1 || r.Comments[0].Title != "on it" || !c.Incremental || c.Files != 1 || !slices.Equal(c.Fixed, []int{0}) || c.Moved[1] != (Place{"a.md", 31}) {
		t.Fatalf("%+v %+v", r.Comments, c)
	}
	if steps[0] != "running the checks, then reading 1 changed file(s) of 5" {
		t.Fatalf("steps %q", steps)
	}
	if strings.Contains(f.tasks["review"], "b.md\n@@") {
		t.Fatal("the review read a file that didn't change")
	}
	if d := f.tasks["review"]; !strings.Contains(d, "+new") || strings.Contains(d, "+40\n") || !strings.Contains(d, "Reviewed before") {
		t.Fatal("not only what changed since:", d)
	}

	// fixed in one place and there anew in another, in the same words
	again := Earlier{Head: head, Patches: c.Patches, Findings: []Past{{Comment{Path: "a.md", Line: 4, Severity: "major", Title: "on it", Body: "b"}, "open"}}}
	line(10, "ten")
	f.replies = map[string][]string{"review": {`{"summary":"t","fixed":[0],"comments":[{"path":"a.md","line":10,"severity":"major","title":"on it","body":"b"}]}`}, "verify": {`{"verdicts":[{"i":0,"keep":true,"evidence":"seen","trigger":"x"}],"fixed":[0]}`}}
	r, c, head = run(again)
	if len(r.Comments) != 1 || !slices.Equal(c.Fixed, []int{0}) {
		t.Fatalf("%+v %+v", r.Comments, c)
	}

	// still open and there in a second place, in the same words: both count
	again = Earlier{Head: head, Patches: c.Patches, Findings: []Past{{Comment{Path: "a.md", Line: 4, Severity: "major", Title: "on it", Body: "b"}, "open"}}}
	line(35, "x")
	f.replies = map[string][]string{"review": {`{"summary":"t","comments":[{"path":"a.md","line":35,"severity":"major","title":"on it","body":"b"},{"path":"a.md","line":5,"severity":"major","title":"On it","body":"b"}]}`}, "verify": {keep}}
	r, c, head = run(again)
	if len(r.Comments) != 1 || r.Comments[0].Line != 35 {
		t.Fatalf("%+v %+v", r.Comments, c)
	}

	// a pass of its own settles them: the reviewer says nothing about them, and gets only the one still open as such
	again = Earlier{Head: head, Patches: c.Patches, Findings: []Past{
		{Comment{Path: "a.md", Line: 4, Severity: "major", Title: "one", Body: "b"}, "open"}, {Comment{Path: "a.md", Line: 35, Severity: "major", Title: "two", Body: "b"}, "open"},
	}}
	line(35, "y")
	f.replies = map[string][]string{
		"settle": {`{"findings":[{"i":0,"why":"w","at":"a.md:4","fixed":false},{"i":1,"why":"w","at":"a.md:35","fixed":true}]}`},
		"review": {`{"summary":"t","comments":[]}`},
	}
	_, c, head = run(again)
	if !slices.Equal(c.Fixed, []int{1}) || !strings.Contains(f.tasks["settle"], "+y") {
		t.Fatalf("%+v %s", c, f.tasks["settle"])
	}
	if open, fixed, _ := strings.Cut(f.tasks["review"], "## Earlier findings, fixed"); !strings.Contains(open, "· one") || strings.Contains(open, "· two") || !strings.Contains(fixed, "· two") {
		t.Fatal(f.tasks["review"])
	}

	// a reviewer sees the settled one still happen: it stays open, though it is minor, off the change and behind another
	// one on its line
	again = Earlier{Head: head, Patches: c.Patches, Findings: []Past{{Comment{Path: "a.md", Line: 5, Severity: "minor", Title: "two", Body: "b"}, "open"}}}
	line(35, "yy")
	f.replies = map[string][]string{
		"settle": {`{"findings":[{"i":0,"why":"w","at":"a.md:5","fixed":true}]}`},
		"review": {`{"summary":"t","comments":[{"path":"a.md","line":5,"severity":"major","title":"new","body":"other"},{"path":"a.md","line":5,"severity":"minor","title":"two","body":"b","again":0}]}`},
		"verify": {strings.Replace(keep, `"fixed":[0]`, `"fixed":[]`, 1)},
	}
	if _, c, head = run(again); len(c.Fixed) > 0 {
		t.Fatalf("%+v", c)
	}

	// a file with a change no review has read is read whole
	line(35, "z")
	f.replies = map[string][]string{"review": {`{"summary":"t","comments":[]}`}}
	_, c, head = run(Earlier{Head: head, Patches: c.Patches, Unread: []string{"a.md"}})
	if d := f.tasks["review"]; !strings.Contains(d, "+z") || !strings.Contains(d, "+1\n") || strings.Contains(d, "Reviewed before") {
		t.Fatal("an unread file cut:", d)
	}

	// after a rebase what changed since is the base's too: read whole
	base = sh("git checkout -q -b up " + base + "; echo u > u.md; git add .; git commit -q -m up; git checkout -q diffharbor; git rebase -q up; git rev-parse up")
	line(36, "r")
	f.replies = map[string][]string{"review": {`{"summary":"t","comments":[]}`}}
	_, c, head = run(Earlier{Head: head, Patches: c.Patches})
	if d := f.tasks["review"]; !c.Incremental || !strings.Contains(d, "+r") || !strings.Contains(d, "+1\n") || strings.Contains(d, "Reviewed before") {
		t.Fatal("cut after a rebase:", d)
	}

	all := c.Patches
	f.calls = nil
	if r, c, _ = run(Earlier{Head: head, Patches: c.Patches}); len(f.calls) != 0 || len(r.Comments) != 0 || len(c.Patches) != 5 {
		t.Fatal(f.calls, r.Comments, c)
	}

	// a file of the base deleted since, and nothing else
	if err := os.Remove(filepath.Join(src, "z.md")); err != nil {
		t.Fatal(err)
	}
	f.replies = map[string][]string{"review": {`{"summary":"t","comments":[]}`}}
	if _, c, head = run(Earlier{Head: head, Patches: all}); !c.Incremental || c.Files != 1 || !strings.Contains(f.tasks["review"], "1 file(s) deleted: z.md") {
		t.Fatalf("%+v %s", c, f.tasks["review"])
	}
	// deleted before the last review, whose part for it failed: looked for again, and then done
	f.tasks = nil
	f.replies = map[string][]string{"review": {`{"summary":"t","comments":[]}`}}
	if _, c, _ = run(Earlier{Head: head, Patches: all, Unread: []string{"z.md"}}); !strings.Contains(f.tasks["review"], "1 file(s) deleted: z.md") || len(c.Unread) > 0 {
		t.Fatalf("%+v %s", c, f.tasks["review"])
	}

	// the cache lost the snapshot: nothing says where the findings are now, so all of it is read
	f.replies = map[string][]string{"review": {`{"summary":"t","comments":[]}`}}
	if _, c, _ = run(Earlier{Head: strings.Repeat("0", 40), Patches: all}); c.Incremental || c.Files != 6 {
		t.Fatalf("%+v", c)
	}

	// too large for one part: what is left out isn't reviewed, and says so
	for _, p := range []string{"review.json", "x.go", "y.go"} {
		text := `{"max_parts": 1}`
		if p != "review.json" {
			text = strings.Repeat("// a line of a large file\n", 2000)
		}
		if err := os.WriteFile(filepath.Join(src, p), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	f.replies = map[string][]string{"review": {`{"summary":"t","comments":[]}`}}
	if r, c, _ = run(Earlier{}); !slices.Contains(r.Failed, "y.go") || !slices.Contains(c.Unread, "y.go") || slices.Contains(c.Unread, "x.go") {
		t.Fatal(r.Failed, c.Unread)
	}

	// two parts and one fails: perhaps the one that was to look for uses of the deleted file
	if err := os.Remove(filepath.Join(src, "review.json")); err != nil {
		t.Fatal(err)
	}
	f.replies = map[string][]string{"review1": {`{"summary":"t","comments":[]}`}}
	if r, c, _ = run(Earlier{}); !slices.Equal(r.Failed, []string{"y.go"}) || !slices.Contains(c.Unread, "z.md") {
		t.Fatal(r.Failed, c.Unread)
	}
}
