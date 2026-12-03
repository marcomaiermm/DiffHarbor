package report

import (
	"cmp"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"diffharbor/internal/review"
)

// guide is the Guide view (Guide spec 1): the change in the review's steps, one page each, after an overview.
type guide struct {
	Story review.Story
	Stops []gstop
	Facts []gfact // the tiles under the overview's route: one line each, the list opens below
}

// gfact is a tile of the overview: a kind of fact, the worst of it in one line (Warn "crit" or "major" colours it),
// and the list it opens, with a link to where the page says it all.
type gfact struct {
	Key, Label, Value, Warn string
	Items                   []glink
	Href, HrefText          string
}

type glink struct{ Text, Href, Note string }

// gcall is a call of the route at a stop: its number in its flow ("A3"), who calls whom, how, and the line.
type gcall struct {
	No, From, To, How, Code, At, Status string
}

// gstop is a step of the reading order as a page: the guide's texts, its files, what outside the PR names its
// changed declarations, the findings in its files.
type gstop struct {
	N                        int
	Title, Why, Check        string
	Pill, Full               string // the bar's name: what it does, the files left to Full, the whole title in plain text
	IO                       *review.StepIO
	Background, Detail       string
	Files                    []gfile
	Elsewhere                []gelse // files the title names that another stop shows
	Reach                    []greach
	NReach                   int // places outside the PR in all, tests left out
	Findings                 []*card // on code the stop shows: its hunks (gfile.Open), all of a file it shows whole
	Also                     []*card // in its files, outside that code
	At, AtHref               string  // the first hunk it picks, "person.service.ts:542"; "" when it shows its files whole
	Calls                    []gcall
	Blockers, Majors, Minors int
	Nits                     int // apart from the minors, as the findings label them
}

type gfile struct {
	Path     string
	Add, Del int
	Open     string // the hunks the stop shows, their indexes in the file's diff; "" all of them
	First    bool   // the file of the stop's first picked hunk: its Stop N mark
	hunks    [][2]int
	open     []int
}

// gelse is a file a stop's title names that another stop shows.
type gelse struct {
	Path string
	Stop int
}

// greach is a changed declaration of the stop and how many places outside the PR name it.
type greach struct {
	Name, Path string
	N          int
}

const maxGuideReach = 5

// guideView is the Guide of v's reading order; nil without one (a PR the guide pass gave no steps).
func (v *view) guideView() *guide {
	if len(v.Flow) == 0 || v.NSteps == 0 {
		return nil
	}
	v.routeCode()
	g := &guide{Story: v.Story}
	for i, vs := range v.Steps[:v.NSteps] { // a step's texts and files from one Flow entry, numbered as the report's
		fs := v.Flow[vs.Flow-1]
		st := gstop{N: i + 1, Title: fs.Title, Why: fs.Why, Check: fs.Check, IO: fs.IO, Background: fs.Background, Detail: fs.Detail}
		st.Pill, st.Full = pillOf(fs.Title)
		in := map[string]bool{}
		for _, f := range vs.Files {
			in[f.Path] = true
			st.Files = append(st.Files, gfile{Path: f.Path, Add: f.Add, Del: f.Del, hunks: hunkSpans(f)})
		}
		for _, m := range mdSpan.FindAllStringSubmatch(fs.Title, -1) {
			if m[1] == "" { // a label, no `code`
				continue
			}
			for j, o := range v.Steps[:v.NSteps] {
				for _, f := range o.Files {
					if !in[f.Path] && (f.Path == m[1] || strings.HasSuffix(f.Path, "/"+m[1])) {
						st.Elsewhere = append(st.Elsewhere, gelse{f.Path, j + 1})
						in[f.Path] = true
					}
				}
			}
		}
		for name, ss := range v.Symbols {
			for _, s := range ss {
				if in[s.Path] && s.State != "" && s.NOutside > s.NOutsideTests {
					n := s.NOutside - s.NOutsideTests
					st.Reach, st.NReach = append(st.Reach, greach{name, s.Path, n}), st.NReach+n
				}
			}
		}
		slices.SortFunc(st.Reach, func(a, b greach) int { return cmp.Or(cmp.Compare(b.N, a.N), cmp.Compare(a.Name, b.Name)) })
		st.Reach = st.Reach[:min(len(st.Reach), maxGuideReach)]
		spans := v.stopSpans(st.N, fs)
		if v.Route == nil { // no route: the findings in its files are the stop's, each opens its hunk
			for i := range v.found {
				if p, l := v.findingAt(i); in[p] && l > 0 {
					spans[p] = append(spans[p], [2]int{l, l})
				}
			}
		}
		st.pick(spans)
		for i, k := range v.found {
			if !slices.ContainsFunc(k.Paths, func(p string) bool { return in[p] }) { // Place is the part's label, not the path
				continue
			}
			if v.Route != nil && !st.shows(v.findingAt(i)) {
				st.Also = append(st.Also, k)
				continue
			}
			st.Findings = append(st.Findings, k)
			switch k.Sev {
			case "critical":
				st.Blockers++
			case "major":
				st.Majors++
			case "nit":
				st.Nits++
			default:
				st.Minors++
			}
		}
		st.Calls = v.stopCalls(st.N)
		g.Stops = append(g.Stops, st)
	}
	g.Facts = v.facts(g)
	return g
}

