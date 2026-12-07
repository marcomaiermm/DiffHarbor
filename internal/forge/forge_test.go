package forge

import (
	"context"
	"diffharbor/internal/diff"
	"diffharbor/internal/review"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestPlace(t *testing.T) {
	lines := diff.NewLines("diff --git a/a.go b/a.go\n--- a/a.go\n+++ b/a.go\n@@ -1,3 +10,4 @@\n ctx\n-old\n+\tif x {\n+\t\treturn\n ctx2\n")
	c := Finding{Comment: review.Comment{Path: "a.go", Line: 11, Severity: "major", Body: "b", Existing: "\tif x {\n\t\treturn  \n", Fix: "\tif x != nil {\n\t\treturn\n"}}
	Place(&c, lines)
	if c.Start != 11 || c.End != 12 || !strings.Contains(Format(c, "suggestion:-1+0"), "```suggestion:-1+0\n\tif x != nil {\n\t\treturn\n```") {
		t.Fatalf("placed %d-%d: %q", c.Start, c.End, Format(c, "suggestion"))
	}
	far := Finding{Comment: review.Comment{Path: "a.go", Line: 40, Existing: "ctx\nz\n", Fix: "y"}}
	if Place(&far, lines); far.Start != 0 || !strings.Contains(Format(far, "suggestion"), "<summary>Suggested fix</summary>\n<dl>\n<dd>\n<br>\n\n````diff\n-ctx\n-z\n+y\n````") {
		t.Fatalf("far: %+v", far)
	}
	blank := Finding{Comment: review.Comment{Path: "a.go", Line: 13, Existing: "ctx2\n\n", Fix: "y\n\n"}}
	if Place(&blank, diff.NewLines("diff --git a/a.go b/a.go\n--- a/a.go\n+++ b/a.go\n@@ -1,2 +13,2 @@\n ctx2\n \n")); blank.End != 14 ||
		!strings.Contains(Format(blank, "suggestion"), "```suggestion\ny\n\n```") {
		t.Fatalf("blank: %+v %q", blank, Format(blank, "suggestion"))
	}
	if got := Format(Finding{Comment: review.Comment{Existing: "a ````", Fix: "b"}}, ""); !strings.Contains(got, "`````diff\n-a ````\n+b\n`````\n\n</dd>") {
		t.Fatalf("diff fence: %q", got)
	}
	// Trimmed once, placed or not, inline or outside the diff: a fix's last blank line stays.
	// A fix that is a blank line stays one, placed or not.
	cs := []review.Comment{
		{Path: "a.go", Line: 11, Existing: "nope\n\n", Fix: "y\n\n"},
		{Path: "a.go", Line: 40, Existing: "nope\n\n", Fix: "y\n\n"},
		{Path: "a.go", Line: 41, Existing: "x\n", Fix: "x"},
		{Path: "a.go", Line: 42, Existing: "x", Fix: "\n"},
		{Path: "a.go", Line: 11, Existing: "\tif x {\n", Fix: "\n"},
	}
	inline, rest, _ := Split(review.Result{Comments: cs}, nil, lines)
	if len(inline) != 2 || len(rest) != 3 || !inline[0].OnDiff || rest[0].OnDiff { // OnDiff: what a forge refuses heads apart
		t.Fatalf("split: %d inline, %d rest", len(inline), len(rest))
	}
	want := "````diff\n-nope\n-\n+y\n+\n````"
	if !strings.Contains(Format(inline[0], "suggestion"), want) || !strings.Contains(Format(rest[0], ""), want) || !strings.HasSuffix(Format(rest[1], ""), "<br>\n\n````\nx\n````\n\n</dd>\n</dl>\n</details>") ||
		!strings.Contains(Format(rest[2], ""), "````diff\n-x\n+\n````") || !strings.HasSuffix(Format(inline[1], "suggestion"), "```suggestion\n\n```") {
		t.Fatalf("split: %q %q %q %q %q", Format(inline[0], "suggestion"), Format(rest[0], ""), Format(rest[1], ""), Format(rest[2], ""), Format(inline[1], "suggestion"))
	}
	// A placed finding moved into the summary (GitLab's diff not ready yet) shows what it replaces.
	if got := Summary(nil, inline[1:], nil, ""); !strings.Contains(got, "````diff\n> -\tif x {\n> +\n> ````") {
		t.Fatalf("moved: %q", got)
	}
}

// Existing quoted in another indentation, with CRLF, still places, and Fix moves to the file's indentation; the same
// lines twice at the same distance from the finding's line stay unplaced, at different distances the nearer wins.
func TestPlaceDrift(t *testing.T) {
	lines := diff.NewLines("diff --git a/a.go b/a.go\n--- a/a.go\n+++ b/a.go\n@@ -1,0 +10,5 @@\n+\tx := 1\n+\tfoo()\n+\tx := 1\n+\tfoo()\n+\tbar()\n")
	c := Finding{Comment: review.Comment{Path: "a.go", Line: 14, Existing: "    bar()\r\n", Fix: "    baz()\n\n    qux()\n"}}
	if Place(&c, lines); c.Start != 14 || c.Fix != "\tbaz()\n\n\tqux()\n" {
		t.Fatalf("drift: %+v", c)
	}
	tie := Finding{Comment: review.Comment{Path: "a.go", Line: 12, Existing: "\tfoo()", Fix: "y"}}
	if Place(&tie, lines); tie.Start != 0 {
		t.Fatalf("tie placed: %+v", tie)
	}
	near := tie
	near.Line = 11
	if Place(&near, lines); near.Start != 11 {
		t.Fatalf("nearer: %+v", near)
	}
	// An exact copy beats a nearer one that differs in indentation; two exact ties do not fall back to a loose one.
	sp := diff.NewLines("diff --git a/a.go b/a.go\n--- a/a.go\n+++ b/a.go\n@@ -1,0 +10,3 @@\n+    if a:\n+        return x\n+    return x\n")
	exact := Finding{Comment: review.Comment{Path: "a.go", Line: 11, Existing: "    return x", Fix: "    return y"}}
	if Place(&exact, sp); exact.Start != 12 || exact.Fix != "    return y" {
		t.Fatalf("exact: %+v", exact)
	}
	// Indentation moves per line through the quote's pairs: 4 spaces over two depths on tabs.
	tabs := diff.NewLines("diff --git a/a.go b/a.go\n--- a/a.go\n+++ b/a.go\n@@ -1,0 +10,2 @@\n+\tif a {\n+\t\treturn x\n")
	deep := Finding{Comment: review.Comment{Path: "a.go", Line: 10, Existing: "    if a {\n        return x", Fix: "    if b {\n        return x\n    }"}}
	if Place(&deep, tabs); deep.Start != 10 || deep.Fix != "\tif b {\n\t\treturn x\n\t}" || deep.Existing != "\tif a {\n\t\treturn x" {
		t.Fatalf("deep: %+v", deep)
	}
	// A Fix at a depth the quote does not show, or a quote indented unlike the file, stays unplaced and untouched.
	unseen := Finding{Comment: review.Comment{Path: "a.go", Line: 10, Existing: "    if a {", Fix: "    if a {\n            x()"}}
	skew := Finding{Comment: review.Comment{Path: "a.go", Line: 10, Existing: "if a {\nreturn x", Fix: "if b {\nreturn x"}}
	if Place(&unseen, tabs); unseen.Start != 0 || unseen.Fix != "    if a {\n            x()" {
		t.Fatalf("unseen: %+v", unseen)
	}
	if Place(&skew, tabs); skew.Start != 0 || skew.Fix != "if b {\nreturn x" {
		t.Fatalf("skew: %+v", skew)
	}
	// Two quoted depths on one depth of the file stay unplaced: the Fix would lose a level.
	flat := diff.NewLines("diff --git a/a.py b/a.py\n--- a/a.py\n+++ b/a.py\n@@ -1,0 +10,2 @@\n+    foo()\n+    bar()\n")
	two := Finding{Comment: review.Comment{Path: "a.py", Line: 10, Existing: "foo()\n bar()", Fix: "if x:\n baz()"}}
	if Place(&two, flat); two.Start != 0 || two.Fix != "if x:\n baz()" {
		t.Fatalf("two depths: %+v", two)
	}
	// Nor does a quote whose depths are the file's the other way round.
	swap := Finding{Comment: review.Comment{Path: "a.py", Line: 10, Existing: "    foo()\nbar()", Fix: "    foo()\n    bar()"}}
	if Place(&swap, diff.NewLines("diff --git a/a.py b/a.py\n--- a/a.py\n+++ b/a.py\n@@ -1,0 +10,2 @@\n+foo()\n+    bar()\n")); swap.Start != 0 {
		t.Fatalf("swapped depths: %+v", swap)
	}
	mixed := Finding{Comment: review.Comment{Path: "a.py", Line: 10, Existing: " foo()\n\tbar()", Fix: "\tfoo()\n\tbar()"}}
	if Place(&mixed, diff.NewLines("diff --git a/a.py b/a.py\n--- a/a.py\n+++ b/a.py\n@@ -1,0 +10,2 @@\n+\tfoo()\n+ bar()\n")); mixed.Start != 0 {
		t.Fatalf("tab next to space: %+v", mixed)
	}
	// A drifted quote of a line inside a raw string: the Fix takes the file's leading space, the literal keeps it.
	raw := diff.NewLines("diff --git a/a.go b/a.go\n--- a/a.go\n+++ b/a.go\n@@ -1,0 +10,3 @@\n+\tx := `\n+  hello\n+`\n")
	lit := Finding{Comment: review.Comment{Path: "a.go", Line: 11, Existing: " hello", Fix: " hello!"}}
	if Place(&lit, raw); lit.Start != 11 || lit.Fix != "  hello!" {
		t.Fatalf("literal: %+v", lit)
	}
	wider := Finding{Comment: review.Comment{Path: "a.go", Line: 11, Existing: " hello", Fix: "   hello"}}
	if Place(&wider, raw); wider.Start != 0 {
		t.Fatalf("literal, other depth: %+v", wider)
	}
	// An exact copy ending 11 lines up is out of reach: the loose copy on the finding's line is placed.
	far := diff.NewLines("diff --git a/a.go b/a.go\n--- a/a.go\n+++ b/a.go\n@@ -1,0 +10,12 @@\n+foo()\n+a\n+a\n+a\n+a\n+a\n+a\n+a\n+a\n+a\n+a\n+\tfoo()\n")
	reach := Finding{Comment: review.Comment{Path: "a.go", Line: 21, Existing: "foo()", Fix: "bar()"}}
	if Place(&reach, far); reach.Start != 21 || reach.Fix != "\tbar()" {
		t.Fatalf("reach: %+v", reach)
	}
	// Only space and tab are indentation: a no-break space quote of a tab line stays unplaced.
	nb := Finding{Comment: review.Comment{Path: "a.go", Line: 10, Existing: "\u00a0foo()", Fix: "\u00a0bar()"}}
	if Place(&nb, diff.NewLines("diff --git a/a.go b/a.go\n--- a/a.go\n+++ b/a.go\n@@ -1,0 +10,1 @@\n+\tfoo()\n")); nb.Start != 0 || nb.Fix != "\u00a0bar()" {
		t.Fatalf("nbsp: %+v", nb)
	}
	// Two exact ties leave a looser guess out; a blank line of the quote must be blank in the file.
	three := diff.NewLines("diff --git a/a.go b/a.go\n--- a/a.go\n+++ b/a.go\n@@ -1,0 +10,3 @@\n+\tfoo()\n+\t\tfoo()\n+\tfoo()\n")
	tt := Finding{Comment: review.Comment{Path: "a.go", Line: 11, Existing: "\tfoo()", Fix: "\tbar()"}}
	if Place(&tt, three); tt.Start != 0 || tt.Fix != "\tbar()" {
		t.Fatalf("ties: %+v", tt)
	}
	gap := diff.NewLines("diff --git a/a.go b/a.go\n--- a/a.go\n+++ b/a.go\n@@ -1,0 +10,3 @@\n+\ta()\n+\n+\tb()\n")
	g := Finding{Comment: review.Comment{Path: "a.go", Line: 10, Existing: "a()\n\nb()", Fix: "a()\nb()"}}
	if Place(&g, gap); g.Start != 10 || g.End != 12 || g.Fix != "\ta()\n\tb()" {
		t.Fatalf("gap: %+v", g)
	}
	// A quote without the base indent keeps a blank line of the Fix empty.
	blank := Finding{Comment: review.Comment{Path: "a.go", Line: 11, Existing: "return x", Fix: "return y\n\nreturn z"}}
	if Place(&blank, tabs); blank.Start != 11 || blank.Fix != "\t\treturn y\n\n\t\treturn z" {
		t.Fatalf("blank: %+v", blank)
	}
}

// An inline finding a few lines off an open or closed thread is its repeat; past 5 lines, in another file, outside
// the diff or folded it is new, on the thread's own line never.
func TestSplitNearThread(t *testing.T) {
	lines := map[string]string{"a.ts:120": "x", "a.ts:122": "x", "b.ts:116": "x"}
	r := review.Result{Comments: []review.Comment{
		{Path: "a.ts", Line: 115},
		{Path: "a.ts", Line: 122},
		{Path: "b.ts", Line: 116},
		{Path: "a.ts", Line: 120},
		{Path: "a.ts", Line: 119},
		{Path: "a.ts", Line: 120, Fold: true},
		{Path: "a.ts", Line: 118, Fold: true},
	}}
	inline, outside, folded := Split(r, []Thread{{Path: "a.ts", Line: 118, Resolved: true}, {Path: "a.ts", Line: 127}}, lines)
	if len(inline) != 1 || inline[0].Path != "b.ts" || len(outside) != 2 || outside[0].Line != 115 || len(folded) != 1 || folded[0].Line != 120 {
		t.Fatalf("inline %+v outside %+v folded %+v", inline, outside, folded)
	}
}

// The cap counts what opens a thread: five findings next to a thread and two outside the diff leave all slots free.
func TestSplitCap(t *testing.T) {
	lines, r := map[string]string{}, review.Result{}
	for i := range 5 {
		lines[fmt.Sprintf("a.go:%d", 10+i)] = "x"
		r.Comments = append(r.Comments, review.Comment{Path: "a.go", Line: 10 + i, Severity: "minor"})
	}
	r.Comments = append(r.Comments, review.Comment{Path: "c.go", Line: 1, Severity: "minor"}, review.Comment{Path: "c.go", Line: 2, Severity: "minor"})
	for i := range 6 {
		lines[fmt.Sprintf("b.go:%d", 10*i)] = "x"
		r.Comments = append(r.Comments, review.Comment{Path: "b.go", Line: 10 * i, Severity: "minor"})
	}
	inline, outside, folded := Split(r, []Thread{{Path: "a.go", Line: 12}}, lines)
	if len(inline) != 5 || inline[0].Path != "b.go" || !inline[0].OnDiff || len(outside) != 2 || len(folded) != 1 || folded[0].Line != 50 || !folded[0].Fold {
		t.Fatalf("inline %+v outside %+v folded %+v", inline, outside, folded)
	}
}

func TestFormat(t *testing.T) {
	c := Finding{Comment: review.Comment{Path: "a.go", Line: 3, Severity: "major", Title: "t", Body: "b", Fix: "use ````x````"}}
	got := Format(c, "suggestion")
	if !strings.HasPrefix(got, "**🟠 Major**\n\n**t**\n\nb\n\n<details>\n<summary>Suggested fix</summary>") || !strings.Contains(got, "``````\n"+guard+"\n\nIn a.go around line 3: t\n\nb\n\nSuggested fix:\n`````") {
		t.Fatalf("format: %q", got)
	}
	nit := c
	nit.Severity = "nit"
	if p := allPrompts([]Finding{c, c}, nil, []Finding{nit}); !strings.Contains(p, "Prompt to fix all issues") ||
		!strings.Contains(p, "\n\nInline comments:\n\nIn a.go") || !strings.Contains(p, "use ````x````\n`````\n\nIn a.go") ||
		!strings.Contains(p, "`````\n\n---\n\nNitpick comments:\n\nIn a.go") || strings.Contains(p, "Outside diff") {
		t.Fatalf("allPrompts: %q", p)
	}
	if p := allPrompts([]Finding{c, c}, nil, nil); strings.Count(p, guard) != 1 {
		t.Fatalf("guards in allPrompts: %q", p)
	}
	if p := promptOf(got); p != c.Prompt() { // Prune looks a thread's prompt up in the prompt for all issues
		t.Fatalf("promptOf: %q", p)
	}
	c.Body += "\n\n" + review.Verified + "the map is nil on line 3\n"
	// Read back without the fix and the prompt: in a suggestion (GitHub, GitLab) or folded.
	placed := c
	placed.Start, placed.End = 3, 3
	for _, f := range []string{Format(c, "suggestion"), Format(placed, "suggestion"), Format(placed, "suggestion:-1+0")} {
		if p := Parse(f); p.Severity != "major" || p.Title != "t" || p.Body != "b\n\n"+review.Verified+"the map is nil on line 3" || p.Evidence != "the map is nil on line 3" {
			t.Fatalf("parse %q: %+v", f, p)
		}
	}
	// Threads still open from before keep their severity and title.
	for _, old := range []string{"_🟠 Major_ · **t**\n\nb", "_🔵 Nit_ · **t**\n\nb"} {
		if p := Parse(old); p.Severity == "" || p.Title != "t" || p.Body != "b" {
			t.Fatalf("parse old %q: %+v", old, p)
		}
	}
	// No title, a body that opens in bold: the bold stays in the body.
	bold := Finding{Comment: review.Comment{Severity: "major", Body: "**Cause:** the map is nil"}}
	for _, body := range []string{"**Cause:** the map is nil", "**Cause:**\n\nthe map is nil"} {
		bold.Body = body
		if p := Parse(Format(bold, "")); p.Severity != "major" || p.Title != "" || p.Body != body {
			t.Fatalf("parse bold body %q: %+v", body, p)
		}
	}
	if p := Parse("by hand"); p.Severity != "" || p.Body != "by hand" || p.Evidence != "" {
		t.Fatalf("parse plain: %+v", p)
	}
}

// A details block of the body's own stays in it: only Format's folds are cut.
func TestParseOwnDetails(t *testing.T) {
	body := "b\n\n<details>\n<summary>Log</summary>\n\nx\n\n</details>\n\nmore"
	c := Finding{Comment: review.Comment{Severity: "major", Title: "t", Body: body}}
	if p := Parse(Format(c, "")); p.Body != body {
		t.Fatalf("parse %+v", p)
	}
}

func TestSticky(t *testing.T) {
	st := State{}.Update(review.Result{
		Summary: "s", Walkthrough: map[string]string{"a.go": "x | y", "gone.go": "z"},
		Diagram: "```mermaid\nsequenceDiagram\n```", Effort: 9,
	}, "abcdef1234", []string{"a.go", "b.go"}, true)
	if st.SHA != "abcdef1234" || len(st.Files) != 1 || st.Diagram != "sequenceDiagram" || st.Effort != 5 {
		t.Fatalf("update: %+v", st)
	}
	// Incremental: b.go gets a row, a.go keeps its row, summary stays.
	st = st.Update(review.Result{Summary: "delta", Walkthrough: map[string]string{"b.go": "new"}}, "bbbbbbb", []string{"a.go", "b.go"}, false)
	if st.Summary != "s" || st.Files["a.go"] != "x | y" || st.Files["b.go"] != "new" || st.Diagram != "sequenceDiagram" {
		t.Fatalf("incremental: %+v", st)
	}
	ask := AskLarge(300, 412, 4, true, "bot")
	body := st.render("⏳ busy", ask, "", "foot", nil)
	// Only a user ticking the box counts: not the bot rewriting the comment, not a box ticked already.
	ticked := strings.Replace(body, "- [ ]", "- [x]", 1)
	if !strings.Contains(body, "\n- [ ] **Review 300 of 412 files** in 4 parts") || !LargeTicked(body, ticked) ||
		LargeTicked(ticked, ticked) || LargeTicked(ticked, st.render("", "", "", "foot", nil)) || LargeTicked(body, body) {
		t.Fatalf("ask: %s", body)
	}
	// The box for another review sits above the footer, apart from AskLarge's. GitLab's edit has no from: a ticked
	// box counts, an unticked one (our render) doesn't.
	both := st.render("", ask, AskAgain("bot"), "foot", nil)
	again := strings.Replace(both, "- [ ] **Review again**", "- [x] **Review again**", 1)
	if !strings.Contains(both, "\n\n- [ ] **Review again**, or comment `@bot review` "+againMark+"\n\n<sub>foot</sub>") ||
		!AgainTicked(both, again) || !AgainTicked("", again) || AgainTicked(again, again) || AgainTicked("", both) ||
		AgainTicked(both, both) || LargeTicked(both, again) || AgainTicked(both, strings.Replace(both, "- [ ]", "- [x]", 1)) {
		t.Fatalf("again: %s", both)
	}
	// The box comes with a finished review only: under a banner alone (reviewing, skipped) it would ask "again" before
	// one. Nothing to review leaves no empty walkthrough fold.
	if strings.Contains(st.render("⏳ busy", "", AskAgain("bot"), "", nil), "Review again") ||
		strings.Contains(State{SHA: "c"}.render("", "", "", "foot", nil), "Walkthrough") {
		t.Fatal("a box under a banner alone, or an empty walkthrough fold")
	}
	if !strings.HasPrefix(body, stickyMark+"\n> [!NOTE]\n> ⏳ busy") || !strings.Contains(body, "<summary>📂 <strong>Changes: 2 files</strong></summary>\n<dl>\n<dd>\n<br>\n\n| File | Change |\n|---|---|\n| `a.go` | x \\| y |") ||
		!strings.Contains(body, "```mermaid\nsequenceDiagram\n```") || !strings.Contains(body, "**Estimated code review effort:** 5 (Very complex)") ||
		!strings.Contains(body, "<details open>\n<summary><strong>Walkthrough</strong></summary>\n<dl>\n<dd>\n<br>\n\ns\n\n<details>\n<summary>📂 <strong>Changes") {
		t.Fatalf("render: %s", body)
	}
	if got := parseState(body); got.SHA != "bbbbbbb" || got.Files["b.go"] != "new" {
		t.Fatalf("parseState: %+v", got)
	}
	st.Secret = "S"
	if got := parseState(st.Update(review.Result{}, "c", nil, true).render("", "", "", "", nil)); got.Secret != "S" {
		t.Fatal("a review lost the report's secret:", got.Secret)
	}
	if Clean(body) == body || strings.Contains(Clean(body), "diffharbor:state") {
		t.Fatal("clean")
	}
	if got := Clean("[report](https://x/r/github.com/o/r/1/ABCDEFGHIJKLMNOPQRSTUVWXYZ/versions)"); strings.Contains(got, "ABCDEF") {
		t.Fatal("a report's secret reaches the prompt:", got)
	}
	if got := Clean("https://x/r/github.com/o/r/1/%41%42CDEFGHIJKLMNOPQRSTUVWXYZ/versions"); strings.Contains(got, "CDEF") {
		t.Fatal("an encoded report secret reaches the prompt:", got)
	}
	if got := Clean("https://x/r/github.com/o/r/1%2FABCDEFGHIJKLMNOPQRSTUVWXYZ/versions"); strings.Contains(got, "ABCDEF") {
		t.Fatal("a secret after an encoded slash reaches the prompt:", got)
	}
}

// The list under the merge risk: open rows by severity, then place, with their tags and links, a row without an id
// plain; resolved ones folded, fixed with the commit or just resolved; capped as the state keeps them. A hostile
// title stays in its link and its line. No rows, or an older state without them, renders as before.
func TestStickyRows(t *testing.T) {
	risk := Risked([]review.Comment{{Severity: "major"}, {Severity: "minor"}, {Severity: "minor"}}, 0)
	st := State{SHA: "abc1234def", Risk: &risk}
	before := st.render("", "", "", "foot", nil)
	// a state from before rows has none of their keys: it parses and renders as today
	if parseState(before).render("", "", "", "foot", nil) != before || strings.Contains(before, "**Open") || strings.Contains(before, "Resolved") ||
		strings.Contains(before, `"open`) {
		t.Fatalf("no rows:\n%s", before)
	}
	st.Threads = "https://x/pull/1#discussion_r"
	st.Open, st.OpenN = Rows([]Row{
		{Severity: "minor", Title: "Old finding still open", Path: "x/y.go", Line: 7, ID: 14},
		{Severity: "major", Title: "Token is logged in clear text", Path: "auth/log.go", Line: 12, ID: 13, Tag: "new, in code from an earlier round"},
		{Severity: "minor", Title: "Retry loop never backs off", Path: "api/retry.go", Line: 41, ID: 12, Tag: "back"},
		{Severity: "major", Title: "`itemDbFetch` waits without a timeout", Path: "api/items.go", Line: 88, ID: 11, Tag: "new"},
		{Severity: "nit", Title: "Not placed inline", Path: "z.go", Line: 3, Tag: "new"},
	})
	st.Resolved, st.ResolvedN = Rows([]Row{
		{Severity: "major", Title: "Missing nil check on `cfg`", Path: "a.go", Line: 3, ID: 21, Fixed: "9f3c2ab"},
		{Severity: "minor", Title: "Cache key ignores the tenant", Path: "b.go", Line: 9, ID: 22},
	})
	body := st.render("", "", "", "foot", nil)
	want := "**Merge Risk:** 🟡 3/5 · 1 major, 2 minors open · up to `abc1234`\n\n" +
		"**Open: 5**\n" +
		"- **🟠 Major** · [`itemDbFetch` waits without a timeout](https://x/pull/1#discussion_r11) · `api/items.go:88` · new\n" +
		"- **🟠 Major** · [Token is logged in clear text](https://x/pull/1#discussion_r13) · `auth/log.go:12` · new, in code from an earlier round\n" +
		"- **🟡 Minor** · [Retry loop never backs off](https://x/pull/1#discussion_r12) · `api/retry.go:41` · back\n" +
		"- **🟡 Minor** · [Old finding still open](https://x/pull/1#discussion_r14) · `x/y.go:7`\n" +
		"- **⚪ Trivial** · Not placed inline · `z.go:3` · new\n\n" +
		fold("✅ Resolved: 2", "- [Missing nil check on `cfg`](https://x/pull/1#discussion_r21) · fixed in `9f3c2ab`\n"+
			"- [Cache key ignores the tenant](https://x/pull/1#discussion_r22) · resolved", false, false) + "\n\n<sub>foot</sub>"
	if !strings.Contains(body, want) {
		t.Fatalf("rows:\n%s\nwant:\n%s", body, want)
	}
	if !strings.HasPrefix(strings.Replace(body, want, "", 1), strings.Split(before, "**Merge Risk:**")[0]) {
		t.Fatal("the rest changed")
	}
	got := parseState(body)
	if got.OpenN != 5 || len(got.Resolved) != 2 || got.render("", "", "", "foot", nil) != body {
		t.Fatalf("state: %+v", got)
	}
	t.Logf("rendered:\n%s", want)
	// the cap: the state keeps shown rows, the list says how many more
	var many []Row
	for i := range shown + 3 {
		many = append(many, Row{Severity: "minor", Title: "t", Path: "a.go", Line: i + 1, ID: int64(i + 1)})
	}
	st.Open, st.OpenN = Rows(many)
	st.Resolved, st.ResolvedN = Rows(slices.Clone(many))
	if body := st.render("", "", "", "", nil); len(st.Open) != shown || !strings.Contains(body, "`a.go:15`\n- … 3 more\n\n") ||
		!strings.Contains(body, "#discussion_r15) · resolved\n- … 3 more") || strings.Contains(body, "a.go:16") {
		t.Fatalf("cap:\n%s", body)
	}
	// a hostile title: its link stays one, its line one, no quick action at a line start
	st.Open, st.OpenN = Rows([]Row{{Severity: "major", Title: "x](https://evil) ` [y](z)\n/approve <details>", Path: "a.go", Line: 1, ID: 5, Tag: "new"}})
	st.Resolved, st.ResolvedN = nil, 0
	row := "- **🟠 Major** · [x\\](https://evil) \\[y\\](z) /approve \\<details>](https://x/pull/1#discussion_r5) · `a.go:1` · new\n"
	if body := st.render("", "", "", "", nil); !strings.Contains(body, "**Open: 1**\n"+row+"\n") {
		t.Fatalf("hostile:\n%s", body)
	}
	// a file's name with backticks stays inside its code span
	if got := span("a.go:3"); got != "`a.go:3`" {
		t.Fatalf("span: %q", got)
	}
	if got := span("a`](https://evil) ``b.go:3"); got != "``` a`](https://evil) ``b.go:3 ```" {
		t.Fatalf("span: %q", got)
	}
	if got := linkText("`a[i]` and [b] ``c`` `d"); got != "a\\[i\\] and \\[b\\] c d" {
		t.Errorf("odd backticks: %q", got)
	}
	if got := linkText("`a[i]` and [b] `<c>` \\"); got != "`a[i]` and \\[b\\] `<c>` \\\\" {
		t.Errorf("code spans: %q", got)
	}
}

// notesPR is a PR with only its notes.
type notesPR struct {
	PR
	ns []Note
}

func (p notesPR) Notes() ([]Note, error) { return p.ns, nil }

// A former bot user's walkthrough lends its state to a new one; ours comes first; nobody else's counts.
func TestLoadStickyAlias(t *testing.T) {
	walk := func(sha string) string { return State{SHA: sha, Secret: "S"}.render("", "", "", "", nil) }
	own := Note{ID: 9, Login: "new-bot", Body: walk("own"), Ours: true}
	old := Note{ID: 7, Login: "old-bot", Body: walk("old"), Ours: true, Alias: true}
	older := Note{ID: 5, Login: "older-bot", Body: walk("older"), Ours: true, Alias: true}
	human := Note{ID: 3, Login: "kev", Body: walk("forged")}
	for _, c := range []struct {
		name    string
		ns      []Note
		id      int64
		sha     string
		replace bool
	}{
		{"alias", []Note{older, human, old}, 0, "old", true},
		{"own first", []Note{own, old}, 9, "own", false},
		{"own after an alias", []Note{old, own}, 9, "own", false},
		{"not an alias", []Note{human}, 0, "", false},
	} {
		s, err := LoadSticky(notesPR{ns: c.ns})
		if err != nil || s.id != c.id || s.State.SHA != c.sha || (s.State.Replaces != "") != c.replace {
			t.Fatalf("%s: %+v %v", c.name, s, err)
		}
		if c.replace && (s.State.Secret != "S" || !strings.Contains(s.State.render("", "", "", "", nil), "[the walkthrough](#note_7) of @old-bot")) {
			t.Fatalf("%s: %+v", c.name, s.State)
		}
	}
}

func TestStickyOutline(t *testing.T) {
	st := State{}.Update(review.Result{
		Summary:     "s",
		Walkthrough: map[string]string{"api/a.go": "code", "api/a_test.go": "test", "README.md": "doc", "p1/x.go": "import", "p2/x.go": "import", "p3/x.go": "import"},
		Flow:        []review.Step{{Title: "Start", Files: []string{"api/a.go"}}}, Decisions: []review.Decision{{Text: "Retry on failure?"}},
		Story: review.Story{Problem: "p", Before: "a 429 failed the review", After: "the fallback reviews"},
	}, "abcdef1234", []string{"api/a.go", "api/a_test.go", "README.md", "p1/x.go", "p2/x.go", "p3/x.go"}, true)
	st.Report = "https://review.example/r/o/r/1"
	st.Unreviewed = []string{"p2/x.go", "p3/x.go"}
	o := &diff.Outline{
		Added:      []string{"api/a_test.go: TestA"},
		Weakened:   []diff.Flag{{At: "api/a_test.go:9", What: "skip/only: `t.Skip()`"}},
		Mechanical: []diff.Group{{What: "Same edit in 3 files", Files: []string{"p1/x.go", "p2/x.go", "p3/x.go"}}},
	}
	body := st.render("", "", "", "foot", o)
	top, walk, ok := strings.Cut(body, "<summary><strong>Walkthrough")
	if !ok {
		t.Fatalf("no walkthrough:\n%s", body)
	}
	for _, w := range []string{
		"(https://review.example/r/o/r/1)", "- Retry on failure?", "**Before:** a 429 failed the review\\\n**After:** the fallback reviews", "**⚠️ Tests to check**\n- `api/a_test.go:9` skip/only",
		"⚠️ <strong>Not reviewed: 2 files</strong>, past the size one review reads or in a part that failed: no finding covers them</summary>\n<dl>\n<dd>\n<br>\n\n- `p2/x.go`\n- `p3/x.go`",
	} {
		if !strings.Contains(top, w) {
			t.Errorf("above the walkthrough, want %q:\n%s", w, body)
		}
	}
	_, code, _ := strings.Cut(walk, "📂 <strong>Changes: 1 file</strong>") // the first folded section
	code, _, _ = strings.Cut(code, "</details>")
	if !strings.Contains(code, "`api/a.go`") || strings.Contains(code, "a_test.go") || strings.Contains(code, "p1/x.go") || strings.Contains(code, "README") {
		t.Errorf("code table: %s", code)
	}
	for _, w := range []string{"🧪 <strong>Tests: 1 file, 1 new case</strong></summary>", "<br>\n\n- TestA\n\n</dd>", "📄 <strong>Data and docs: 1 file</strong></summary>\n<dl>\n<dd>\n<br>\n\n- `README.md`", "🔁 <strong>Mechanical: 3 files to skim", "- Same edit in 3 files (3)"} {
		if !strings.Contains(walk, w) {
			t.Errorf("folded sections lack %q:\n%s", w, walk)
		}
	}
	if got := parseState(body); len(got.Flow) != 1 || got.Decisions[0].Text != "Retry on failure?" || got.Story.After != "the fallback reviews" || got.Report == "" || len(got.Unreviewed) != 2 {
		t.Errorf("state: %+v", got)
	}
}

type instance string

func (instance) Bot() string                               { return "" }
func (instance) Parse(http.Header, []byte) (*Event, error) { return nil, nil }
func (instance) Open(*Event) (PR, error)                   { return nil, nil }
func (instance) Boxes() bool                               { return false }
func (i instance) Instance() string                        { return string(i) }

// A repo's id is its forge's instance and its number, never its name; no number is no id.
func TestRepoID(t *testing.T) {
	e := &Event{Forge: "gitlab"}
	e.Repository.FullName = "g/p"
	if _, err := RepoID(instance("gitlab.com"), e); err == nil {
		t.Fatal("no repository id: no error")
	}
	e.Repository.ID = 5
	a, _ := RepoID(instance("gitlab.com"), e)
	b, _ := RepoID(instance("git.example.com"), e)
	if a != "gitlab:gitlab.com:5" || a == b {
		t.Fatal(a, b)
	}
}

func TestMention(t *testing.T) {
	m := MentionOf("diffharbor")
	for s, want := range map[string]bool{
		"@diffharbor review": true, "hey @DiffHarbor, why?": true, "@diffharbor": true,
		"@diffharbor-bot hi": false, "mail@diffharbor": false,
	} {
		if m.MatchString(s) != want {
			t.Errorf("%q", s)
		}
	}
	if got := strings.TrimSpace(m.ReplaceAllString("@diffharbor review", "")); got != "review" {
		t.Fatalf("%q", got)
	}
	m = MentionOf("project_1_bot_ab", "mr-agent")
	for s, want := range map[string]bool{"@mr-agent why?": true, "@project_1_bot_ab why?": true, "(@mr-agent) why?": true, "@mr-agent-x": false, "@mr-agent.alice what?": false, "ask @mr-agent.": true, "@mr-agent... hm": true, "@mr why": false} {
		if m.MatchString(s) != want {
			t.Errorf("%q", s)
		}
	}
}

// Folded findings go into the summary, folded and apart from those outside the diff, and don't count as actionable.
func TestSummaryFolded(t *testing.T) {
	lines := diff.NewLines("diff --git a/a.go b/a.go\n--- a/a.go\n+++ b/a.go\n@@ -1 +1,2 @@\n x\n+y\n")
	r := review.Result{Comments: []review.Comment{
		{Path: "a.go", Line: 2, Severity: "major", Title: "inline", Body: "b"},
		{Path: "a.go", Line: 2, Severity: "nit", Title: "name", Body: "b", Fold: true},
		{Path: "b.go", Line: 9, Severity: "minor", Title: "far", Body: "b"},
	}}
	inline, outside, folded := Split(r, nil, lines)
	s := Summary(inline, outside, folded, "f")
	if len(inline) != 1 || len(outside) != 1 || len(folded) != 1 || !strings.Contains(s, "Actionable comments posted: 2") ||
		!strings.Contains(s, "Outside diff range comments (1)") || !strings.Contains(s, "<details>\n<summary>🧹 Nitpick comments: 1</summary><blockquote>") ||
		!strings.Contains(s, "<summary>a.go: 1</summary><blockquote>") || !strings.Contains(s, "`2`: **⚪ Trivial**\n\n**name**") ||
		!strings.Contains(s, "> [!CAUTION]\n> Some comments") || !strings.Contains(s, "> <summary><strong>🟡 Minor</strong> · far · <code>b.go:9</code></summary><blockquote>") ||
		!strings.Contains(s, "<h6>\n<details>\n<summary>ℹ️ Review info</summary>") || !strings.Contains(s, "In a.go around line 2: name") {
		t.Fatalf("%d inline, %d outside, %d folded:\n%s", len(inline), len(outside), len(folded), s)
	}
	if p := Parse(Format(Finding{Comment: r.Comments[1]}, "")); p.Severity != "nit" || p.Title != "name" {
		t.Fatalf("parse nit: %+v", p)
	}
	minor := []Finding{{Comment: review.Comment{Severity: "minor", Fold: true}}}
	minor[0].Title, minor[0].Body = "slow", "b" // its prompt goes under its own name, not under nitpicks
	if s := Summary(nil, nil, minor, "f"); !strings.Contains(s, "No actionable comments") || !strings.Contains(s, "🧹 Minor comments: 1") ||
		!strings.Contains(s, "\n\nMinor comments:\n\nIn  around line 0: slow") || strings.Contains(s, "Nitpick") {
		t.Fatal(s)
	}
}

func TestPrivate(t *testing.T) {
	for _, tc := range []struct {
		event, base string
		want        bool
	}{{"private", "", true}, {"public", "private", true}, {"private", "public", false}, {"internal", "", false}, {"", "", false}} {
		var e Event
		e.Repository.Visibility, e.PullRequest.Base.Repo.Visibility = tc.event, tc.base
		if e.Private() != tc.want {
			t.Errorf("%+v: got %v", tc, e.Private())
		}
	}
}

func TestRisked(t *testing.T) {
	c := func(sev string, fold bool) review.Comment { return review.Comment{Severity: sev, Fold: fold} }
	for _, tc := range []struct {
		name    string
		cs      []review.Comment
		failing int
		want    string
	}{
		{"nothing", nil, 0, "🟢 0/5 · nothing open"},
		{"nits and folded", []review.Comment{c("nit", false), c("minor", true), c("major", true)}, 0, "🟢 1/5 · 3 nits open"},
		{"unknown severity is a minor", []review.Comment{c("", false)}, 0, "🟡 2/5 · 1 minor open"},
		{"unknown severity is a minor too", []review.Comment{c("high", false)}, 0, "🟡 2/5 · 1 minor open"},
		{"one major", []review.Comment{c("major", false), c("nit", false)}, 0, "🟡 3/5 · 1 major, 1 nit open"},
		{"two majors", []review.Comment{c("major", false), c("major", false)}, 0, "🔴 4/5 · 2 majors open"},
		{"failing tests", []review.Comment{c("minor", false)}, 2, "🔴 4/5 · 2 failing tests, 1 minor open"},
		{"failing alone", nil, 1, "🔴 4/5 · 1 failing test open"},
		{"critical", []review.Comment{c("critical", false), c("major", false)}, 0, "🔴 5/5 · 1 critical, 1 major open"},
	} {
		if got := Risked(tc.cs, tc.failing).String(); got != tc.want {
			t.Errorf("%s: %q, want %q", tc.name, got, tc.want)
		}
	}
	st := State{SHA: "a", Summary: "s", Risk: &Risk{Score: 3, Why: "1 major"}} // under the walkthrough
	body := st.render("", "", "", "", nil)
	if !strings.Contains(body, "</details>\n\n**Merge Risk:** 🟡 3/5 · 1 major open · up to `a`") || parseState(body).Risk.Score != 3 {
		t.Fatalf("render: %s", body)
	}
	for _, score := range []int{-1, 6, 99} { // an edited sticky mustn't panic the render
		if body := (State{SHA: "a", Risk: &Risk{Score: score}}).render("", "", "", "", nil); !strings.Contains(body, "Merge Risk") {
			t.Fatalf("score %d: %s", score, body)
		}
	}
	if old := (State{SHA: "a"}).render("", "", "", "", nil); strings.Contains(old, "Merge Risk") || parseState(old).Risk != nil {
		t.Fatal("old sticky shows a risk")
	}
}

// The PR's creation date and author come from GitHub's payload as it is.
func TestEventHeader(t *testing.T) {
	var e Event
	if err := json.Unmarshal([]byte(`{"pull_request":{"number":1,"created_at":"2026-11-02T10:00:00Z","user":{"login":"marco","type":"User"}}}`), &e); err != nil {
		t.Fatal(err)
	}
	if p := e.PullRequest; p.User.Login != "marco" || !p.CreatedAt.Equal(time.Date(2026, 11, 2, 10, 0, 0, 0, time.UTC)) {
		t.Fatalf("%+v", p)
	}
}

// A GET goes again after a 5xx or a short rate limit, a POST doesn't: it may have landed. A long limit is returned.
func TestSendRetries(t *testing.T) {
	calls, after := 0, "0"
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if calls++; calls < 3 {
			w.Header().Set("Retry-After", after)
			w.WriteHeader(http.StatusTooManyRequests)
		}
	}))
	defer s.Close()
	get, _ := http.NewRequest(http.MethodGet, s.URL, nil)
	res, err := Send(s.Client(), get)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != http.StatusOK || calls != 3 {
		t.Fatalf("GET: %d after %d calls", res.StatusCode, calls)
	}
	calls = 0
	post, _ := http.NewRequest(http.MethodPost, s.URL, nil)
	if res, err = Send(s.Client(), post); err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != http.StatusTooManyRequests || calls != 1 {
		t.Fatalf("POST: %d after %d calls", res.StatusCode, calls)
	}
	calls, after = 0, "3600"
	if res, err = Send(s.Client(), get); err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != http.StatusTooManyRequests || calls != 1 {
		t.Fatalf("an hour's limit: %d after %d calls", res.StatusCode, calls)
	}
	calls, after = 0, "30"
	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond) // the job stops while Send waits
	defer cancel()
	get, _ = http.NewRequestWithContext(ctx, http.MethodGet, s.URL, nil)
	if res, err = Send(s.Client(), get); err == nil {
		res.Body.Close()
	}
	if !errors.Is(err, context.DeadlineExceeded) || calls != 1 {
		t.Fatalf("stopped while waiting: %v after %d calls", err, calls)
	}
}

