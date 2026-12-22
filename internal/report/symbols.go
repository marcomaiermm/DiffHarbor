package report

import (
	"bufio"
	"bytes"
	"cmp"
	"diffharbor/internal/diff"
	"diffharbor/internal/proc"
	"go/ast"
	"go/parser"
	"go/printer"
	"go/token"
	"io/fs"
	"path"
	"regexp"
	"strings"
)

// Symbol is a declaration the page explains when a name in the diff is hovered: what it is, where it lives,
// what names it elsewhere.
type Symbol struct {
	Kind  string   `json:"kind"`           // function, method, type, constant, variable, "field of T", "method of T"
	Pkg   string   `json:"pkg,omitempty"`  // the unit it is declared in, to tell pkg.Name apart; known for Go only
	Unit  string   `json:"unit,omitempty"` // what the language calls Pkg: "package"
	Sig   string   `json:"sig"`            // the declaration without its body
	Doc   string   `json:"doc,omitempty"`
	Path  string   `json:"path"`
	Line  int      `json:"line"`
	Refs  []Ref    `json:"refs,omitempty"`  // the first maxRefs places that name it
	Uses  int      `json:"uses"`            // all of them
	Files int      `json:"files"`           // in how many files
	Here  []string `json:"here,omitempty"`  // exact: the lines of the diff's files that name it, path:line
	Exact bool     `json:"exact,omitempty"` // its uses are codegraph's, resolved; else lines that name it
	State string   `json:"state,omitempty"` // what the PR did to it: "new", "changed", "signature"; "" nothing
	Sev   string   `json:"sev,omitempty"`   // the heaviest finding on it that matters: "critical", "major"
	Calls []string `json:"-"`               // exact: the declarations it names, path NUL name: the page's graphs
	// exact: the first maxRefs places outside the diff's files that name it, and how many: what the change reaches
	Outside       []Ref    `json:"-"`
	NOutside      int      `json:"-"`
	NOutsideTests int      `json:"-"` // of NOutside, the places in test files, also past the maxRefs kept
	HereKind      []string `json:"-"` // exact: the index's kind of each Here entry: calls, references, renders, reads …
	// exact, in the diff's files: the tests that reach it through the index's uses, nearest first: "a_test.go
	// TestSave"; Partial, past what a walk reads. Untested: no test reaches it, not even by name: see cgTests.
	Tests             []string `json:"-"`
	Partial, Untested bool     `json:"-"`
	From, To          int      `json:"-"` // exact: its lines by the index, from a decorator or a doc maybe
	owner             string   // exact: a method's type by the index, see declKey
	Ways              []Way    `json:"-"` // exact, in the diff's files: how the code reaches it, see cgTests
	// exact, a declaration the diff adds or changes: the requests it sends to systems outside the repo, itself or
	// within a few calls, see outside.go
	Requests []OutsideCall `json:"-"`
	Stores   []StorePath   `json:"-"` // the same, the queries it runs: the map's tables (spec 6.13)
	// a declaration the PR adds or changes: up to 3 indexes into Data.Nodes, 1-based, the first station below it
	// toward each table or system it reaches (uses spec 9.2). That station's JUp is the joint from this declaration
	// into it, with Up 0: the declaration is no station of its own.
	Reach []int `json:"reach,omitempty"`
	// exact: the places past the maxRefs kept, path, line and the declaration they sit in: the uses pass counts the
	// other lines of their declarations that name it (decision 28)
	past []Ref
	down []routeCall // exact, a declaration the diff adds or changes: its calls in line order, for the route
}

// Way is how the code reaches a declaration: from a route it registers ("GET", "/x/{id}", where), or from a
// declaration nothing calls but a runner ("CALL", its name, where), down a chain of calls.
type Way struct {
	Method, Route, Path string
	Line                int
	Chain               []Hop // the first it runs first, the declaration last
}

// Hop is a declaration on a way, and the line of the one before that names it (In, At; 0 when unknown).
type Hop struct {
	Name, Path, In string
	Owner          string `json:"owner,omitempty"` // a method's type, see declKey
	Line, At       int
	Call           string `json:"-"` // how that line names it: "inv.Validate()", see callAt; "" unknown
	Shape          int    `json:"-"` // the structure of the joint at At: a 1-based index into Data.Shapes, 0 none
	Rel            string `json:"-"` // the joint's relation, as Ref.Rel
}