// stopSpans is the lines of each file that hold stop n's code: the declarations of its route nodes that its texts
// are about (stopNodes). A declaration's lines are the index's, else read off the file (declEnd).
func (v *view) stopSpans(n int, fs review.Step) map[string][][2]int {
	spans := map[string][][2]int{}
	for _, x := range v.stopNodes(n, fs) {
		if x.Path == "" || x.Line < 1 {
			continue
		}
		s := [2]int{x.Line, declEnd(v.Sources[x.Path], x.Line)}
		for _, ss := range v.Symbols {
			for _, y := range ss {
				if y.Path == x.Path && y.Line == x.Line && y.To >= y.Line {
					s = [2]int{min(cmp.Or(y.From, y.Line), y.Line), y.To}
				}
			}
		}
		spans[x.Path] = append(spans[x.Path], s)
	}
	return spans
}

// stopNodes is the route's nodes of stop n that its texts are about: the flows through the nodes whose names its
// title, why, check and case say the most words of; all of the stop's nodes when they say none.
// ponytail: word overlap, no stemming ("face" isn't "faces"); a stop's flows from the guide pass if it misses.
func (v *view) stopNodes(n int, fs review.Step) []RNode {
	if v.Route == nil {
		return nil
	}
	text := fs.Title + " " + fs.Why + " " + fs.Check
	if fs.IO != nil {
		text += " " + fs.IO.Before + " " + fs.IO.After
	}
	said := map[string]bool{}
	for _, w := range nameWords(text) {
		said[w] = true
	}
	var mine []RNode
	score, best := map[string]int{}, 0
	for _, x := range v.Route.Nodes {
		if x.Stop != n {
			continue
		}
		mine = append(mine, x)
		for _, w := range nameWords(x.Label[strings.LastIndex(x.Label, ".")+1:]) {
			if said[w] {
				score[x.ID]++
			}
		}
		best = max(best, score[x.ID])
	}
	if best == 0 {
		return mine
	}
	flows := map[string]bool{}
	for _, e := range v.Route.Edges {
		if e.Flow != "" && (score[e.From] == best || score[e.To] == best) {
			flows[e.Flow] = true
		}
	}
	on := map[string]bool{}
	for _, e := range v.Route.Edges {
		if flows[e.Flow] {
			on[e.From], on[e.To] = true, true
		}
	}
	return slices.DeleteFunc(mine, func(x RNode) bool { return score[x.ID] < best && !on[x.ID] })
}

// nameWords is s's words in lower case, a name's camelCase and snake_case parts apart, without the short ones and
// those every other name has (get, handle …).
func nameWords(s string) []string {
	var out []string
	w := []rune{}
	flush := func() {
		if x := strings.ToLower(string(w)); len(w) > 2 && !commonWords[x] {
			out = append(out, x)
		}
		w = w[:0]
	}
	var prev rune
	for _, r := range s {
		switch {
		case !unicode.IsLetter(r) && !unicode.IsDigit(r):
			flush()
		case unicode.IsUpper(r) && unicode.IsLower(prev):
			flush()
			w = append(w, r)
		default:
			w = append(w, r)
		}
		prev = r
	}
	flush()
	return out
}

var commonWords = map[string]bool{"get": true, "set": true, "for": true, "with": true, "from": true, "and": true, "the": true, "new": true, "handle": true, "has": true, "all": true}

