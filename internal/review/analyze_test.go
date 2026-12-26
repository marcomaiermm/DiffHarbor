package review

import (
	"context"
	"diffharbor/internal/proc"
	"encoding/json"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
)

// fakeAgent answers each pass from a queue of replies per pass name and records the passes it ran.
type fakeAgent struct {
	mu       sync.Mutex // parts run at once
	replies  map[string][]string
	calls    []string
	systems  map[string]string // the last system prompt per pass name
	tasks    map[string]string // the last task per pass name
	cont     [][2]string       // the name and system prompt of each Continue
	contTask map[string]string // the last task per Continue's pass name
	panics   []string          // the passes whose Run panics
}

func (f *fakeAgent) reply(name string) (string, error) {
	q := f.replies[name]
	if len(q) == 0 {
		return "", nil
	}
	f.replies[name] = q[1:]
	return q[0], nil
}

func (f *fakeAgent) Run(_ context.Context, _ *proc.Sandbox, name, system, task, _, _ string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.systems == nil {
		f.systems = map[string]string{}
	}
	f.systems[name] = system
	f.calls = append(f.calls, name)
	if f.tasks == nil {
		f.tasks = map[string]string{}
	}
	f.tasks[name] = task
	if slices.Contains(f.panics, name) {
		panic("boom")
	}
	return f.reply(name)
}

// Continue answers a second look from name+" again", with nothing more found when none is queued.
func (f *fakeAgent) Continue(_ context.Context, _ *proc.Sandbox, name, system, task, _ string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.cont = append(f.cont, [2]string{name, system})
	if f.contTask == nil {
		f.contTask = map[string]string{}
	}
	f.contTask[name] = task
	if strings.HasPrefix(task, repeatsTask[:30]) {
		f.calls = append(f.calls, name+" repeats")
		return f.reply(name + " repeats")
	}
	if task != againTask {
		f.calls = append(f.calls, name+" repair")
		return f.reply(name)
	}
	f.calls = append(f.calls, name+" again")
	if len(f.replies[name+" again"]) == 0 {
		return `{"summary":"","comments":[]}`, nil
	}
	return f.reply(name + " again")
}

// Resume answers the re-check of unshown steps from name+" recheck".
func (f *fakeAgent) Resume(_ context.Context, _ *proc.Sandbox, name, system, _, _ string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.cont = append(f.cont, [2]string{name, system})
	f.calls = append(f.calls, name+" recheck")
	return f.reply(name + " recheck")
}

// A panic in a pass or a part fails that part, with its stack: the server and the other parts go on, and the slot the
// verify pass held is free again.
func TestAnalyzePanic(t *testing.T) {
	const (
		md      = "diff --git a/a.md b/a.md\n--- a/a.md\n+++ b/a.md\n@@ -1 +1,2 @@\n x\n+y\n"
		finding = `{"summary":"s","comments":[{"path":"a.md","line":1,"severity":"major","title":"t","body":"b"}]}`
		keep    = `{"verdicts":[{"i":0,"keep":true}]}`
	)
	dir := t.TempDir()
	os.MkdirAll(filepath.Join(dir, "repo"), 0o755)
	os.WriteFile(filepath.Join(dir, "repo", "a.md"), []byte("x\ny\n"), 0o644)
	// two verify passes: with their slots kept, part 3's verify would wait forever once it comes after them
	f := &fakeAgent{panics: []string{"verify1", "verify2"}, replies: map[string][]string{"review1": {finding}, "review2": {finding}, "review3": {finding}, "verify3": {keep}}}
	r, stats, err := Analyze(context.Background(), Input{Agent: f, Sandbox: &proc.Sandbox{Dir: dir}, Parts: []string{md, md, md}})
	if err != nil || len(r.Failed) != 2 || len(r.Comments) != 1 || !strings.HasSuffix(stats, "part 1 failed · part 2 failed") {
		t.Fatalf("verify passes panic: %v %q %+v", err, stats, r)
	}
	f = &fakeAgent{panics: []string{"review"}, replies: map[string][]string{}}
	_, _, err = Analyze(context.Background(), Input{Agent: f, Sandbox: &proc.Sandbox{Dir: dir}, Parts: []string{md}})
	if err == nil || !strings.Contains(err.Error(), "panic: boom") || !strings.Contains(err.Error(), "runtime/debug.Stack") {
		t.Fatalf("a whole diff's pass panics: %v", err)
	}
}