// Ref is a line that names a symbol, and the declaration it sits in.
type Ref struct {
	Path string `json:"path"`
	Line int    `json:"line"`
	In   string `json:"in,omitempty"`
	Text string `json:"text"` // the line, trimmed and cut
	// uses spec 9.2: the structure the use sits in (1-based into Data.Shapes, 0 none; the lines of one declaration
	// share one), the relation ("call", "iface", "render", "tie"; "" named), the interface it goes through, the
	// station of the declaration it sits in (1-based into Data.Nodes), and whether it sits in a test file
	Shape int    `json:"sh,omitempty"`
	Rel   string `json:"rel,omitempty"`
	Via   string `json:"via,omitempty"`
	Up    int    `json:"up,omitempty"`
	Test  bool   `json:"t,omitempty"`
	owner string // In's, a method's type: see declKey
}

// Shape is the code structure from a declaration down to the uses it marks (component 31, uses spec 9.2).
type Shape struct {
	Path string     `json:"p"`
	Span [2]int     `json:"s"` // the declaration's first and last line
	Rows []ShapeRow `json:"r"`
}

// ShapeRow is a row of a Shape: a container on the way to a use, the use, a fold of the entries off the way, or a
// run of levels past the depth bound.
type ShapeRow struct {
	Kind  string      `json:"k"` // section 5's kinds, "fold", "levels"
	Depth int         `json:"d"`
	Text  string      `json:"t,omitempty"`
	Line  int         `json:"l,omitempty"`
	Use   bool        `json:"u,omitempty"` // the row holds a marked use
	Cond  *ShapeCond  `json:"c,omitempty"` // under an if: where its condition's name comes from
	N     int         `json:"n,omitempty"` // fold, levels: how many
	Kept  []ShapeLeaf `json:"e,omitempty"` // fold: the entries kept, nearest the way
	More  *[2]int     `json:"m,omitempty"` // fold, levels: the first and last line of the others
}

// ShapeCond is a condition's name and the line and text that give it its value.
type ShapeCond struct {
	Name string `json:"n"`
	Line int    `json:"l"`
	Text string `json:"t"`
}

// ShapeLeaf is an entry a fold keeps.
type ShapeLeaf struct {
	Kind string `json:"k"`
	Text string `json:"t"`
	Line int    `json:"l"`
	Use  bool   `json:"u,omitempty"`
}

// Node is a station of a way (component 30, uses spec 9.2): shared by every way through it, so Data.Nodes is a
// forest. Up and Down are 1-based indexes into Data.Nodes, 0 none.
type Node struct {
	Name   string `json:"n"`
	Kind   string `json:"k"`           // "decl", "route", "call-in", "table", "subquery", "system"
	Method string `json:"m,omitempty"` // a route's
	Path   string `json:"p,omitempty"`
	Line   int    `json:"l,omitempty"`
	State  string `json:"s,omitempty"`  // "new", "changed", "signature", "outside"
	Part   string `json:"pt,omitempty"` // the map's part label
	Sev    string `json:"v,omitempty"`  // the heaviest blocking finding on it
	Find   string `json:"f,omitempty"`  // that finding's card anchor
	Up     int    `json:"u,omitempty"`  // the next station toward an entry
	JUp    *Joint `json:"ju,omitempty"` // the joint to Up; on a Reach's first station, with Up 0, from the declaration
	Down   int    `json:"d,omitempty"`  // the next station down from a route, or toward a table or system
	JDown  *Joint `json:"jd,omitempty"`
	End    *End   `json:"e,omitempty"` // the way stops here
}

// Joint is the link between two stations: its relation, the interface it goes through, its place and structure.
type Joint struct {
	Rel   string `json:"r"`
	Via   string `json:"via,omitempty"`
	Path  string `json:"p"`
	Line  int    `json:"l"`
	Shape int    `json:"sh,omitempty"`
}

// End is why a way stops at a station: section 4's ends ("route", "main", "nocaller", "tests", "table", "subquery",
// "system", "bound", "cycle", "value", "byname", "nograph") and its argument.
type End struct {
	Kind string `json:"k"`
	Text string `json:"t,omitempty"`
}

// gofmt prints as gofmt does: tabs indent, spaces align, so a column stays a column at any tab width.
var gofmt = printer.Config{Mode: printer.UseSpaces | printer.TabIndent, Tabwidth: 8}