// declEnd is the last line of the declaration that starts at line n of src: its closing bracket at its own indent,
// else the line before the next one indented no deeper; n when src doesn't have it.
func declEnd(src string, n int) int {
	lines := strings.Split(src, "\n")
	if n < 1 || n > len(lines) {
		return n
	}
	base := indent(lines[n-1])
	for i := n; i < len(lines); i++ {
		t := strings.TrimSpace(lines[i])
		if t == "" || indent(lines[i]) > base || strings.HasPrefix(t, ")") || strings.HasPrefix(t, "]") { // a signature's own lines
			continue
		}
		if (strings.HasPrefix(t, "}") || t == "end") && indent(lines[i]) == base {
			return i + 1
		}
		return i
	}
	return len(lines)
}

// hunkSpans is the new lines each of f's hunks shows, first to last; one that only removes, the line it is at.
func hunkSpans(f *file) [][2]int {
	var out [][2]int
	fresh := false
	for _, l := range f.Lines {
		if l.Class == "hunk" {
			at := 0
			if m := hunk.FindStringSubmatch(l.Text); m != nil {
				at, _ = strconv.Atoi(m[2])
			}
			out, fresh = append(out, [2]int{at, at}), true
			continue
		}
		if n, err := strconv.Atoi(l.No); err == nil && len(out) > 0 {
			if h := &out[len(out)-1]; fresh {
				*h, fresh = [2]int{n, n}, false
			} else {
				h[1] = n
			}
		}
	}
	return out
}

// pick opens each file's hunks that overlap its spans, the rest fold; a file none overlaps shows whole. The first
// picked hunk is the stop's At.
func (st *gstop) pick(spans map[string][][2]int) {
	for i := range st.Files {
		f := &st.Files[i]
		f.open = nil
		for j, h := range f.hunks {
			if slices.ContainsFunc(spans[f.Path], func(s [2]int) bool { return s[0] <= h[1] && h[0] <= s[1] }) {
				f.open = append(f.open, j)
			}
		}
		if f.open == nil || len(f.open) == len(f.hunks) {
			f.open = nil
			continue
		}
		var ix []string
		for _, j := range f.open {
			ix = append(ix, strconv.Itoa(j))
		}
		f.Open = strings.Join(ix, " ")
		if st.At == "" {
			l := strconv.Itoa(f.hunks[f.open[0]][0])
			f.First, st.At, st.AtHref = true, f.Path[strings.LastIndex(f.Path, "/")+1:]+":"+l, f.Path+":"+l
		}
	}
}

// shows is whether the stop shows line l of path: whole or in a hunk it opens. A finding on the file, no line, is the
// file's; one in a file the stop doesn't show (its title names it) stays as it was.
func (st *gstop) shows(path string, l int) bool {
	for _, f := range st.Files {
		if f.Path == path {
			return l == 0 || f.open == nil || slices.ContainsFunc(f.open, func(j int) bool { return f.hunks[j][0] <= l && l <= f.hunks[j][1] })
		}
	}
	return true
}

// findingAt is the path and line of v.found[i]: its review.Comment's, "" and 0 for a card without one.
func (v *view) findingAt(i int) (string, int) {
	if i < len(v.Findings) {
		return v.Findings[i].Path, v.Findings[i].Line
	}
	return "", 0
}

// stopCalls is the route's calls into and out of stop n's declarations, in flow order.
func (v *view) stopCalls(n int) []gcall {
	if v.Route == nil {
		return nil
	}
	node := map[string]RNode{}
	for _, x := range v.Route.Nodes {
		node[x.ID] = x
	}
	var out []gcall
	for _, e := range v.Route.Edges {
		a, b := node[e.From], node[e.To]
		if a.Stop != n && b.Stop != n {
			continue
		}
		c := gcall{From: a.Label, To: b.Label, Code: e.Code, At: e.At, Status: e.Status}
		if e.Flow != "" {
			c.No = e.Flow + strconv.Itoa(e.Order)
		}
		c.How = cmp.Or(e.Verb, map[string]string{"http": "request", "interface": "via " + e.Via, "request": "request", "call": "call", "db": "query"}[e.Kind], e.Kind)
		if e.Status == "affected" {
			c.How = "outside the PR, still calls it"
		}
		out = append(out, c)
	}
	return out
}