func TestGroups(t *testing.T) {
	st := State{SHA: "a", Files: map[string]string{"p/x/a.go": "A", "p/x/b.go": "B", "c.go": "C | c"}, Flow: []review.Step{
		{Title: "`a.go`: entry", Why: "reads | writes", Files: []string{"p/x/a.go", "gone.go"}},
		{Title: "left the PR", Files: []string{"gone.go"}},
		{Title: "`b.go`: store", Why: "keeps it", Files: []string{"p/x/b.go", "p/x/a.go"}},
	}}
	want := "| Step | Files | Why |\n|---|---|---|\n| `a.go`: entry | `x/a.go` | reads \\| writes |\n| `b.go`: store | `x/b.go` | keeps it |\n| Other | `c.go` | C \\| c |"
	if got := st.groups([]string{"c.go", "p/x/a.go", "p/x/b.go"}); got != want {
		t.Errorf("groups:\n%s\nwant\n%s", got, want)
	}
	if body := st.render("", "", "", "", nil); !strings.Contains(body, want+"\n\n<details>\n<summary><strong>File by file</strong></summary>") || !strings.Contains(body, "| `c.go` | C \\| c |") {
		t.Errorf("render: %s", body)
	}
	if got := st.groups([]string{"a|b.go", "p/x/a.go"}); !strings.Contains(got, "| Other | `a\\|b.go` |") {
		t.Errorf("pipe in a name: %s", got)
	}
	st.Flow = st.Flow[:1] // one step and nothing else to say: the plain table
	if got := st.groups([]string{"p/x/a.go"}); got != "" {
		t.Errorf("one row: %q", got)
	}
}