func TestAnalyze(t *testing.T) {
	const (
		finding = `{"summary":"s","comments":[{"path":"a.md","line":1,"severity":"major","title":"t","body":"b"}]}`
		keep    = `{"verdicts":[{"i":0,"keep":true,"line":2,"evidence":"seen","trigger":"a.md:1 reads it"}]}`
		drop    = `{"verdicts":[{"i":0,"keep":false,"evidence":"handled"}]}`
	)
	const md = "diff --git a/a.md b/a.md\n--- a/a.md\n+++ b/a.md\n@@ -1 +1,2 @@\n x\n+y\n"
	run := func(replies map[string][]string, s Settings, parts ...string) (Result, string, []string) {
		t.Helper()
		dir := t.TempDir()
		if err := os.MkdirAll(filepath.Join(dir, "repo"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "repo", "a.md"), []byte("x\ny\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		f := &fakeAgent{replies: replies}
		if len(parts) == 0 {
			parts = []string{md}
		}
		r, stats, err := Analyze(context.Background(), Input{Agent: f, Sandbox: &proc.Sandbox{Dir: dir}, Title: "t", Settings: s, Parts: parts})
		if err != nil {
			t.Fatal(err)
		}
		for _, c := range f.cont { // a repair, a second look or a repeat check keeps its pass' system prompt
			if c[1] != f.systems[c[0]] {
				t.Errorf("%s: system prompt differs from Run's", c[0])
			}
		}
		return r, stats, f.calls
	}

	r, stats, calls := run(map[string][]string{"review": {finding}, "verify": {keep}}, Settings{})
	if len(r.Comments) != 1 || r.Comments[0].Line != 2 || !strings.HasPrefix(r.Comments[0].Prompt(), "In a.md around line 2: t") ||
		!strings.Contains(r.Comments[0].Body, "_Verified:_ seen") || r.Comments[0].Evidence != "seen" || !strings.HasSuffix(stats, "1/1 verified") ||
		strings.Join(calls, ",") != "review,review again,verify" {
		t.Fatalf("kept: %+v %q %v", r.Comments, stats, calls)
	}

	r, stats, calls = run(map[string][]string{"review": {"still exploring", finding}, "verify": {drop}}, Settings{})
	if len(r.Comments) != 0 || !strings.HasSuffix(stats, "0/1 verified") || strings.Join(calls, ",") != "review,review repair,review again,verify" {
		t.Fatalf("repaired, dropped: %+v %q %v", r.Comments, stats, calls)
	}

	r, stats, calls = run(map[string][]string{"review": {finding}, "verify": {"no", "still no"}}, Settings{})
	if len(r.Comments) != 1 || r.Comments[0].Evidence != "" || !strings.HasSuffix(stats, "unverified") || strings.Join(calls, ",") != "review,review again,verify,verify repair" {
		t.Fatalf("unverified: %+v %q %v", r.Comments, stats, calls)
	}

	r, _, calls = run(map[string][]string{"review": {finding}}, Settings{pkgSettings: pkgSettings{MinSeverity: "critical"}})
	if len(r.Comments) != 0 || strings.Join(calls, ",") != "review,review again" {
		t.Fatalf("below min_severity skips verify: %+v %v", r.Comments, calls)
	}

	// The profile folds by the file the verifier settled on; min_severity drops a nit before verify.
	quiet, _ := LoadSettings(`{"profile":"quiet"}`)
	nit := `{"summary":"s","comments":[{"path":"a.md","line":1,"severity":"minor","title":"m","body":"b"},{"path":"a.md","line":2,"severity":"nit","title":"n","body":"b"}]}`
	r, _, _ = run(map[string][]string{"review": {nit}, "verify": {`{"verdicts":[{"i":0,"keep":true},{"i":1,"keep":true}]}`}}, quiet)
	if len(r.Comments) != 2 || !r.Comments[0].Fold || !r.Comments[1].Fold {
		t.Fatalf("quiet folds: %+v", r.Comments)
	}
	r, _, _ = run(map[string][]string{"review": {nit}, "verify": {`{"verdicts":[{"i":0,"keep":true},{"i":1,"keep":true}]}`}}, Settings{})
	if len(r.Comments) != 2 || r.Comments[0].Fold || !r.Comments[1].Fold {
		t.Fatalf("chill folds nits: %+v", r.Comments)
	}
	r, _, calls = run(map[string][]string{"review": {strings.Replace(nit, `"minor"`, `"nit"`, 1)}}, Settings{pkgSettings: pkgSettings{MinSeverity: "minor"}})
	if len(r.Comments) != 0 || strings.Join(calls, ",") != "review,review again" {
		t.Fatalf("min_severity minor drops nits: %+v %v", r.Comments, calls)
	}

	// The second look's findings are verified with the first's, one per line, most severe first.
	r, _, calls = run(map[string][]string{
		"review":       {finding},
		"review again": {`{"summary":"","comments":[{"path":"a.md","line":2,"severity":"critical","title":"c","body":"b"},{"path":"a.md","line":1,"severity":"minor","title":"m","body":"b"}]}`},
		"verify":       {`{"verdicts":[{"i":0,"keep":true,"trigger":"a.md:1"},{"i":1,"keep":true,"trigger":"a.md:2"},{"i":2,"keep":true}]}`},
	}, Settings{})
	if len(r.Comments) != 2 || r.Comments[0].Severity != "critical" || r.Comments[1].Severity != "major" || strings.Join(calls, ",") != "review,review again,verify" {
		t.Fatalf("second look: %+v %v", r.Comments, calls)
	}

	// A further finder, without a second look: its findings verified with the first's, the first's summary. A failed
	// first one leaves the other standing.
	no := false
	r, _, calls = run(map[string][]string{
		"review": {finding}, "review.2": {`{"summary":"x","comments":[{"path":"a.md","line":2,"severity":"minor","title":"m","body":"b"}]}`},
		"verify": {`{"verdicts":[{"i":0,"keep":true},{"i":1,"keep":true}]}`},
	}, Settings{Passes: []Pass{{}, {Again: &no}}})
	slices.Sort(calls)
	if len(r.Comments) != 2 || r.Summary != "s" || strings.Join(calls, ",") != "review,review again,review.2,verify" {
		t.Fatalf("passes: %+v %q %v", r.Comments, r.Summary, calls)
	}
	r, _, calls = run(map[string][]string{"review": {"x", "y"}, "review.2": {finding}, "verify": {keep}}, Settings{Passes: []Pass{{}, {}}})
	slices.Sort(calls)
	if len(r.Comments) != 1 || strings.Join(calls, ",") != "review,review repair,review.2,review.2 again,verify" {
		t.Fatalf("first pass failed: %+v %v", r.Comments, calls)
	}

	// Open earlier findings reach the verifier, numbered past the rest, so it can drop a repeat in other words; a
	// claimed fixed one stays in its own list.
	f := &fakeAgent{replies: map[string][]string{"review": {`{"summary":"","comments":[{"path":"a.md","line":2,"severity":"minor","title":"t","body":"b"}],"fixed":[1]}`}}}
	prior := []Comment{{Path: "a.md", Line: 1, Body: "open race"}, {Path: "a.md", Line: 1, Body: "gone"}} // threads carry no title
	if _, _, err := Analyze(context.Background(), Input{Agent: f, Sandbox: &proc.Sandbox{Dir: t.TempDir()}, Parts: []string{md}, Prior: prior}); err != nil {
		t.Fatal(err)
	}
	if v := f.tasks["verify"]; !strings.Contains(v, "## Earlier findings, still open (posted already: no verdicts for these)\n\n### 3 · a.md:1\n\nopen race") ||
		strings.Count(v, "gone") != 1 {
		t.Fatalf("verify task: %q", v)
	}

	// A claimed fix the verifier rejects leaves its thread open: a kept finding repeating it is dropped, asked in the
	// verify session. A confirmed fix asks nothing; a failed answer keeps the finding.
	fixedRun := func(replies map[string][]string) (Result, []string) {
		t.Helper()
		replies["review"] = []string{`{"summary":"","comments":[{"path":"a.md","line":2,"severity":"minor","title":"t","body":"b"}],"fixed":[0]}`}
		f := &fakeAgent{replies: replies}
		r, _, err := Analyze(context.Background(), Input{Agent: f, Sandbox: &proc.Sandbox{Dir: t.TempDir()}, Parts: []string{md}, Prior: []Comment{{Path: "a.md", Line: 1, Body: "race"}}})
		if err != nil {
			t.Fatal(err)
		}
		for _, c := range f.cont {
			if c[1] != f.systems[c[0]] {
				t.Errorf("%s: system prompt differs from Run's", c[0])
			}
		}
		return r, f.calls
	}
	r, calls = fixedRun(map[string][]string{"verify": {`{"verdicts":[{"i":0,"keep":true}],"fixed":[]}`}, "verify repeats": {`{"repeats":[0]}`}})
	if len(r.Comments) != 0 || len(r.Dropped) != 1 || len(r.Fixed) != 0 || strings.Join(calls, ",") != "review,review again,verify,verify repeats" {
		t.Fatalf("repeats a rejected fix: %+v %+v %v", r.Comments, r.Dropped, calls)
	}
	r, calls = fixedRun(map[string][]string{"verify": {`{"verdicts":[{"i":0,"keep":true}],"fixed":[0]}`}})
	if len(r.Comments) != 1 || !slices.Equal(r.Fixed, []int{0}) || strings.Join(calls, ",") != "review,review again,verify" {
		t.Fatalf("confirmed fix: %+v %v %v", r.Comments, r.Fixed, calls)
	}
	two := `{"summary":"","comments":[{"path":"a.md","line":1,"severity":"minor","title":"t","body":"b"},{"path":"a.md","line":2,"severity":"minor","title":"u","body":"b"}],"fixed":[0]}`
	f = &fakeAgent{replies: map[string][]string{"review": {two}, "verify": {`{"verdicts":[{"i":0,"keep":true},{"i":1,"keep":true}],"fixed":[]}`}, "verify repeats": {`{"repeats":[0,1]}`}}}
	r, _, err := Analyze(context.Background(), Input{Agent: f, Sandbox: &proc.Sandbox{Dir: t.TempDir()}, Parts: []string{md}, Prior: []Comment{{Path: "a.md", Line: 1, Body: "race"}}})
	if err != nil || len(r.Comments) != 2 || !slices.Contains(f.calls, "verify repeats") { // two can't both repeat one thread
		t.Fatalf("more repeats than threads: %+v %v %v", r.Comments, f.calls, err)
	}
	for _, bad := range []string{"no json", `{"repeats":[null]}`, `{"repeats":[0,99]}`, `{"repeats":[-1]}`} {
		r, calls = fixedRun(map[string][]string{"verify": {`{"verdicts":[{"i":0,"keep":true}],"fixed":[]}`}, "verify repeats": {bad}})
		if len(r.Comments) != 1 || len(r.Dropped) != 0 || strings.Join(calls, ",") != "review,review again,verify,verify repeats" {
			t.Fatalf("repeats %s: %+v %v", bad, r.Comments, calls)
		}
	}

	// In parts: a review pass, a second look and a verify pass each, findings merged most severe first, a failed part
	// named. A second look without JSON leaves its part's first pass standing.
	other := `{"summary":"o","comments":[{"path":"a.md","line":1,"severity":"critical","title":"c","body":"b"},{"path":"b.md","line":5,"severity":"minor","title":"m","body":"b"}]}`
	r, stats, calls = run(map[string][]string{
		"review1": {finding}, "verify1": {keep},
		"review2": {other}, "review2 again": {"x"}, "verify2": {`{"verdicts":[{"i":0,"keep":true,"trigger":"a.md:1"},{"i":1,"keep":true}]}`}, "review3": {"x", "y"},
	}, Settings{}, md, md, md)
	slices.Sort(calls)
	var got []string
	for _, c := range r.Comments {
		got = append(got, fmt.Sprintf("%s:%d %s", c.Path, c.Line, c.Severity))
	}
	if strings.Join(got, ", ") != "a.md:1 critical, a.md:2 major, b.md:5 minor" || r.Summary != "s o" ||
		!strings.HasSuffix(stats, " · 3 parts · 3/3 verified · part 3 failed") || !slices.Equal(r.Failed, []string{"a.md"}) ||
		strings.Join(calls, ",") != "review1,review1 again,review2,review2 again,review2 repair,review3,review3 repair,verify1,verify2" {
		t.Fatalf("parts: %v %q %q %v %v", got, r.Summary, stats, calls, r.Failed)
	}

	// A finding on another part's file is that part's: dropped before verify. b.md above is in no part, it stays.
	bmd := strings.ReplaceAll(md, "a.md", "b.md")
	r, _, _ = run(map[string][]string{"review1": {other}, "verify1": {keep}}, Settings{}, md, bmd)
	if len(r.Comments) != 1 || r.Comments[0].Path != "a.md" {
		t.Fatalf("another part's file: %+v", r.Comments)
	}

	// A file in pieces: a finding on lines of another part's piece is that part's.
	at11 := `{"summary":"","comments":[{"path":"a.md","line":11,"severity":"major","title":"t","body":"b"}]}`
	piece2 := "diff --git a/a.md b/a.md\n--- a/a.md\n+++ b/a.md\n@@ -9 +10,2 @@\n x\n+z\n"
	r, _, calls = run(map[string][]string{"review1": {at11}, "review2": {at11}, "verify2": {`{"verdicts":[{"i":0,"keep":true}]}`}}, Settings{}, md, piece2)
	slices.Sort(calls)
	if len(r.Comments) != 1 || strings.Join(calls, ",") != "review1,review1 again,review2,review2 again,verify2" {
		t.Fatalf("a file in pieces: %+v %v", r.Comments, calls)
	}

	if _, tag, _ := merge([]part{{}}, "m", "m", "ci.yml"); tag != "m · tests: CI (ci.yml)" {
		t.Fatalf("tests left to CI: %q", tag)
	}

	// Changes that could merge on their own, across parts, become the first decision; one change asks nothing.
	q := []Decision{{Text: "q1"}, {Text: "q2"}, {Text: "q3"}}
	r, _, _ = merge([]part{{r: Result{Split: []string{"cache"}, Decisions: q}}, {r: Result{Split: []string{"retry"}}}}, "m", "m", "")
	if len(r.Decisions) != 3 || r.Decisions[0].Text != "Split into 2 PRs? The AI suggests: cache; retry. Each could be reviewed and merged on its own; check the cut first." || r.Decisions[2].Text != "q2" {
		t.Fatalf("split: %+v", r.Decisions)
	}
	if r, _, _ = merge([]part{{r: Result{Split: []string{"cache"}}}}, "m", "m", ""); len(r.Decisions) != 0 {
		t.Fatalf("one change: %+v", r.Decisions)
	}
}

// "again" names a fixed earlier finding by its number, after the open ones: it comes back as an index into
// Addressed. A number of an open or a closed one, or none, names nothing.
func TestAnalyzeAgain(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "repo"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "repo", "a.md"), []byte("x\na\nb\nc\nd\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	finding := func(line int, again string) string {
		return fmt.Sprintf(`{"path":"a.md","line":%d,"severity":"major","title":"t%d","body":"b"%s}`, line, line, again)
	}
	f := &fakeAgent{replies: map[string][]string{
		"review": {`{"summary":"s","comments":[` + finding(2, `,"again":2`) + "," + finding(3, `,"again":0`) + "," +
			finding(4, `,"again":3`) + "," + finding(5, "") + `]}`},
		"verify": {`{"verdicts":[{"i":0,"keep":true},{"i":1,"keep":true},{"i":2,"keep":true},{"i":3,"keep":true}]}`},
	}}
	earlier := func(title string) Comment {
		return Comment{Path: "a.md", Line: 1, Severity: "major", Title: title, Body: "b"}
	}
	r, _, err := Analyze(context.Background(), Input{
		Agent: f, Sandbox: &proc.Sandbox{Dir: dir}, Title: "t", Parts: []string{"diff --git a/a.md b/a.md\n--- a/a.md\n+++ b/a.md\n@@ -1 +1,5 @@\n x\n+a\n+b\n+c\n+d\n"},
		Prior: []Comment{earlier("open")}, Addressed: []Comment{earlier("fixed1"), earlier("fixed2")}, Closed: []Comment{earlier("declined")},
	})
	again := map[string]string{}
	for _, c := range r.Comments {
		again[c.Title] = "nil"
		if c.Again != nil {
			again[c.Title] = fmt.Sprint(*c.Again)
		}
	}
	task := f.tasks["review"]
	if err != nil || fmt.Sprint(again) != "map[t2:1 t3:nil t4:nil t5:nil]" ||
		!strings.Contains(task, "fixed by a commit (if this change brings one back, report it again with \"again\": its number)\n\n### 1 · a.md:1 · major · fixed1") ||
		!strings.Contains(task, "### 2 · a.md:1 · major · fixed2") || !strings.Contains(task, "### 3 · a.md:1 · major · declined") {
		t.Fatalf("again %v %v\n%s", again, err, task)
	}
}

// The verifier's repros run before the keep filter: a reproduced finding keeps its run, a refuted one is lowered and
// so dropped under min_severity; the repro prompt is there only where tests run.
func TestAnalyzeRepro(t *testing.T) {
	defer func(pi bool) { proc.AsPi = pi }(proc.AsPi)
	proc.AsPi = false
	dir := t.TempDir()
	repo := filepath.Join(dir, "repo")
	if err := os.MkdirAll(repo, 0o755); err != nil {
		t.Fatal(err)
	}
	for f, s := range map[string]string{"go.mod": "module m\n\ngo 1.21\n", "f.go": "package m\n\nfunc F() int { return 1 }\n"} {
		if err := os.WriteFile(filepath.Join(repo, f), []byte(s), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	const d = "diff --git a/f.go b/f.go\n--- a/f.go\n+++ b/f.go\n@@ -1 +1,2 @@\n x\n+y\n"
	repro := func(file, name, body string) string {
		src := "package m\n\nimport \"testing\"\n\nfunc " + name + "(t *testing.T) { " + body + " }\n"
		b, _ := json.Marshal(map[string]string{"file": file, "name": name, "source": src})
		return string(b)
	}
	review := `{"summary":"s","comments":[{"path":"f.go","line":2,"severity":"major","title":"a","body":"b"},{"path":"f.go","line":1,"severity":"major","title":"c","body":"b"}]}`
	verify := `{"verdicts":[{"i":0,"keep":true,"trigger":"f.go:3","repro":` + repro("a_test.go", "TestA", "if F() == 1 { t.Fatal(\"F is 1\") }") +
		`},{"i":1,"keep":true,"trigger":"f.go:3","repro":` + repro("c_test.go", "TestC", "if F() != 1 { t.Fatal() }") + `}]}`
	run := func(s Settings) (Result, *fakeAgent) {
		f := &fakeAgent{replies: map[string][]string{"review": {review}, "verify": {verify}}}
		r, _, err := Analyze(context.Background(), Input{Agent: f, Sandbox: &proc.Sandbox{Dir: dir}, Title: "t", Settings: s, Parts: []string{d}})
		if err != nil {
			t.Fatal(err)
		}
		return r, f
	}
	s, err := LoadSettings(`{"min_severity":"major"}`)
	if err != nil {
		t.Fatal(err)
	}
	r, f := run(s)
	if len(r.Comments) != 1 || r.Comments[0].Title != "a" || !strings.HasPrefix(r.Comments[0].Evidence, Repro) ||
		!strings.Contains(r.Comments[0].Body, "```") || !strings.Contains(r.Comments[0].Body, "F is 1") {
		t.Errorf("repros: %+v", r.Comments)
	}
	if !strings.Contains(f.systems["verify"], reproSystem) {
		t.Error("no repro prompt where tests run")
	}
	if m, _ := filepath.Glob(filepath.Join(repo, "*_test.go")); len(m) != 0 {
		t.Errorf("left behind: %v", m)
	}
	off, err := LoadSettings(`{"tests":false}`)
	if err != nil {
		t.Fatal(err)
	}
	r, f = run(off)
	if len(r.Comments) != 2 || strings.HasPrefix(r.Comments[0].Evidence, Repro) || strings.Contains(f.systems["verify"], reproSystem) {
		t.Errorf("tests off: %+v", r.Comments)
	}
}

// A blocking finding whose chain has a step no line shows is asked about again, in the verify session with tools: a
// line that rules the step out drops it, a line that shows it keeps it major, no answer or a failed one leaves the
// floor. A fully cited one costs no call. A line past the file's end is no line.
func TestRecheck(t *testing.T) {
	const md = "diff --git a/a.md b/a.md\n--- a/a.md\n+++ b/a.md\n@@ -1 +1,2 @@\n x\n+y\n"
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "repo"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "repo", "a.md"), []byte("x\ny\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	review := `{"summary":"s","comments":[{"path":"a.md","line":2,"severity":"major","title":"leak","body":"b"},{"path":"a.md","line":1,"severity":"minor","title":"m","body":"b"}]}`
	premise := ""
	run := func(at, again string) (Comment, Result, string, []string) {
		t.Helper()
		verify := `{"verdicts":[{"i":0,"keep":true,"premise":"` + premise + `","trigger":"a.md:1 calls it","steps":[{"step":"s","at":"a.md:2"},` +
			`{"step":"the next user sees it","at":"` + at + `"}]},{"i":1,"keep":true,"trigger":"a.md:1"}]}`
		f := &fakeAgent{replies: map[string][]string{"review": {review}, "verify": {verify}, "verify recheck": {again}}}
		r, stats, err := Analyze(context.Background(), Input{Agent: f, Sandbox: &proc.Sandbox{Dir: dir}, Title: "t", Parts: []string{md}})
		if err != nil {
			t.Fatal(err)
		}
		for _, c := range f.cont { // the verify session's own prompt: cached
			if c[1] != f.systems[c[0]] {
				t.Errorf("%s: system prompt differs from Run's", c[0])
			}
		}
		var leak Comment
		if i := slices.IndexFunc(r.Comments, func(c Comment) bool { return c.Title == "leak" }); i >= 0 {
			leak = r.Comments[i]
		}
		return leak, r, stats, f.calls
	}
	leak, r, stats, calls := run("", `{"steps":[{"n":1,"holds":false,"at":"a.md:1","why":"sign-out reloads the page"}]}`)
	if leak.Title != "" || len(r.Dropped) != 1 || r.Dropped[0].Title != "leak" || r.Dropped[0].Evidence != "re-check: sign-out reloads the page (a.md:1)" ||
		!strings.HasSuffix(stats, " · 1 step re-checked") || strings.Join(calls, ",") != "review,review again,verify,verify recheck" {
		t.Fatalf("ruled out: %+v %+v %q %v", r.Comments, r.Dropped, stats, calls)
	}
	if leak, _, _, _ = run("a.md:3", `{"steps":[{"n":1,"holds":true,"at":"a.md:2"}]}`); leak.Severity != "major" || strings.Contains(leak.Body, "premise") {
		t.Fatalf("shown at a line, step past the file's end before: %+v", leak)
	}
	for _, again := range []string{`{"steps":[]}`, "no json", `{"steps":[{"n":1,"holds":true,"at":"a.md:9"}]}`, `{"steps":[{"n":1,"at":"a.md:1"}]}`, `{"steps":[{"n":1,"holds":false,"at":"a.md:1"}]}`} {
		leak, _, stats, _ = run("", again)
		if leak.Severity != "minor" || !strings.Contains(leak.Body, "_Unverified premise:_ the next user sees it") || !strings.Contains(leak.Evidence, "lowered: ") {
			t.Errorf("%s: the floor stands: %+v", again, leak)
		}
		if strings.Contains(stats, "re-checked") == (again == "no json") {
			t.Errorf("%s: footer %q", again, stats)
		}
	}
	if leak, _, stats, calls = run("a.md:1", ""); leak.Severity != "major" || slices.Contains(calls, "verify recheck") || strings.Contains(stats, "re-checked") {
		t.Fatalf("every step cited: %+v %q %v", leak, stats, calls)
	}
	// the verifier's own premise is about something outside the repo: no re-check, it stays minor whatever a step shows
	premise = "the API retries a failed call"
	leak, _, stats, calls = run("", `{"steps":[{"n":1,"holds":true,"at":"a.md:2"}]}`)
	if leak.Severity != "minor" || slices.Contains(calls, "verify recheck") || strings.Contains(stats, "re-checked") ||
		!strings.Contains(leak.Body, "_Unverified premise:_ the API retries a failed call the next user sees it") {
		t.Fatalf("premise: %+v %q %v", leak, stats, calls)
	}
}

// The log counts the kept findings verify put on another line and gave another severity.
func TestAnalyzeLogsMoves(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "repo"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "repo", "a.md"), []byte("x\na\nb\nc\nd\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	finding := func(line int) string {
		return fmt.Sprintf(`{"path":"a.md","line":%d,"severity":"minor","title":"t%d","body":"b"}`, line, line)
	}
	f := &fakeAgent{replies: map[string][]string{
		"review": {`{"summary":"s","comments":[` + finding(2) + "," + finding(3) + "," + finding(4) + `]}`},
		"verify": {`{"verdicts":[{"i":0,"keep":true,"line":5},{"i":1,"keep":true,"severity":"nit"},{"i":2,"keep":true,"line":4}]}`},
	}}
	var buf strings.Builder
	log.SetOutput(&buf)
	defer log.SetOutput(os.Stderr)
	if _, _, err := Analyze(context.Background(), Input{
		Agent: f, Sandbox: &proc.Sandbox{Dir: dir}, Title: "t", Parts: []string{"diff --git a/a.md b/a.md\n--- a/a.md\n+++ b/a.md\n@@ -1 +1,5 @@\n x\n+a\n+b\n+c\n+d\n"},
	}); err != nil || !strings.Contains(buf.String(), "verify moved 1, regraded 1 of 3\n") {
		t.Fatalf("%v\n%s", err, buf.String())
	}
}

// A push's review verifies no minor finding off the push's lines: Fresh would drop it after. A blocking one stays.
func TestAnalyzeNear(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "repo"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "repo", "a.md"), []byte("x\na\nb\nc\nd\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	finding := func(line int, severity string) string {
		return fmt.Sprintf(`{"path":"a.md","line":%d,"severity":%q,"title":"t%d","body":"b"}`, line, severity, line)
	}
	in := Input{Title: "t", Parts: []string{"diff --git a/a.md b/a.md\n--- a/a.md\n+++ b/a.md\n@@ -1 +1,5 @@\n x\n+a\n+b\n+c\n+d\n"}}
	run := func(near map[string]bool, comments ...string) (Result, *fakeAgent) {
		f := &fakeAgent{replies: map[string][]string{
			"review": {`{"summary":"s","comments":[` + strings.Join(comments, ",") + `]}`},
			"verify": {`{"verdicts":[{"i":0,"keep":true},{"i":1,"keep":true}]}`},
		}}
		in.Agent, in.Sandbox, in.Near = f, &proc.Sandbox{Dir: dir}, near
		r, _, err := Analyze(context.Background(), in)
		if err != nil {
			t.Fatal(err)
		}
		return r, f
	}
	near := map[string]bool{"a.md:2": true}
	r, f := run(near, finding(2, "minor"), finding(3, "nit"), finding(4, "major"))
	if r.OffPush != 1 || len(r.Comments) != 2 || r.Comments[0].Line+r.Comments[1].Line != 6 || strings.Contains(f.tasks["verify"], "t3") {
		t.Fatalf("%d off the push, %+v\n%s", r.OffPush, r.Comments, f.tasks["verify"])
	}
	if r, f = run(near, finding(3, "minor"), finding(4, "nit")); r.OffPush != 2 || len(r.Comments) != 0 || f.tasks["verify"] != "" {
		t.Fatalf("all off the push: %d, %+v, verify ran: %q", r.OffPush, r.Comments, f.tasks["verify"])
	}
	if r, _ = run(nil, finding(3, "minor"), finding(4, "nit")); r.OffPush != 0 || len(r.Comments) != 2 {
		t.Fatalf("a full review: %d, %+v", r.OffPush, r.Comments)
	}
}

// A review with the guide gets the last review's steps to keep, each part those of its files only.
func TestPriorFlow(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "repo"), 0o755); err != nil {
		t.Fatal(err)
	}
	diffOf := func(f string) string {
		return "diff --git a/" + f + " b/" + f + "\n--- a/" + f + "\n+++ b/" + f + "\n@@ -1 +1,2 @@\n x\n+y\n"
	}
	prior := []Step{{Title: "`a.go`: start", Files: []string{"a.go", "gone.go"}}, {Title: "`b.go`: store", Files: []string{"b.go"}}}
	empty := `{"summary":"s","comments":[]}`
	f := &fakeAgent{replies: map[string][]string{"review1": {empty}, "review2": {empty}, "brief": {`{"brief":[]}`}}}
	if _, _, err := Analyze(context.Background(), Input{Agent: f, Sandbox: &proc.Sandbox{Dir: dir}, Title: "t", Guide: true, PriorFlow: prior,
		Parts: []string{diffOf("a.go"), diffOf("b.go")}}); err != nil {
		t.Fatal(err)
	}
	if p := f.tasks["review1"]; !strings.Contains(p, "\n1. `a.go`: start (a.go)\n") || strings.Contains(p, "b.go`: store") {
		t.Errorf("part 1:\n%s", p)
	}
	if p := f.tasks["review2"]; !strings.Contains(p, "\n1. `b.go`: store (b.go)\n") {
		t.Errorf("part 2:\n%s", p)
	}
	if priorFlow(nil) != "" {
		t.Error("no last flow, no line")
	}
}