// routeCode sets each edge's Code from the line it is on: the call's expression, the Sequence's arrow label.
// The route is copied first: the caller's Data keeps its own.
func (v *view) routeCode() {
	if v.Route == nil {
		return
	}
	r := *v.Route
	r.Edges = slices.Clone(r.Edges)
	node := map[string]RNode{}
	for _, x := range r.Nodes {
		node[x.ID] = x
	}
	for i, e := range r.Edges {
		p, l, ok := strings.Cut(e.At, ":")
		n, _ := strconv.Atoi(l)
		src := v.Sources[p]
		if !ok || n < 1 || src == "" {
			continue
		}
		lines := strings.SplitN(src, "\n", n+1)
		if len(lines) < n {
			continue
		}
		r.Edges[i].Code = callText(lines[n-1], node[e.To].Label)
	}
	v.Route = &r
}

// maxCallText is the runes of an arrow's label.
const maxCallText = 44

// callText is the call of name on line: "svc.Create(ctx, req)", from the receiver to the closing parenthesis;
// the trimmed line when the name isn't called on it.
func callText(line, name string) string {
	line = strings.TrimSpace(line)
	short := name[strings.LastIndexAny(name, "./")+1:]
	if i := strings.Index(line, short+"("); short != "" && i >= 0 {
		s := i
		for s > 0 && (line[s-1] == '.' || line[s-1] == '_' || unicode.IsLetter(rune(line[s-1])) || unicode.IsDigit(rune(line[s-1]))) {
			s--
		}
		d, e := 0, len(line)
		for j := i + len(short); j < len(line); j++ {
			if line[j] == '(' {
				d++
			} else if line[j] == ')' {
				if d--; d == 0 {
					e = j + 1
					break
				}
			}
		}
		line = line[s:e]
	}
	if i := strings.Index(line, " //"); i >= 0 {
		line = line[:i]
	}
	line = strings.TrimSpace(strings.TrimSuffix(line, "{"))
	if r := []rune(line); len(r) > maxCallText {
		line = string(r[:maxCallText-1]) + "…"
	}
	return line
}

