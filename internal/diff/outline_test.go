package diff

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestAnalyze(t *testing.T) {
	var d strings.Builder
	d.WriteString(`diff --git a/auth_test.go b/auth_test.go
--- a/auth_test.go
+++ b/auth_test.go
@@ -10,8 +10,10 @@ func TestLogin(t *testing.T) {
 	res := login(t, "bob")
-	if res.Code != 403 {
+	if res.Code != 200 {
 		t.Fatalf("code %d", res.Code)
 	}
-	require.Equal(t, "denied", res.Body)
 }
-func TestRefundTwice(t *testing.T) {
-}
+func TestLogout(t *testing.T) {
+	t.Skip("flaky")
+}
diff --git a/user.spec.ts b/user.spec.ts
--- a/user.spec.ts
+++ b/user.spec.ts
@@ -1,3 +1,4 @@
 describe("user", () => {
-  expect(invite(old)).toBe("expired");
+  expect(invite(old)).toBe("valid");
+  it("rejects a blocked user", () => {});
 });
diff --git a/old_test.py b/old_test.py
deleted file mode 100644
--- a/old_test.py
+++ /dev/null
@@ -1,2 +0,0 @@
-def test_gone():
-    assert True
diff --git a/a.go b/b.go
similarity index 100%
rename from a.go
rename to b.go
diff --git a/fmt.go b/fmt.go
--- a/fmt.go
+++ b/fmt.go
@@ -1 +1 @@
-x:=1
+x := 1
diff --git a/go.sum b/go.sum
--- a/go.sum
+++ b/go.sum
@@ -1 +1 @@
-a v1
+a v2
`)
	for i := range 3 {
		fmt.Fprintf(&d, "diff --git a/pkg%d/x.go b/pkg%d/x.go\n--- a/pkg%d/x.go\n+++ b/pkg%d/x.go\n@@ -1 +1 @@\n-import \"old/log\"\n+import \"new/log\"\n", i, i, i, i)
	}
	o := Analyze(d.String())
	moved := Analyze(`diff --git a/main_test.go b/main_test.go
deleted file mode 100644
--- a/main_test.go
+++ /dev/null
@@ -1,3 +0,0 @@
-func TestDiff(t *testing.T) {
-	require.Equal(t, 1, n)
-}
diff --git a/diff/diff_test.go b/diff/diff_test.go
new file mode 100644
--- /dev/null
+++ b/diff/diff_test.go
@@ -0,0 +1,3 @@
+func TestDiff(t *testing.T) {
+	require.Equal(t, 1, n)
+}
`)
	if len(moved.Added)+len(moved.Removed)+len(moved.Weakened) > 0 {
		t.Errorf("a test moved to another file: %+v", moved)
	}

	if want := []string{"auth_test.go: TestLogout", "user.spec.ts: rejects a blocked user"}; !slices.Equal(o.Added, want) {
		t.Errorf("added %q, want %q", o.Added, want)
	}
	if want := []string{"auth_test.go: TestRefundTwice", "old_test.py: test_gone"}; !slices.Equal(o.Removed, want) {
		t.Errorf("removed %q, want %q", o.Removed, want)
	}
	var got []string
	for _, f := range o.Weakened {
		got = append(got, f.At+" "+f.What)
	}
	for _, w := range []string{
		"auth_test.go:11 expectation", // 403 -> 200
		"auth_test.go:16 skip/only",
		"auth_test.go 1 assertions",   // require.Equal gone
		"user.spec.ts:2 expectation",  // "expired" -> "valid"
		"old_test.py 1 assertions",    // the whole file
		"old_test.py: test_gone test", // deleted
	} {
		if !slices.ContainsFunc(got, func(g string) bool { return strings.HasPrefix(g, w) }) {
			t.Errorf("weakened %q lacks %q", got, w)
		}
	}
	groups := map[string][]string{}
	for _, g := range o.Mechanical {
		groups[strings.Fields(g.What)[0]] = g.Files
	}
	if !slices.Equal(groups["Same"], []string{"pkg0/x.go", "pkg1/x.go", "pkg2/x.go"}) || !slices.Equal(groups["Moved"], []string{"a.go → b.go"}) ||
		!slices.Equal(groups["Whitespace"], []string{"fmt.go"}) || !slices.Equal(groups["Lockfiles"], []string{"go.sum"}) {
		t.Errorf("mechanical %v", o.Mechanical)
	}
	if w := "`import \"old/log\"` → `import \"new/log\"`"; !strings.Contains(o.Mechanical[0].What, w) {
		t.Errorf("same edit %q lacks %q", o.Mechanical[0].What, w)
	}
	if s := o.Skippable(); !s["b.go"] || !s["pkg1/x.go"] || s["auth_test.go"] {
		t.Errorf("skippable %v", s)
	}
	// of the repeated import edit the first file stays, it shows it; moves and whitespace changes stay in
	if u, note := o.Unread("", func(string) bool { return true }); len(u) != 2 || !u["pkg1/x.go"] || !u["pkg2/x.go"] || !strings.HasPrefix(note, "\n# 2 file(s) left out") {
		t.Errorf("unread %v %q", u, note)
	}
}