const (
	maxRefs, maxSymbols = 20, 3000
	maxFiles, maxSize   = 20000, 512 << 10
	maxSig, maxDoc      = 1500, 800
	maxText, maxCalls   = 120, 80
)

var (
	ident = regexp.MustCompile(`[A-Za-z_$][\w$]+`)
	// decl is a declaration at the start of a line, its name in group 1: Go, TypeScript, Python, Rust, Kotlin …
	decl    = regexp.MustCompile(`^(?:export\s+)?(?:default\s+)?(?:pub(?:\([\w:]+\))?\s+)?(?:async\s+)?(func|function\*?|def|class|type|interface|enum|struct|trait|impl|fn|const|let|var)\s+(?:\([^)]*\)\s*)?([A-Za-z_$][\w$]*)`)
	codeExt = map[string]bool{
		".go": true, ".ts": true, ".tsx": true, ".js": true, ".jsx": true, ".mjs": true, ".cjs": true,
		".py": true, ".rs": true, ".java": true, ".kt": true, ".swift": true, ".rb": true, ".php": true, ".cs": true,
	}
)

// Declared are the names the diff's added and removed lines declare, by decl: no checkout read.
func Declared(diffText string) []string {
	var out []string
	for l := range strings.SplitSeq(diffText, "\n") {
		if l != "" && (l[0] == '+' || l[0] == '-') && !strings.HasPrefix(l, "+++") && !strings.HasPrefix(l, "---") {
			if m := decl.FindStringSubmatch(strings.TrimSpace(l[1:])); m != nil {
				out = append(out, m[2])
			}
		}
	}
	return out
}

// Symbols indexes sb's checkout for the names the diff shows: their declarations (Go parsed, other languages
// by the line that declares them) and who names them: codegraph's resolved edges where the review indexed the
// checkout, else the lines that name them, by name. The index's queries run in sb, as the repo's user. With an index,
// also how each use connects (uses spec 9.2): the structures, the stations of the ways, and whether the page's budget
// cut a structure (Data.Shapes, Data.Nodes, Data.UsesCut).
func Symbols(sb *proc.Sandbox, diffText string) (syms map[string][]Symbol, shapes []Shape, nodes []Node, over bool) {
	wanted := map[string]bool{}
	for l := range strings.SplitSeq(diffText, "\n") {
		if strings.HasPrefix(l, "@@") { // the declaration a hunk is in
			l = " " + l[strings.LastIndex(l, "@@")+2:]
		}
		if l != "" && strings.ContainsRune("+- ", rune(l[0])) && !strings.HasPrefix(l, "+++") && !strings.HasPrefix(l, "---") {
			for _, w := range ident.FindAllString(l[1:], -1) {
				wanted[w] = true
			}
		}
	}
	syms = map[string][]Symbol{}
	ms := mentions{refs: map[string][]Ref{}, uses: map[string]int{}, files: map[string]map[string]bool{}}
	n := 0
	root, err := sb.Pinned() // as root, in the PR's checkout: its symlinks don't reach out of it
	if err != nil {
		return syms, nil, nil, false
	}
	defer root.Close()
	_ = fs.WalkDir(root.FS(), ".", func(rel string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil //nolint:nilerr // an unreadable directory: index the rest
		}
		if d.IsDir() {
			if rel != "." && (strings.HasPrefix(d.Name(), ".") || skipDir[d.Name()]) {
				return fs.SkipDir
			}
			return nil
		}
		if d.Type()&fs.ModeSymlink != 0 || !codeExt[path.Ext(rel)] || n >= maxFiles { // a link: its target's counted
			return nil
		}
		src, err := diff.ReadIn(root, rel, maxSize)
		if err != nil {
			return nil //nolint:nilerr // left out, like a large file
		}
		n++
		if path.Ext(rel) == ".go" {
			goDecls(rel, src, wanted, syms)
		} else {
			lineDecls(rel, src, wanted, syms)
		}
		ms.scan(rel, src, wanted)
		return nil
	})
	total := 0
	for name, ss := range syms {
		own := map[Ref]bool{}
		for _, s := range ss {
			own[Ref{Path: s.Path, Line: s.Line}] = true
		}
		var rs []Ref
		for _, r := range ms.refs[name] {
			if !own[Ref{Path: r.Path, Line: r.Line}] && len(rs) < maxRefs {
				rs = append(rs, r)
			}
		}
		for i := range ss {
			ss[i].Refs, ss[i].Uses, ss[i].Files = rs, max(ms.uses[name]-len(ss), 0), len(ms.files[name])
		}
		if total += len(ss); total > maxSymbols {
			delete(syms, name)
		}
	}
	paths := diff.Paths(diffText)
	if idx := codegraph(sb, sb.Repo(), wanted, paths); idx != nil {
		changed := map[string]bool{}
		for _, p := range paths {
			changed[p] = true
		}
		added := diff.RightLines(diffText, false)
		idx.exact(root, changed, added, syms)
		idx.tests(sb, root, changed, syms)
		idx.outside(sb, root, changed, added, syms)
		shapes, nodes, over = idx.uses(sb, root, changed, added, syms)
	}
	return syms, shapes, nodes, over
}