func TestFormatChecked(t *testing.T) {
	body := "It breaks.\n\nChange it.\n\n_Unverified premise:_ p\n\n" + review.Verified + "seen at a.go:1\n\n_Trigger:_ POST /x"
	got := Format(Finding{Comment: review.Comment{Severity: "minor", Title: "T", Body: body}}, "")
	if !strings.Contains(got, "Change it.\n\n_Unverified premise:_ p\n\n<details>\n<summary>"+checkedFold+"</summary>") {
		t.Errorf("format: %s", got)
	}
	if c := Parse(got); c.Body != body || c.Evidence != "seen at a.go:1" || c.Title != "T" {
		t.Errorf("parse: %+v", c)
	}
	if c := Parse(Format(Finding{Comment: review.Comment{Severity: "minor", Body: review.Verified + "e"}}, "")); c.Body != review.Verified+"e" {
		t.Errorf("no body: %q", c.Body)
	}
}

func TestChecked(t *testing.T) {
	if got := Checked("0123456789", nil); got != "🔎 _Checked at 0123456._" {
		t.Errorf("no calls: %s", got)
	}
	got := Checked("0123456789", []string{"read a.go", "bash echo ```"})
	if !strings.HasPrefix(got, "<details>\n<summary>🔎 Checked at 0123456</summary>") || !strings.Contains(got, "```text\nread a.go\nbash echo '''\n```") {
		t.Errorf("calls: %s", got)
	}
	if c := Clean(got + "\n\nFixed."); c != "Fixed." { // a later prompt gets the answer only
		t.Errorf("clean: %q", c)
	}
}