// facts is the overview's tiles, each only when it has something to say.
func (v *view) facts(g *guide) []gfact {
	p := &v.Page
	var fs []gfact
	stopOf := map[string]int{}
	for _, st := range g.Stops {
		for _, k := range st.Findings {
			if stopOf[k.ID] == 0 {
				stopOf[k.ID] = st.N
			}
		}
	}
	if len(v.found) > 0 {
		f := gfact{Key: "findings", Label: "Findings"}
		n := map[string]int{}
		for _, k := range v.found {
			n[k.Sev]++
			l := glink{Text: k.Title, Href: "#" + k.ID, Note: "not at a stop"}
			if s := stopOf[k.ID]; s > 0 {
				l.Note = "stop " + strconv.Itoa(s)
			}
			f.Items = append(f.Items, l)
		}
		var parts []string
		for _, s := range [][3]string{{"critical", "blocker", "blockers"}, {"major", "major", "major"}, {"minor", "minor", "minor"}, {"nit", "nit", "nits"}} {
			if n[s[0]] > 0 {
				parts = append(parts, plural(n[s[0]], s[1], s[2]))
			}
		}
		f.Value = strings.Join(parts, ", ")
		f.Warn = map[bool]string{true: "crit"}[n["critical"] > 0]
		if f.Warn == "" && n["major"] > 0 {
			f.Warn = "major"
		}
		fs = append(fs, f)
	}
	if p.Tickets.Shown && len(p.Tickets.Cards) > 0 {
		f := gfact{Key: "tickets", Label: "Tickets", Value: plural(len(p.Tickets.Cards), "ticket", "tickets"), Href: "#tickets", HrefText: "Open the tickets"}
		if len(p.Tickets.Cards) == 1 {
			c := p.Tickets.Cards[0]
			f.Label, f.Value = "Ticket "+c.Key, cmp.Or(c.State, c.Title)
		}
		for _, c := range p.Tickets.Cards {
			f.Items = append(f.Items, glink{Text: c.Key + " " + c.Title, Href: "#" + c.ID, Note: c.State})
		}
		fs = append(fs, f)
	}
	f := gfact{Key: "before", Label: "Before you merge", Value: "Nothing open", Href: "#before", HrefText: "Open Before you merge"}
	if n := len(p.Before); n > 0 {
		f.Value, f.Warn = plural(n, "thing", "things")+" to know", "major"
	}
	for _, k := range p.Before {
		f.Items = append(f.Items, glink{Text: k.Title, Href: "#" + k.ID})
	}
	fs = append(fs, f)
	if len(v.Schema) > 0 {
		f := gfact{Key: "database", Label: "Database", Value: plural(len(v.Schema), "table", "tables"), Href: "#changes", HrefText: "Open the database view"}
		if n := len(v.Migrations); n > 0 {
			f.Value += ", " + plural(n, "migration", "migrations")
		}
		for _, t := range v.Schema {
			l := glink{Text: "`" + t.Name + "`", Note: t.Kind}
			if len(t.Risks) > 0 {
				l.Note, f.Warn = t.Kind+"; "+strings.Join(t.Risks, "; "), "major"
			}
			f.Items = append(f.Items, l)
		}
		fs = append(fs, f)
	}
	if v.Infra != nil && len(v.Infra.Resources) > 0 {
		f := gfact{Key: "infra", Label: "Infrastructure", Href: "#changes", HrefText: "Open the infrastructure view"}
		n := 0
		for _, r := range v.Infra.Resources {
			if r.State != "" {
				n++
				f.Items = append(f.Items, glink{Text: "`" + r.Addr + "`", Note: r.State})
			}
		}
		f.Value = plural(n, "block", "blocks") + " changed"
		fs = append(fs, f)
	}
	f = gfact{Key: "tests", Label: "Tests", Value: "No test deleted or weakened", Href: "#tests", HrefText: "Open Tests"}
	if n := len(p.Tests.Cards); n > 0 {
		f.Value, f.Warn = plural(n, "change", "changes")+" to read", "major"
	}
	for _, k := range p.Tests.Cards {
		f.Items = append(f.Items, glink{Text: k.Title, Href: "#" + k.ID})
	}
	fs = append(fs, f)
	if len(v.Mechanical) > 0 {
		f := gfact{Key: "routine", Label: "Routine changes", Href: "#read", HrefText: "Open the diff"}
		n := 0
		for _, mg := range v.Mechanical {
			k := len(mg.Files) + len(mg.Names)
			n += k
			f.Items = append(f.Items, glink{Text: mg.What, Note: plural(k, "file", "files")})
		}
		f.Value = plural(n, "file", "files") + " off the route"
		fs = append(fs, f)
	}
	if p.given > 0 {
		f := gfact{Key: "read", Label: "What the review read", Value: strconv.Itoa(p.given-p.unread) + " of " + plural(p.given, "file", "files"), Href: "#covered", HrefText: "Open What the review covered"}
		if p.unread > 0 {
			f.Warn = "major"
		}
		paths, _ := v.unread()
		for _, x := range paths {
			f.Items = append(f.Items, glink{Text: "`" + x + "`", Note: "not read"})
		}
		fs = append(fs, f)
	}
	if t := p.Team; len(t.Rows) > 0 {
		f := gfact{Key: "team", Label: "Who knows this code", Value: people(t.Names), Href: "#team", HrefText: "Open Who changed this code"}
		if t.NoMember != "" {
			f.Warn, f.Items = "major", []glink{{Text: t.NoMember}}
		}
		for _, r := range t.Rows {
			f.Items = append(f.Items, glink{Text: r.Label, Href: "#" + r.ID, Note: r.Changed})
		}
		fs = append(fs, f)
	}
	return fs
}

// pillOf is a stop's name in the bar and its whole title, plain: "`a.ts`: start a job" is "Start a job" there, the
// files are the cards' and the tooltip's.
func pillOf(title string) (pill, full string) {
	full = strings.ReplaceAll(title, "`", "")
	pill = title
	if i := strings.LastIndex(title, "`: "); strings.HasPrefix(title, "`") && i > 0 && i+3 < len(title) {
		r, n := utf8.DecodeRuneInString(title[i+3:])
		pill = string(unicode.ToUpper(r)) + title[i+3+n:]
	}
	return pill, full
}

// people is the team tile's value: who committed to the files in 12 months, at most two by name.
func people(names []string) string {
	switch len(names) {
	case 0:
		return "Nobody in 12 months"
	case 1, 2:
		return strings.Join(names, ", ")
	}
	return names[0] + ", " + names[1] + " and " + plural(len(names)-2, "other", "others")
}