// mentions is the lines that name what the diff shows, by name: the first few, how many, in which files.
type mentions struct {
	refs  map[string][]Ref
	uses  map[string]int
	files map[string]map[string]bool
}

// scan adds a file's lines that name a wanted name, comments aside, each with the declaration it sits in.
func (ms mentions) scan(path string, src []byte, wanted map[string]bool) {
	in := ""
	sc := bufio.NewScanner(bytes.NewReader(src))
	sc.Buffer(nil, maxSize)
	for i := 1; sc.Scan(); i++ {
		l := sc.Text()
		if m := decl.FindStringSubmatch(l); m != nil {
			in = m[2]
		}
		if commentLine.MatchString(strings.TrimSpace(l)) {
			continue
		}
		for _, w := range ident.FindAllString(l, -1) {
			if !wanted[w] {
				continue
			}
			if len(ms.refs[w]) < maxRefs*2 { // room for the declarations' own lines, dropped later
				ms.refs[w] = append(ms.refs[w], Ref{Path: path, Line: i, In: in, Text: cut(strings.TrimSpace(l), maxText)})
			}
			ms.uses[w]++
			if ms.files[w] == nil {
				ms.files[w] = map[string]bool{}
			}
			ms.files[w][path] = true
		}
	}
}

// kinds names a declaration's keyword in words no language owns: a Go func and a Python def are both a function.
var kinds = map[string]string{
	"func": "function", "function": "function", "fn": "function", "def": "function",
	"class": "type", "struct": "type", "interface": "type", "trait": "type", "enum": "type",
	"var": "variable", "let": "variable", "const": "constant",
}

var skipDir = map[string]bool{"node_modules": true, "vendor": true, "dist": true, "build": true, "target": true, "out": true, "testdata": true}

// goDecls adds the package-level declarations of a Go file, and the fields and methods of its types.
func goDecls(path string, src []byte, wanted map[string]bool, syms map[string][]Symbol) {
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, path, src, parser.ParseComments|parser.SkipObjectResolution)
	if err != nil {
		return
	}
	pkg := f.Name.Name
	add := func(name *ast.Ident, kind string, sig ast.Node, prefix string, docs ...*ast.CommentGroup) {
		if !wanted[name.Name] {
			return
		}
		var b strings.Builder
		b.WriteString(prefix)
		_ = gofmt.Fprint(&b, fset, sig)
		doc := ""
		for _, d := range docs {
			if doc = strings.TrimSpace(d.Text()); doc != "" {
				break
			}
		}
		syms[name.Name] = append(syms[name.Name], Symbol{
			Kind: cmp.Or(kinds[kind], kind), Pkg: pkg, Unit: "package", Sig: cut(b.String(), maxSig), Doc: cut(doc, maxDoc),
			Path: path, Line: fset.Position(name.Pos()).Line,
		})
	}
	for _, d := range f.Decls {
		switch d := d.(type) {
		case *ast.FuncDecl:
			kind := "func"
			if d.Recv != nil {
				kind = "method"
			}
			add(d.Name, kind, &ast.FuncDecl{Recv: d.Recv, Name: d.Name, Type: d.Type}, "", d.Doc)
		case *ast.GenDecl:
			for _, s := range d.Specs {
				switch s := s.(type) {
				case *ast.TypeSpec:
					add(s.Name, "type", s, "type ", s.Doc, d.Doc)
					var fields *ast.FieldList
					of := "field of "
					switch t := s.Type.(type) {
					case *ast.StructType:
						fields = t.Fields
					case *ast.InterfaceType:
						fields, of = t.Methods, "method of "
					}
					if fields == nil {
						continue
					}
					for _, fl := range fields.List {
						for _, n := range fl.Names {
							add(n, of+s.Name.Name, fl.Type, n.Name+" ", fl.Doc, fl.Comment)
						}
					}
				case *ast.ValueSpec:
					for _, n := range s.Names {
						add(n, d.Tok.String(), s, d.Tok.String()+" ", s.Doc, s.Comment, d.Doc)
					}
				}
			}
		}
	}
}