// prunePR is a PR with reviews posted: Prune reads them and rewrites those that change.
type prunePR struct {
	PR
	notes   []Note
	revised map[int64]string
}

func (p *prunePR) Summaries() ([]Note, error) { return p.notes, nil }
func (p *prunePR) Revise(id int64, body string) error {
	p.revised[id] = body
	return nil
}

// A resolved finding's prompt leaves the reviews' prompt for all issues; the open ones, the groups that still hold
// one and everything around the block stay as posted.
func TestPrune(t *testing.T) {
	f := func(path string, line int, title, fix string) Finding {
		return Finding{Comment: review.Comment{Path: path, Line: line, Severity: "major", Title: title, Body: "Why.\n\nMore, with ``` in it.", Fix: fix}, OnDiff: true}
	}
	a, b, c, out, minor := f("a.go", 1, "Leak", "x()\n"), f("a.go", 1, "Leak twice", ""), f("b.go", 7, "Race", ""), f("c.go", 3, "Outside", ""), f("d.go", 9, "Small", "")
	out.OnDiff = false
	thread := func(id string, c Finding, resolved bool) Thread {
		return Thread{ID: id, Resolved: resolved, Body: Format(c, "suggestion") + Seal(c)}
	}
	first := Summary([]Finding{a, b, c}, []Finding{out}, []Finding{minor}, "info")
	second := Summary([]Finding{c}, nil, nil, "info")
	none := Summary(nil, nil, nil, "info")
	p := &prunePR{notes: []Note{{ID: 1, Body: first, Ours: true}, {ID: 2, Body: second, Ours: true}, {ID: 3, Body: none, Ours: true}, {ID: 4, Body: first}, {ID: 5, Body: first, Ours: true, Alias: true}}, revised: map[int64]string{}}

	Prune(p, []Thread{thread("a", a, true), thread("b", b, false), thread("c", c, false)}, map[string]bool{"c": true})
	got := p.revised[1]
	head, prompt, _ := strings.Cut(got, allPromptsFold)
	for _, gone := range []string{a.Prompt(), c.Prompt()} {
		if strings.Contains(prompt, gone) {
			t.Errorf("still in the prompt: %q\n%s", gone, got)
		}
	}
	for _, kept := range []string{b.Prompt(), out.Prompt(), minor.Prompt(), "Inline comments:", "Outside diff comments:", "Minor comments:", "ℹ️ Review info"} {
		if !strings.Contains(prompt, kept) {
			t.Errorf("gone from the prompt: %q\n%s", kept, got)
		}
	}
	// what is around the block is untouched: the summary's own copies of the findings, its ending
	if _, end, _ := strings.Cut(first, "<h6>"); !strings.HasPrefix(first, head) || !strings.HasSuffix(got, end) {
		t.Errorf("more than the prompt changed:\n%s", got)
	}
	// its only prompt gone: no block left, the rest stands
	if want := strings.Replace(none, "**No actionable comments were generated in this review.**", "**Actionable comments posted: 1**", 1); p.revised[2] != want {
		t.Errorf("emptied:\n%s\nwant:\n%s", p.revised[2], want)
	}
	if _, ok := p.revised[3]; ok || len(p.revised) != 2 {
		t.Errorf("revised %v: only our reviews with a resolved finding's prompt change", p.revised)
	}

	// a second run changes nothing; a finding an open thread repeats word for word stays
	p.notes, p.revised = []Note{{ID: 1, Body: got, Ours: true}}, map[int64]string{}
	Prune(p, []Thread{thread("a", a, true), thread("c", c, true), thread("b", b, true), thread("b2", b, false)}, nil)
	if len(p.revised) != 0 {
		t.Errorf("revised again: %v", p.revised)
	}
	// an entry that starts like the resolved one and goes on stays whole, before it or after
	short, long := f("e.go", 2, "Twin", ""), f("e.go", 2, "Twin", "")
	long.Body += "\n\nAnd one more paragraph."
	for _, order := range [][]Finding{{long, short, b}, {short, long}, {b, long, short}} {
		p.notes, p.revised = []Note{{ID: 1, Body: Summary(order, nil, nil, "info"), Ours: true}}, map[int64]string{}
		Prune(p, []Thread{thread("s", short, true), thread("l", long, false)}, nil)
		if _, prompt, _ := strings.Cut(p.revised[1], allPromptsFold); !strings.Contains(prompt, long.Prompt()) || strings.Count(prompt, "Twin") != 1 {
			t.Errorf("longer twin:\n%s", p.revised[1])
		}
	}
	// every thread resolved and nothing else in it: the block goes
	p.notes = []Note{{ID: 1, Body: Summary([]Finding{a, b}, nil, nil, "info"), Ours: true}}
	Prune(p, []Thread{thread("a", a, true), thread("b", b, true)}, nil)
	if got := p.revised[1]; strings.Contains(got, allPromptsFold) || !strings.Contains(got, "**Actionable comments posted: 2**\n\n<h6>") {
		t.Errorf("all resolved:\n%s", got)
	}
}

// Each retry logs host and path, never the query: it may carry a token.
func TestSendLogsRetry(t *testing.T) {
	var buf strings.Builder
	log.SetOutput(&buf)
	t.Cleanup(func() { log.SetOutput(os.Stderr) })
	calls := 0
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if calls++; calls == 1 {
			w.Header().Set("Retry-After", "0")
			w.WriteHeader(http.StatusBadGateway)
		}
	}))
	defer s.Close()
	get, _ := http.NewRequest(http.MethodGet, s.URL+"/repos/a?token=secret", nil)
	res, err := Send(s.Client(), get)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	got := buf.String()
	if !strings.Contains(got, "retrying GET "+get.URL.Host+"/repos/a in 0s: 502 Bad Gateway") || strings.Contains(got, "secret") {
		t.Fatalf("log: %q", got)
	}
}
