package review

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"diffharbor/internal/diff"
	"diffharbor/internal/proc"
)

// seamQuery reads the review's codegraph indexes for the uses that cross parts: the declarations whose lines a part
// changes (the innermost one of each changed line, a removed line at the line before it), and every use of one from a
// file of the diff. Node's built-in SQLite, as Go's stdlib has none. An index below the root (a Go module's) holds its
// files' paths without its prefix; one that is missing or unreadable is skipped.
const seamQuery = `
const { DatabaseSync } = require("node:sqlite");
const { dbs, lines, files } = JSON.parse(require("fs").readFileSync(0, "utf8"));
const out = [];
for (const { db: file, prefix } of dbs) try {
  const db = new DatabaseSync(file, { readOnly: true });
  const own = files.filter(p => p.startsWith(prefix)).map(p => p.slice(prefix.length));
  const nodes = db.prepare("select id, name, file_path path, start_line line, end_line end from nodes where kind not in ('file', 'import')" +
    " and file_path in (select value from json_each(?))").all(JSON.stringify(own));
  const byPath = Map.groupBy(nodes, n => n.path);
  const changed = new Map(); // id -> the declaration, with every part that changes it
  for (const [at, part] of Object.entries(lines)) {
    const i = at.lastIndexOf(":"), p = at.slice(0, i), l = +at.slice(i + 1);
    if (!p.startsWith(prefix)) continue;
    let best;
    for (const n of byPath.get(p.slice(prefix.length)) ?? []) {
      if (n.line <= l && l <= n.end && (!best || n.end - n.line < best.end - best.line)) best = n;
    }
    if (!best) continue;
    if (!changed.has(best.id)) changed.set(best.id, { ...best, path: prefix + best.path, parts: new Set() });
    changed.get(best.id).parts.add(part);
  }
  if (!changed.size) continue;
  const uses = db.prepare("select e.target tid, e.kind, e.line, s.name sname, s.file_path spath from edges e join nodes s on s.id = e.source" +
    " where e.kind in ('calls', 'references', 'instantiates', 'extends', 'implements') and e.target in (select value from json_each(?1))" +
    " and s.file_path in (select value from json_each(?2))").all(JSON.stringify([...changed.keys()]), JSON.stringify(own));
  for (const u of uses) {
    const t = changed.get(u.tid);
    for (const part of t.parts) out.push({ name: t.name, path: t.path, line: t.line, part, kind: u.kind, by: u.sname, at: prefix + u.spath, use: u.line });
  }
} catch {}
process.stdout.write(JSON.stringify(out));
`

// seam is a use across parts: the declaration Name at Path:Line, changed in Part, that By names at At:Use.
type seam struct {
	Name, Path, Kind, By, At string
	Line, Part, Use          int
}

// maxSeams is the uses across parts a part's prompt lists each way.
const maxSeams = 30

// seams is, for each of parts, the uses of a declaration it changes from another part's file, and of one another
// part changes from its own files: what a reviewer of one part alone misses. mods are the directories below repo
// with an index of their own. "" for a part with none; nil without an index or past a minute.
func seams(ctx context.Context, sb *proc.Sandbox, repo string, mods []string, parts []string) []string {
	lines := map[string]int{} // "path:line" a part adds, changes or removes a line at -> that part, 1-based
	in := map[string][]int{}  // file -> the parts that hold a piece of it
	for k, d := range parts {
		diff.EachLine(d, func(at, l string) {
			switch l[0] {
			case '+':
				lines[at] = k + 1
			case '-': // at the line after it, maybe the next declaration's head: the line before is in the one it left
				i := strings.LastIndexByte(at, ':')
				if n, _ := strconv.Atoi(at[i+1:]); n > 1 {
					at = at[:i+1] + strconv.Itoa(n-1)
				}
				lines[at] = k + 1
			}
		})
		for _, p := range diff.Paths(d) {
			in[p] = append(in[p], k+1)
		}
	}
	type db struct {
		DB     string `json:"db"`
		Prefix string `json:"prefix"`
	}
	var dbs []db
	for _, m := range append([]string{"."}, mods...) {
		dbs = append(dbs, db{filepath.Join(repo, filepath.FromSlash(m), ".codegraph", "codegraph.db"), strings.TrimPrefix(m+"/", "./")})
	}
	// the root's index holds a module's files too, as plain code: a deeper index answers for its own
	slices.SortFunc(dbs, func(a, b db) int { return len(b.Prefix) - len(a.Prefix) })
	b, _ := json.Marshal(map[string]any{"dbs": dbs, "lines": lines, "files": slices.Collect(maps.Keys(in))})
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	cmd := sb.Command(ctx, "/", nil, "node", "-e", seamQuery)
	cmd.Stdin = bytes.NewReader(b)
	got, err := cmd.Output()
	var ss []seam
	if err != nil || json.Unmarshal(got, &ss) != nil {
		return nil
	}
	return seamNotes(ss, in, len(parts))
}

// seamNotes is each part's section of the uses that cross into or out of it; in is the parts each file is in.
func seamNotes(ss []seam, in map[string][]int, n int) []string {
	out, into := make([][]string, n), make([][]string, n) // by part: its changes used elsewhere, its uses of others'
	seen := map[string]bool{}
	for _, s := range ss {
		if s.Part < 1 || s.Part > n || slices.Contains(in[s.At], s.Part) {
			continue // a use within the part, or in a file the part shares: its reviewer sees both ends
		}
		decl := fmt.Sprintf("`%s` (%s:%d)", s.Name, s.Path, s.Line)
		at := s.At + ":" + strconv.Itoa(s.Use)
		key := fmt.Sprint(decl, at, s.Part)
		if seen[key] {
			continue
		}
		seen[key] = true
		for _, k := range in[s.At] {
			into[k-1] = append(into[k-1], fmt.Sprintf("- %s in `%s` %s %s, changed in part %d", at, s.By, s.Kind, decl, s.Part))
		}
		out[s.Part-1] = append(out[s.Part-1], fmt.Sprintf("- %s ← %s in `%s` (%s, part %s)", decl, at, s.By, s.Kind, partList(in[s.At])))
	}
	notes := make([]string, n)
	for k := range n {
		if len(out[k])+len(into[k]) == 0 {
			continue
		}
		var w strings.Builder
		w.WriteString("\n## Uses across parts (code graph)\n\nAnother reviewer reads the other end of each. Check that every use still fits the change; a break you find: report it on your line.\n")
		if len(out[k]) > 0 {
			fmt.Fprintf(&w, "\nDeclarations this part changes, used in other parts' files:\n%s\n", strings.Join(firstSeams(out[k]), "\n"))
		}
		if len(into[k]) > 0 {
			fmt.Fprintf(&w, "\nUses in this part's files of declarations other parts change:\n%s\n", strings.Join(firstSeams(into[k]), "\n"))
		}
		notes[k] = w.String()
	}
	return notes
}

// firstSeams is ls up to maxSeams, then a line saying how many more.
func firstSeams(ls []string) []string {
	if len(ls) <= maxSeams {
		return ls
	}
	return append(ls[:maxSeams:maxSeams], fmt.Sprintf("- … %d more", len(ls)-maxSeams))
}

// partList names part numbers: "2" or "2, 3".
func partList(ks []int) string {
	s := make([]string, len(ks))
	for i, k := range ks {
		s[i] = strconv.Itoa(k)
	}
	return strings.Join(s, ", ")
}