// lineDecls adds what a line at the start of a file of another language declares, with the comment above it as
// its doc and, for a block that only declares (an interface, a type), the block.
func lineDecls(path string, src []byte, wanted map[string]bool, syms map[string][]Symbol) {
	ls := strings.Split(string(src), "\n")
	for i, l := range ls {
		m := decl.FindStringSubmatch(l)
		if m == nil || !wanted[m[2]] {
			continue
		}
		sig := strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(l), "{"))
		if strings.HasSuffix(strings.TrimSpace(l), "{") && typeDecl.MatchString(l) {
			end := i + 1
			for end < len(ls) && end-i < 25 && !strings.HasPrefix(ls[end], "}") {
				end++
			}
			sig = strings.Join(ls[i:min(end+1, len(ls))], "\n")
		} else if _, n := signature(ls[i:]); n > 1 { // parameters over several lines: all of them
			sig = strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(strings.Join(ls[i:i+n], "\n")), "{"))
		} else if k := strings.IndexByte(l, '='); (m[1] == "const" || m[1] == "let" || m[1] == "var") && k > 0 && !fnValue.MatchString(strings.TrimSpace(l[k+1:])) {
			n, closed := statement(ls[i:]) // a value over several lines, a schema's object, a type's "<…>": all of it
			sig = strings.TrimRight(strings.Join(ls[i:i+n], "\n"), " \t")
			if !closed {
				sig += "\n…"
			}
		}
		var doc []string
		for j := i - 1; j >= 0; j-- {
			if n := attribute(ls[:j+1]); n > 0 { // between the comment and what it documents
				j -= n - 1
				continue
			}
			t := strings.TrimSpace(ls[j])
			if !commentLine.MatchString(t) && !strings.HasPrefix(t, `"""`) {
				break
			}
			doc = append([]string{strings.TrimSpace(strings.TrimSuffix(strings.TrimLeft(t, "/*#-\" "), "*/"))}, doc...)
		}
		syms[m[2]] = append(syms[m[2]], Symbol{
			Kind: cmp.Or(kinds[strings.TrimSuffix(m[1], "*")], m[1]), Sig: cut(sig, maxSig),
			Doc: cut(strings.TrimSpace(strings.Join(doc, "\n")), maxDoc), Path: path, Line: i + 1,
		})
	}
}

// attribute is how many lines the attribute ls ends with takes, Rust's and PHP's "#[…]"; 0 when it ends with none.
func attribute(ls []string) int {
	for n := 1; n <= len(ls) && n <= maxSigLines; n++ {
		t := strings.TrimSpace(ls[len(ls)-n])
		if strings.HasPrefix(t, "#[") {
			return n
		}
		if n == 1 && (!strings.HasSuffix(t, "]") || commentLine.MatchString(t)) { // a comment can end in "]" too
			return 0
		}
		if t == "" {
			return 0
		}
	}
	return 0
}

// maxSigLines is the lines a signature reads at most.
const maxSigLines = 25

// statement is the lines of ls the statement ls[0] starts takes: until its brackets ( [ { and a type's < close, at
// most maxSigLines; closed is false when they didn't. A "<" or ">" with a space before it compares.
func statement(ls []string) (n int, closed bool) {
	depth := 0
	for n = 0; n < len(ls) && n < maxSigLines; n++ {
		t := strings.TrimSpace(ls[n])
	scan:
		for j := 0; j < len(t); j++ {
			c, prev := t[j], byte(' ')
			if j > 0 {
				prev = t[j-1]
			}
			switch {
			case c == '"' || c == '\'' || c == '`':
				k := strings.IndexByte(t[j+1:], c)
				if k < 0 {
					break scan
				}
				j += k + 1
			case c == '/' && j+1 < len(t) && t[j+1] == '/':
				break scan
			case c == '(' || c == '[' || c == '{', c == '<' && prev != ' ':
				depth++
			case c == ')' || c == ']' || c == '}', c == '>' && prev != '=' && (j == 0 || prev != ' '):
				depth--
			}
		}
		if depth <= 0 {
			return n + 1, true
		}
	}
	return n, false
}