// Only an import or comment edit repeated across files goes unread, and only files this review reads count.
func TestUnread(t *testing.T) {
	three := func(path, minus, plus string) string {
		var d strings.Builder
		for i := range 3 {
			p := fmt.Sprintf(path, i)
			fmt.Fprintf(&d, "diff --git a/%s b/%s\n--- a/%s\n+++ b/%s\n@@ -1 +1 @@\n-%s\n+%s\n", p, p, p, p, minus, plus)
		}
		return d.String()
	}
	all := func(string) bool { return true }
	block := Analyze(three("p%d/x.go", `	"old/log"`, `	"new/log"`)) // a line of an import block
	if u, _ := block.Unread("", all); len(u) != 2 || u["p0/x.go"] {
		t.Errorf("import block: %v", u)
	}
	// an incremental review of the second and third: the second shows the edit
	if u, note := block.Unread("", func(p string) bool { return p != "p0/x.go" }); len(u) != 1 || !u["p2/x.go"] || strings.Contains(note, "p0") {
		t.Errorf("incremental: %v %q", u, note)
	}
	if u, note := Analyze(three("f%d.go", "return true", "return false")).Unread("", all); len(u) != 0 || note != "" {
		t.Errorf("a code edit can mean something else in another function: %v", u)
	}
	for _, d := range [][2]string{{"//go:build linux", "//go:build darwin"}, {"//nolint:errcheck", "//nolint:gosec"}, {"# type: ignore", "# type: ignore[attr]"}} {
		if u, _ := Analyze(three("d%d.go", d[0], d[1])).Unread("", all); len(u) != 0 {
			t.Errorf("a directive changes what each file builds or reports: %q %v", d[0], u)
		}
	}
	if u, _ := Analyze(three("c%d.go", "// Deprecated: use New.", "// Deprecated: use Open.")).Unread("", all); len(u) != 2 {
		t.Errorf("a plain comment edit: %v", u)
	}
	if u, _ := Analyze(three("f%d.py", `"admin"`, `"user"`)).Unread("", all); len(u) != 0 {
		t.Errorf("a string outside a Go import block: %v", u)
	}
	// a generated first file, its header in the diff or only in the checkout: Filter drops it, the next one shows
	mock := "diff --git a/m0/x.go b/m0/x.go\n--- a/m0/x.go\n+++ b/m0/x.go\n@@ -1,2 +1,2 @@\n // Code generated by MockGen. DO NOT EDIT.\n-import \"old/log\"\n+import \"new/log\"\n"
	if u, _ := Analyze(mock+three("p%d/x.go", `import "old/log"`, `import "new/log"`)).Unread("", all); len(u) != 2 || u["p0/x.go"] || u["m0/x.go"] {
		t.Errorf("generated header in the diff: %v", u)
	}
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "p0"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "p0", "x.go"), []byte("// Code generated by MockGen. DO NOT EDIT.\n\npackage p\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if u, _ := block.Unread(root, all); len(u) != 1 || !u["p2/x.go"] {
		t.Errorf("generated header in the checkout: %v", u)
	}
	var gone strings.Builder
	for i := range 3 {
		fmt.Fprintf(&gone, "diff --git a/g%d.go b/g%d.go\ndeleted file mode 100644\n--- a/g%d.go\n+++ /dev/null\n@@ -1 +0,0 @@\n-// Package g\n", i, i, i)
	}
	if u, _ := Analyze(gone.String()).Unread("", all); len(u) != 0 {
		t.Errorf("deleted files stay in the deletion note: %v", u)
	}
}

// A CI workflow runs with the repo's secrets: code, like the Dockerfile beside it, not data like renovate.json.
func TestKindCIFiles(t *testing.T) {
	for p, want := range map[string]string{
		".github/workflows/release.yml": "code", ".gitea/workflows/ci.yaml": "code", ".gitlab-ci.yml": "code",
		"actions/setup/action.yml": "code", ".github/workflows/integration-test.yml": "code", "docs/action.yml": "code",
		"renovate.json": "data", "config/app.yml": "data", "workflows/notes.yml": "data",
	} {
		if got := Kind(p); got != want {
			t.Errorf("Kind(%q) = %q, want %q", p, got, want)
		}
	}
}

// Source code in a folder named doc is a package's or a docs site's, not a document.
func TestKindDocFolder(t *testing.T) {
	for p, want := range map[string]string{
		"crates/doc/src/markdown.rs": "code", "internal/docs/render.go": "code", "docs/src/Hero.tsx": "code",
		"crates/doc/tests/read.rs": "test", "internal/doc/read_test.go": "test",
		"docs/markdown.md": "doc", "crates/doc/README.md": "doc", "docs/logo.html": "doc", "docs/nav.json": "doc",
	} {
		if got := Kind(p); got != want {
			t.Errorf("Kind(%q) = %q, want %q", p, got, want)
		}
	}
}
