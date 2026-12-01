package review

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"diffharbor/internal/proc"
)

// Each end of a use across parts reads it: the part that changes the declaration, and the part whose file uses it.
// A use within one part, or from a file two parts share, its reviewer sees whole.
func TestSeamNotes(t *testing.T) {
	in := map[string][]int{"a.go": {1}, "b.go": {2}, "c.go": {1}, "s.go": {1, 2}}
	ss := []seam{
		{Name: "Save", Path: "a.go", Line: 10, Part: 1, Kind: "calls", By: "Handle", At: "b.go", Use: 42},
		{Name: "Save", Path: "a.go", Line: 10, Part: 1, Kind: "calls", By: "Handle", At: "b.go", Use: 42}, // twice in the index
		{Name: "Save", Path: "a.go", Line: 10, Part: 1, Kind: "calls", By: "Run", At: "c.go", Use: 5},     // same part
		{Name: "Save", Path: "a.go", Line: 10, Part: 1, Kind: "calls", By: "Both", At: "s.go", Use: 7},    // shared file
	}
	got := seamNotes(ss, in, 3)
	if !strings.Contains(got[0], "`Save` (a.go:10) ← b.go:42 in `Handle` (calls, part 2)") || strings.Contains(got[0], "c.go") ||
		strings.Contains(got[0], "s.go") || strings.Count(got[0], "b.go:42") != 1 {
		t.Errorf("part 1: %q", got[0])
	}
	if !strings.Contains(got[1], "- b.go:42 in `Handle` calls `Save` (a.go:10), changed in part 1") {
		t.Errorf("part 2: %q", got[1])
	}
	if got[2] != "" {
		t.Errorf("part 3 has no use across parts: %q", got[2])
	}
	var many []seam
	for i := range maxSeams + 3 {
		many = append(many, seam{Name: "Save", Path: "a.go", Line: 10, Part: 1, Kind: "calls", By: "Handle", At: "b.go", Use: i + 1})
	}
	if got := seamNotes(many, in, 2); !strings.Contains(got[0], "- … 3 more") || strings.Count(got[1], "\n- ") != maxSeams+1 {
		t.Errorf("past maxSeams: %q", got[0])
	}
}

// The query finds the innermost declaration of a changed line, a removed one too, and its uses from another part's
// file, for each part that changes it; in a Go module's own index too, a module without one skipped.
func TestSeamsQuery(t *testing.T) {
	if _, err := exec.LookPath("node"); err != nil {
		t.Skip("no node")
	}
	sb := &proc.Sandbox{Dir: t.TempDir()}
	if err := errors.Join(os.Mkdir(sb.Repo(), 0o755), sb.Pin()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(sb.Close)
	index := func(dir, insert string) {
		f := filepath.Join(sb.Repo(), dir, ".codegraph", "codegraph.db")
		if err := os.MkdirAll(filepath.Dir(f), 0o750); err != nil {
			t.Fatal(err)
		}
		db := `const { DatabaseSync } = require("node:sqlite"); const db = new DatabaseSync(process.argv[1]);
db.exec("create table nodes (id text, kind text, name text, file_path text, start_line int, end_line int);" +
  "create table edges (source text, target text, kind text, line int);" + process.argv[2])`
		if out, err := exec.Command("node", "-e", db, f, insert).CombinedOutput(); err != nil {
			t.Fatal(err, string(out))
		}
	}
	// a.py: class A (1-10) with method save (2-4); b.py's handle calls it, and c.py's K, whose part only removes its
	// last line, and L after it. In mod/, x.go's Get is used by y.go.
	index(".", "insert into nodes values ('c', 'class', 'A', 'a.py', 1, 10), ('m', 'method', 'save', 'a.py', 2, 4),"+
		" ('h', 'function', 'handle', 'b.py', 1, 5), ('k', 'function', 'K', 'c.py', 4, 8), ('l', 'function', 'L', 'c.py', 9, 12);"+
		"insert into edges values ('h', 'm', 'calls', 3), ('h', 'c', 'instantiates', 2), ('h', 'k', 'calls', 4), ('h', 'l', 'calls', 5);")
	index("mod", "insert into nodes values ('g', 'function', 'Get', 'x.go', 1, 3), ('u', 'function', 'use', 'y.go', 1, 3);"+
		"insert into edges values ('u', 'g', 'calls', 2);")
	file := func(p string, at int) string {
		return fmt.Sprintf("diff --git a/%s b/%s\n--- a/%s\n+++ b/%s\n@@ -%d +%d @@\n-old\n+new\n", p, p, p, p, at, at)
	}
	removed := "diff --git a/c.py b/c.py\n--- a/c.py\n+++ b/c.py\n@@ -9,2 +9 @@\n-gone\n next\n"
	parts := []string{file("a.py", 3) + file("mod/x.go", 2) + removed, file("b.py", 1) + file("mod/y.go", 1), file("a.py", 4)}
	got := seams(t.Context(), sb, sb.Repo(), []string{"mod", "gone"}, parts)
	if len(got) != 3 {
		t.Fatalf("seams %q", got)
	}
	for _, w := range []string{"`save` (a.py:2) ← b.py:3 in `handle` (calls, part 2)", "`Get` (mod/x.go:1) ← mod/y.go:2 in `use`", "`K` (c.py:4) ← b.py:4"} {
		if !strings.Contains(got[0], w) {
			t.Errorf("part 1 lacks %q: %q", w, got[0])
		}
	}
	if strings.Contains(got[0], "`A`") || strings.Contains(got[0], "`L`") {
		t.Errorf("the class around the changed method, the function after the removed line: no changed declaration: %q", got[0])
	}
	if !strings.Contains(got[1], "- b.py:3 in `handle` calls `save` (a.py:2), changed in part 1") {
		t.Errorf("part 2: %q", got[1])
	}
	if !strings.Contains(got[2], "`save` (a.py:2) ← b.py:3 in `handle`") {
		t.Errorf("part 3 changes save too: %q", got[2])
	}
}