var (
	// fnValue is a value that's a function, after a const's, let's or var's "=": "async (a) =>", "function (", "func(".
	fnValue = regexp.MustCompile(`^(?:async\s+)?(?:(function|func)\b|\(|<|[A-Za-z_$][\w$]*\s*=>)`)
	// sigGap is a separator a closing bracket follows, the lines of a signature on one: "a: number; }" -> "a: number }".
	sigGap = regexp.MustCompile(`[,;](\s*[)\]}>])`)
)

// signature is what callers see of the declaration ls[0] starts, on one line, and n the lines of ls it takes: the
// lines its brackets ( [ < keep open, up to its body (a function's "{" or Python's ":", kept; an arrow function's
// "=>"). A const's, let's or var's ends at its "=", unless the value is a function: its value is its behaviour.
func signature(ls []string) (sig string, n int) {
	kind := ""
	if m := decl.FindStringSubmatch(ls[0]); m != nil {
		kind = m[1]
	}
	value := kind == "const" || kind == "let" || kind == "var"
	body := kind == "func" || kind == "fn" || strings.HasPrefix(kind, "function") // its body opens with "{"
	arrow := false
	var b strings.Builder
	depth, braces, done := 0, 0, false
	for ; n < len(ls) && n < maxSigLines && !done; n++ {
		t := strings.TrimSpace(ls[n])
		end := len(t)
	scan:
		for j := 0; j < len(t); j++ {
			c, next := t[j], byte(0)
			if j+1 < len(t) {
				next = t[j+1]
			}
			switch {
			case c == '"' || c == '`' || c == '\'' && kind != "fn": // Rust's lifetimes aren't quotes
				k := strings.IndexByte(t[j+1:], c)
				if k < 0 {
					break scan
				}
				j += k + 1
			case c == '/' && next == '/', c == '#' && kind == "def":
				end = j
				break scan
			case (c == '=' || c == '-') && next == '>': // an arrow, no bracket
				if j++; arrow && depth == 0 && braces == 0 {
					end, done = j+1, true
					break scan
				}
			case (c == '<' || c == '>') && next == '=': // a comparison
				j++
			case c == '(' || c == '[' || c == '<':
				depth++
			case c == ')' || c == ']' || c == '>':
				depth--
			case c == '{':
				before := strings.TrimRight(t[:j], " \t")
				typ := strings.HasSuffix(before, "struct") || strings.HasSuffix(before, "interface") ||
					before != "" && strings.ContainsRune(":|&,", rune(before[len(before)-1])) // a return type's "{"
				if body && depth == 0 && braces == 0 && !typ {
					end, done = j+1, true
					break scan
				}
				braces++
			case c == '}':
				braces--
			case c == ':' && kind == "def" && depth == 0:
				end, done = j+1, true
				break scan
			case c == '=' && next != '=' && value && depth == 0 && braces == 0 && !strings.ContainsRune("=!<>+-*/%&|^?:", rune(t[max(j-1, 0)])):
				rest := strings.TrimSpace(t[j+1:])
				m := fnValue.FindStringSubmatch(rest)
				if m == nil {
					end, done = j, true
					break scan
				}
				value, body, arrow = false, m[1] != "", m[1] == ""
			}
		}
		piece := strings.TrimSpace(t[:end])
		if b.Len() > 0 && piece != "" && !strings.ContainsRune("([<", rune(b.String()[b.Len()-1])) && !strings.ContainsRune(")]>,;", rune(piece[0])) {
			b.WriteByte(' ')
		}
		b.WriteString(piece)
		done = done || depth <= 0
	}
	return sigGap.ReplaceAllString(b.String(), "$1"), n
}

// same is whether two signatures are the same but for their spacing.
func same(a, b string) bool {
	strip := func(s string) string { return strings.Join(strings.Fields(s), "") }
	return strip(a) == strip(b)
}

func cut(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + " …"
}
