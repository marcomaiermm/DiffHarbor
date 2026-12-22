package report

import (
	"cmp"
	"diffharbor/internal/checks"
	"diffharbor/internal/review"
	"html/template"
	"maps"
	"math"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

// guide is the Guide view (Guide spec 1): the change in the review's steps, one page each, after an overview.
type guide struct {
	Story review.Story
	Stops []gstop
	All   gstop   // every changed file with all of its hunks, in the tree's order: the page of the bar's Files, no stop
	Facts []gfact // the tiles under the overview's route: one line each, the list opens below
	// the walk's coverage: the diff's files, those the stops show, and the rest by kind, each group a link to its
	// first file
	NFiles, NWalk int
	Left          []glink
	NLeft         int
	Open          []glink // the status's open items, named, each with its stop
	Activity      []gact  // the overview's Activity: the findings by severity, then the commits
	NFindings     int     // of Activity
}

// gact is a row of the overview's Activity: a finding or a commit.
type gact struct {
	Kind, Sev, Title, Href, Note string // Kind "finding" or "commit"; Note: a finding's stop, a commit's author
	At                           string // a finding's line in the diff, "path:line"
}

// gfact is a tile of the overview: a kind of fact, the worst of it in one line (Warn "crit" or "major" colours it),
// and the list it opens, with a link to where the page says it all.
type gfact struct {
	Key, Label, Value, Warn string
	Items                   []glink
	Href, HrefText          string
}

type glink struct{ Text, Href, Note string }

// gcall is a call of the route at a stop: its number in its flow ("A3"), who calls whom, how, and the line: At
// names the file only where the row before is in another one, Href is the line it opens (without the "#": html/template
// takes "#main.go:12" for a scheme it does not know).
type gcall struct {
	No, From, To, How, Code, At, Href, Status string
}

// gstop is a step of the reading order as a page: the guide's texts, its files, what outside the PR names its
// changed declarations, the findings in its files.
type gstop struct {
	N                        int // 0: guide.All
	Title, Why, Check        string
	Pill, Full               string // the bar's name: what it does, the files left to Full, the whole title in plain text
	IO                       *review.StepIO
	Background, Detail       string
	Files                    []gfile
	Elsewhere                []gelse // files the title names that another stop shows
	Reach                    []greach
	NReach                   int // places outside the PR in all, tests left out
	Add, Del                 int
	Flows                    []string // the route's flows its boxes sit in
	Findings                 []*card  // on code the stop shows: its hunks (gfile.Open), all of a file it shows whole
	Also                     []*card  // in its files, outside that code
	At, AtHref               string   // the first hunk it picks, "person.service.ts:542"; "" when it shows its files whole
	Calls                    []gcall
	CallHow                  bool // a call that isn't a plain call: the table's How column
	Blockers, Majors, Minors int
	Nits                     int      // apart from the minors, as the findings label them
	Since                    bool     // a file of it changed since the last reviewed head
	Ranges                   []grange // the hunks it shows, each with its complexity
	Cards                    []gcard  // the context panel's cards: Ranges, else the hunks the stop shows
}

// gsev is a stop's count of findings of one severity.
type gsev struct {
	N         int
	Sev, Word string
}

// Sevs lists the severities the stop has findings of, the worst first.
func (st *gstop) Sevs() []gsev {
	all := []gsev{{st.Blockers, "critical", "blocker"}, {st.Majors, "major", "major"}, {st.Minors, "minor", "minor"}, {st.Nits, "nit", "nit"}}
	return slices.DeleteFunc(all, func(x gsev) bool { return x.N == 0 })
}

// gcard is a context panel card: its range, the findings on it, the link to its first line.
type gcard struct {
	grange
	Head       bool // the first of its file: the path above it
	Notes      []*card
	Href, Link string // its first line here (without the "#"), and on the forge
}

type gfile struct {
	Path      string
	Add, Del  int
	Open      string    // the hunks the stop shows, their indexes in the file's diff; "" all of them
	First     bool      // the file of the stop's first picked hunk: its Stop N mark
	New, Gone bool      // added, deleted
	Renamed   bool      // and nothing else to show
	Bare      string    // what the diff says of a file with no lines to show (diff.Bare)
	Layers    int       // the stops that show it
	Found     int       // the findings on it the page lists
	Entities  []gentity // the declarations its shown hunks change
	Moved     []gmove   // the declarations the PR moved out of it or into it
	Since     bool      // its change changed since the last reviewed head
	hunks     [][2]int
	open      []int
}

// gelse is a file a stop's title names that another stop shows.
type gelse struct {
	Path string
	Stop int
}

// greach is a changed declaration of the stop and how many places outside the PR name it.
type greach struct {
	Name, Path string
	N, Stop    int
	Places     []glink // the first places outside the PR that name it, tests left out
	More       int     // the places past them
}

const maxGuideReach, maxReachPlaces, maxOpenNamed = 5, 3, 4

// guideView is the Guide of v's reading order; nil without one (a PR the guide pass gave no steps).
//
//nolint:gocognit // each stop from its step: files, names elsewhere, reach, flows, findings
func (v *view) guideView() *guide {
	if len(v.Flow) == 0 || v.NSteps == 0 {
		return nil
	}
	v.routeCode()
	at := openFlows(v.Route)
	g := &guide{Story: v.Story}
	ents, moves := v.entities()
	for i, vs := range v.Steps[:v.NSteps] { // a step's texts and files from one Flow entry, numbered as the report's
		fs := v.Flow[vs.Flow-1]
		st := gstop{N: i + 1, Title: fs.Title, Why: fs.Why, Check: fs.Check, IO: fs.IO, Background: fs.Background, Detail: fs.Detail}
		st.Pill, st.Full = pillOf(fs.Title)
		in := map[string]bool{}
		for _, f := range vs.Files {
			in[f.Path] = true
			st.Files = append(st.Files, gfile{Path: f.Path, Add: f.Add, Del: f.Del, New: f.New, Gone: f.Gone, hunks: hunkSpans(f)})
			st.Add, st.Del = st.Add+f.Add, st.Del+f.Del
		}
		for _, m := range mdSpan.FindAllStringSubmatch(fs.Title, -1) {
			if m[1] == "" { // a label, no `code`
				continue
			}
			for j, o := range v.Steps[:v.NSteps] {
				for _, f := range o.Files {
					if e := (gelse{f.Path, j + 1}); !in[f.Path] && !slices.Contains(st.Elsewhere, e) && (f.Path == m[1] || strings.HasSuffix(f.Path, "/"+m[1])) {
						st.Elsewhere = append(st.Elsewhere, e) // shown at its own stop: its findings and reach stay there
					}
				}
			}
		}
		for name, ss := range v.Symbols {
			for _, s := range ss {
				if in[s.Path] && s.State != "" && s.NOutside > s.NOutsideTests {
					r := greach{Name: name, Path: s.Path, N: s.NOutside - s.NOutsideTests}
					for _, o := range s.Outside {
						if len(r.Places) < maxReachPlaces && !checks.IsTest(o.Path) {
							r.Places = append(r.Places, glink{Text: path.Base(o.Path) + ":" + strconv.Itoa(o.Line), Href: v.Forge.Line(o.Path, o.Line, v.newLines()), Note: o.In})
						}
					}
					r.More = r.N - len(r.Places)
					st.Reach, st.NReach = append(st.Reach, r), st.NReach+r.N
				}
			}
		}
		slices.SortFunc(st.Reach, func(a, b greach) int { return cmp.Or(cmp.Compare(b.N, a.N), cmp.Compare(a.Name, b.Name)) })
		st.Reach = st.Reach[:min(len(st.Reach), maxGuideReach)]
		nodes, walk := v.stopNodes(st.N, fs)
		spans := v.stopSpans(nodes)
		for i := 0; v.Route != nil && i < len(v.Route.Flows); i++ { // a stop page draws the flows it walks, the rest fold
			f := &v.Route.Flows[i]
			if slices.Contains(walk, f.ID) {
				f.Walk = append(f.Walk, st.N)
			}
			if at[f.ID][st.N] {
				st.Flows = append(st.Flows, f.ID)
			}
		}
		if v.Route == nil { // no route: the findings in its files are the stop's, each opens its hunk
			for i := range v.found {
				if p, l := v.findingAt(i); in[p] && l > 0 {
					spans[p] = append(spans[p], [2]int{l, l})
				}
			}
		}
		st.pick(spans)
		st.guideData(v, ents, moves)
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
		v.countFound(&st)
		st.Cards = v.stopCards(&st)
		st.Calls = v.stopCalls(st.N)
		st.CallHow = slices.ContainsFunc(st.Calls, func(c gcall) bool { return c.How != "call" })
		g.Stops = append(g.Stops, st)
	}
	g.All = v.allFiles(ents, moves)
	layers := map[string]int{}
	for _, st := range g.Stops {
		for _, f := range st.Files {
			layers[f.Path]++
		}
	}
	for _, st := range g.Pages() {
		for j := range st.Files {
			st.Files[j].Layers = layers[st.Files[j].Path]
		}
	}
	v.coverage(g)
	g.Activity = v.activity(g)
	g.Open = v.openNamed(g)
	g.Facts = v.facts(g)
	return g
}

// Pages is the pages that show files: the stops, then all files.
func (g *guide) Pages() []gstop { return append(slices.Clone(g.Stops), g.All) }

// allFiles is guide.All.
func (v *view) allFiles(ents map[string][]gentity, moves map[string][]gmove) gstop {
	st := gstop{}
	for _, p := range slices.SortedFunc(maps.Keys(v.files), byTree) {
		f := v.files[p]
		st.Files = append(st.Files, gfile{Path: p, Add: f.Add, Del: f.Del, New: f.New, Gone: f.Gone, hunks: hunkSpans(f)})
	}
	st.guideData(v, ents, moves)
	for i, k := range v.found {
		if p, _ := v.findingAt(i); v.files[p] != nil {
			st.Findings = append(st.Findings, k)
		}
	}
	v.countFound(&st)
	st.Cards = v.stopCards(&st)
	for _, b := range v.Bares() {
		_, since := v.Since[b.Path]
		st.Files = append(st.Files, gfile{Path: b.Path, Bare: b.What, Since: since, New: b.Change == "added", Gone: b.Change == "deleted", Renamed: b.Change == "renamed"})
	}
	slices.SortStableFunc(st.Files, func(a, b gfile) int { return byTree(a.Path, b.Path) })
	return st
}

// byTree sorts paths as the file tree shows them: in each folder its folders, then its files.
func byTree(a, b string) int {
	as, bs := strings.Split(a, "/"), strings.Split(b, "/")
	for i := range min(len(as), len(bs)) {
		if as[i] == bs[i] {
			continue
		}
		if fa, fb := i == len(as)-1, i == len(bs)-1; fa != fb {
			if fa {
				return 1
			}
			return -1
		}
		return cmp.Compare(as[i], bs[i])
	}
	return cmp.Compare(len(as), len(bs))
}

// countFound sets how many of st's findings each of its files has.
func (v *view) countFound(st *gstop) {
	for i, k := range v.found {
		p, _ := v.findingAt(i)
		if j := slices.IndexFunc(st.Files, func(f gfile) bool { return f.Path == p }); j >= 0 && slices.Contains(st.Findings, k) {
			st.Files[j].Found++
		}
	}
}

// stopCards is the context panel's cards of st: its Ranges, else each hunk it shows; each with the findings on its
// lines.
func (v *view) stopCards(st *gstop) []gcard {
	rs := st.Ranges
	if len(rs) == 0 {
		for _, f := range st.Files {
			js := f.open
			if js == nil {
				js = make([]int, len(f.hunks))
				for j := range js {
					js[j] = j
				}
			}
			for _, j := range js {
				rs = append(rs, grange{Path: f.Path, From: f.hunks[j][0], To: f.hunks[j][1]})
			}
		}
	}
	out := make([]gcard, 0, len(rs))
	for i, r := range rs {
		c := gcard{grange: r, Head: i == 0 || rs[i-1].Path != r.Path, Href: r.Path + ":" + strconv.Itoa(r.From), Link: v.Forge.Line(r.Path, r.From, v.newLines())}
		if v.files[r.Path].Gone { // its lines are the old file's: the head has none of them
			c.Link = v.Forge.File(r.Path, true)
		}
		for i, k := range v.found {
			if p, l := v.findingAt(i); p == r.Path && r.From <= l && l <= r.To {
				c.Notes = append(c.Notes, k)
			}
		}
		out = append(out, c)
	}
	return out
}

// activity is the overview's Activity: the findings, worst first, each with its stop, then the commits.
func (v *view) activity(g *guide) []gact {
	stopOf := map[string]int{}
	for _, st := range g.Stops {
		for _, k := range slices.Concat(st.Findings, st.Also) {
			if stopOf[k.ID] == 0 {
				stopOf[k.ID] = st.N
			}
		}
	}
	rank := func(s string) int { return cmp.Or(slices.Index([]string{"critical", "major", "minor", "nit"}, s)+1, 5) }
	ks := slices.Clone(v.found)
	slices.SortStableFunc(ks, func(a, b *card) int { return cmp.Compare(rank(a.Sev), rank(b.Sev)) })
	var out []gact
	for _, k := range ks {
		a := gact{Kind: "finding", Sev: k.Sev, Title: k.Title, Href: "#" + k.ID, Note: "not at a stop"}
		if s := stopOf[k.ID]; s > 0 {
			a.Href, a.Note = "#stop-"+strconv.Itoa(s), "stop "+strconv.Itoa(s)
		}
		if p, l := v.findingAt(slices.Index(v.found, k)); v.files[p] != nil && l > 0 {
			a.At = p + ":" + strconv.Itoa(l)
		}
		out = append(out, a)
	}
	g.NFindings = len(out)
	for _, c := range v.Commits {
		a := gact{Kind: "commit", Title: c.Subject, Note: c.Author}
		if v.Forge.Commit != "" {
			a.Href = v.Forge.Commit + c.SHA
		}
		out = append(out, a)
	}
	return out
}

// coverage is what the stops walk of the diff's files, and the rest by the kinds What the review covered knows: a
// group per kind, linked to its first file.
func (v *view) coverage(g *guide) {
	shown := g.stopOf()
	kind := map[string]string{}
	var order []string
	for _, k := range v.Kinds {
		for _, p := range k.Files {
			kind[p], order = k.Kind, append(order, p)
		}
	}
	for _, p := range slices.Sorted(maps.Keys(v.files)) {
		if _, ok := kind[p]; !ok {
			order = append(order, p)
		}
	}
	first, n := map[string]string{}, map[string]int{}
	for _, p := range order {
		f := v.files[p]
		if f == nil {
			continue
		}
		g.NFiles++
		if shown[p] > 0 {
			g.NWalk++
			continue
		}
		k := kind[p]
		switch {
		case k == "gone" && !f.Gone:
			k = "generated"
		case k == "gone" || k == "" && f.Gone:
			k = "deleted"
		case k == "" && isTest(p):
			k = "tests"
		case k == "":
			k = "code"
		}
		if n[k] == 0 {
			first[k] = p
		}
		n[k]++
		g.NLeft++
	}
	if bs := v.Bares(); len(bs) > 0 { // renamed or binary: no stop shows them
		first["bare"], n["bare"] = bs[0].Path, len(bs)
		g.NFiles += len(bs)
		g.NLeft += len(bs)
	}
	for _, k := range [][3]string{{"deleted", "deleted", "deleted"}, {"tests", "test", "tests"}, {"code", "code file", "code files"}, {"tooling", "doc or config file", "docs and config files"}, {"generated", "generated", "generated"}, {"bare", "file without lines", "files without lines"}} {
		if n[k[0]] > 0 {
			g.Left = append(g.Left, glink{Text: plural(n[k[0]], k[1], k[2]), Href: "#" + first[k[0]]})
		}
	}
}

// openNamed is the status's open items by name, as openKinds counts them, each with the stop that shows its file; the
// first maxOpenNamed, then a link to the rest.
func (v *view) openNamed(g *guide) []glink {
	stopOf := g.stopOf()
	var out []glink
	for _, c := range v.allCards() {
		i := slices.IndexFunc(itemKinds, func(k itemKind) bool { return k.kind == c.Kind })
		if i < 0 {
			continue
		}
		ps := slices.Concat(c.Paths, v.testPaths(c.ID))
		if len(ps) == 0 && c.GHPlace != "" {
			ps = []string{strings.SplitN(c.GHPlace, ":", 2)[0]}
		}
		l := glink{Text: itemKinds[i].one, Href: "#" + c.ID}
		if c.Kind == "Before merging" {
			l.Text = c.Title
		} else if len(ps) > 0 {
			l.Text += " in `" + path.Base(ps[0]) + "`"
		}
		for _, x := range ps {
			if s := stopOf[x]; s > 0 {
				l.Note = "stop " + strconv.Itoa(s)
				break
			}
		}
		out = append(out, l)
	}
	if v.Page.Gap != nil {
		out = append(out, glink{Text: "the gap in the review", Href: "#gap"})
	}
	if len(out) > maxOpenNamed {
		out = append(out[:maxOpenNamed], glink{Text: strconv.Itoa(len(out)-maxOpenNamed) + " more", Href: "#stand"})
	}
	return out
}

// stopOf is the stop that shows each file.
func (g *guide) stopOf() map[string]int {
	m := map[string]int{}
	for _, st := range g.Stops {
		for _, f := range st.Files {
			m[f.Path] = st.N
		}
	}
	return m
}

// stopSpans is the lines of each file that hold a stop's code: the declarations of its route nodes that its texts
// are about (stopNodes). A declaration's lines are the index's, else read off the file (declEnd).
func (v *view) stopSpans(nodes []RNode) map[string][][2]int {
	spans := map[string][][2]int{}
	for _, x := range nodes {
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

// stopNodes is the route's nodes of stop n that its texts are about, and the flows it walks: the flows through the
// nodes whose names its title, why, check and case say the most words of; all of the stop's nodes and their flows
// when they say none.
// ponytail: word overlap, no stemming ("face" isn't "faces"); a stop's flows from the guide pass if it misses.
func (v *view) stopNodes(n int, fs review.Step) ([]RNode, []string) {
	if v.Route == nil {
		return nil, nil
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
	top := map[string]bool{}
	for _, x := range mine {
		top[x.ID] = score[x.ID] == best
	}
	flows := map[string]bool{}
	for _, e := range v.Route.Edges {
		if e.Flow != "" && (top[e.From] || top[e.To]) {
			flows[e.Flow] = true
		}
	}
	walk := slices.Sorted(maps.Keys(flows))
	if best == 0 {
		return mine, walk
	}
	on := map[string]bool{}
	for _, e := range v.Route.Edges {
		if flows[e.Flow] {
			on[e.From], on[e.To] = true, true
		}
	}
	return slices.DeleteFunc(mine, func(x RNode) bool { return score[x.ID] < best && !on[x.ID] }), walk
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
	if n < 1 {
		return n
	}
	i, base := 0, 0
	for l := range strings.SplitSeq(src, "\n") {
		if i++; i <= n {
			base = indent(l) // the last one's: line n's
			continue
		}
		t := strings.TrimSpace(l)
		if t == "" || indent(l) > base || strings.HasPrefix(t, ")") || strings.HasPrefix(t, "]") { // a signature's own lines
			continue
		}
		if (strings.HasPrefix(t, "}") || t == "end") && indent(l) == base {
			return i
		}
		return i - 1
	}
	return max(i, n) // src's last line; n where src has fewer
}

// hunkSpans is the new lines each of f's hunks shows, first to last; one that only removes, the line it is at. A
// deleted file has only its old ones.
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
		n, _ := strconv.Atoi(l.No)
		if f.Gone {
			n = l.Old
		}
		if n > 0 && len(out) > 0 {
			if h := &out[len(out)-1]; fresh {
				*h, fresh = [2]int{n, n}, false
			} else {
				h[1] = n
			}
		}
	}
	return out
}

// testPaths is the test files of a Test changes card, by its group.
func (v *view) testPaths(id string) []string {
	var ps []string
	for _, f := range map[string][]TestFile{"tests-with": v.TestChanges.With, "tests-kept": v.TestChanges.Kept}[id] {
		ps = append(ps, f.Path)
	}
	if id == "tests-stay" {
		for _, f := range v.TestChanges.Stay {
			ps = append(ps, f.Path)
		}
	}
	return ps
}

// pick opens each file's hunks that overlap its spans, the rest fold; a file none overlaps shows whole. The first
// picked hunk is the stop's At, even when every hunk of its file is picked.
func (st *gstop) pick(spans map[string][][2]int) {
	for i := range st.Files {
		f := &st.Files[i]
		for j, h := range f.hunks {
			if slices.ContainsFunc(spans[f.Path], func(s [2]int) bool { return s[0] <= h[1] && h[0] <= s[1] }) {
				f.open = append(f.open, j)
			}
		}
		if f.open == nil {
			continue
		}
		var ix []string
		for _, j := range f.open {
			ix = append(ix, strconv.Itoa(j))
		}
		f.Open = strings.Join(ix, " ")
		if st.At == "" {
			l := strconv.Itoa(f.hunks[f.open[0]][0])
			f.First, st.At, st.AtHref = true, path.Base(f.Path)+":"+l, f.Path+":"+l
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
	last := ""
	for _, e := range v.Route.Edges {
		a, b := node[e.From], node[e.To]
		if a.Stop != n && b.Stop != n {
			continue
		}
		c := gcall{From: a.Label, To: b.Label, Code: e.Code, Status: e.Status}
		if e.Flow != "" {
			c.No = e.Flow + strconv.Itoa(e.Order)
		}
		if p, l, ok := strings.Cut(e.At, ":"); ok {
			c.At = "line " + l
			if v.files[p] != nil { // a line links only into a file the page shows
				c.Href = e.At
			}
			if p != last {
				c.At = path.Base(p) + ":" + l
			}
			last = p
		}
		c.How = cmp.Or(e.Verb, map[string]string{"http": "request", "interface": "via " + e.Via, "request": "request", "call": "call", "db": "query"}[e.Kind], e.Kind)
		if e.Status == "affected" {
			c.How = "outside the PR, still calls it"
			if a.Test {
				c.How = "a test outside the PR, still calls it"
			}
		}
		out = append(out, c)
	}
	return out
}

// routeCode sets each edge's Code from the line it is on: the call's expression, the Sequence's arrow label; a query
// keeps none, the page says what it does to which table. An outside caller in a test file is marked a test. The
// route is copied first: the caller's Data keeps its own.
func (v *view) routeCode() {
	if v.Route == nil {
		return
	}
	r := *v.Route
	r.Nodes, r.Edges, r.Flows = slices.Clone(r.Nodes), slices.Clone(r.Edges), slices.Clone(r.Flows)
	for i := range r.Flows { // openFlows and the stops set these afresh
		r.Flows[i].Open, r.Flows[i].Walk = false, nil
	}
	node := map[string]RNode{}
	for i, x := range r.Nodes {
		r.Nodes[i].Test = x.Kind == "affected" && checks.IsTest(x.Path) // as Reach counts them
		node[x.ID] = x
	}
	for i, e := range r.Edges {
		p, l, ok := strings.Cut(e.At, ":")
		n, _ := strconv.Atoi(l)
		src := v.Sources[p]
		if !ok || n < 1 || src == "" || e.Kind == "db" {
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

// callText is the call of name on line: "svc.Create(ctx, req)", from the receiver to the closing parenthesis, the
// receiver left out where name has an owner (its box names it: "Create(ctx, req)"); the trimmed line when the name
// isn't called on it; "this." and a chain's leading dot say nothing. A long call keeps its called name whole and its end.
func callText(line, name string) string {
	line = strings.TrimSpace(line)
	short := name[strings.LastIndexAny(name, "./")+1:]
	if i := strings.Index(line, short+"("); short != "" && i >= 0 {
		s := i
		for !strings.Contains(name, ".") && s > 0 && (line[s-1] == '.' || line[s-1] == '_' || unicode.IsLetter(rune(line[s-1])) || unicode.IsDigit(rune(line[s-1]))) {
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
	line = strings.TrimPrefix(strings.TrimPrefix(strings.TrimSpace(strings.TrimSuffix(line, "{")), "this."), ".")
	if r := []rune(line); len(r) > maxCallText {
		h := max(maxCallText*2/3, min(slices.Index(r, '(')+1, maxCallText-9)) // the called name stays whole where it fits
		line = string(r[:h]) + "…" + string(r[len(r)-(maxCallText-h-1):])
	}
	return line
}

// openFlows orders r's flows for the overview: the fewest that reach every stop come first, open, by their
// first stop; the others follow as chips. Without a box at a stop every flow is open. It returns the stops each
// flow's boxes are at: its entry's, and those its calls touch.
func openFlows(r *Route) map[string]map[int]bool {
	if r == nil {
		return nil
	}
	stop := map[string]int{}
	for _, n := range r.Nodes {
		stop[n.ID] = n.Stop
	}
	at, first := map[string]map[int]bool{}, map[string]int{}
	for _, f := range r.Flows {
		at[f.ID], first[f.ID] = map[int]bool{}, 1<<30
		ids := []string{f.Entry}
		for _, e := range r.Edges {
			if e.Flow == f.ID {
				ids = append(ids, e.From, e.To)
			}
		}
		for _, id := range ids {
			if s := stop[id]; s > 0 {
				at[f.ID][s], first[f.ID] = true, min(first[f.ID], s)
			}
		}
	}
	seen := map[int]bool{}
	for {
		var best *RFlow
		most := 0
		for i, f := range r.Flows {
			n := 0
			for s := range at[f.ID] {
				if !seen[s] {
					n++
				}
			}
			if !f.Open && n > 0 && (n > most || n == most && first[f.ID] < first[best.ID]) {
				best, most = &r.Flows[i], n
			}
		}
		if best == nil {
			break
		}
		best.Open = true
		maps.Copy(seen, at[best.ID])
	}
	if len(seen) == 0 { // no stop's box on the route: every flow open
		for i := range r.Flows {
			r.Flows[i].Open = true
		}
	}
	rank := func(f RFlow) int { // open ones by their first stop, the rest after them as they were
		if f.Open {
			return first[f.ID]
		}
		return math.MaxInt
	}
	slices.SortStableFunc(r.Flows, func(a, b RFlow) int { return cmp.Compare(rank(a), rank(b)) })
	return at
}

// facts is the overview's tiles, each only when it has something to say.
//
//nolint:gocognit // a tile per source, each a few lines
func (v *view) facts(g *guide) []gfact {
	p := &v.Page
	var fs []gfact
	stopOf := map[string]int{}
	for _, st := range g.Stops {
		for _, k := range slices.Concat(st.Findings, st.Also) { // one under Also in this file is at its stop too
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
	// in the status's words: no "Nothing open" while it counts an open item
	f := gfact{Key: "before", Label: "Before you merge", Value: "No open items", Href: "#before", HrefText: "Open Before you merge"}
	switch n := len(p.Before); {
	case n > 0:
		f.Value, f.Warn = plural(n, "thing", "things")+" to know", "major"
	case p.Open > 0:
		f.Value, f.Items, f.Href, f.HrefText = plural(p.Open, "open item", "open items"), g.Open, "#stand", "Open Where the PR stands"
	}
	for _, k := range p.Before {
		f.Items = append(f.Items, glink{Text: k.Title, Href: "#" + k.ID})
	}
	fs = append(fs, f)
	// every changed declaration once, a stop's or not, tests left out: the blast radius the map sums too
	fileStop, places := g.stopOf(), 0
	var reach []greach
	for _, name := range slices.Sorted(maps.Keys(v.Symbols)) {
		for _, s := range v.Symbols[name] {
			if s.State != "" && s.NOutside > s.NOutsideTests {
				reach = append(reach, greach{Name: name, Path: s.Path, N: s.NOutside - s.NOutsideTests, Stop: fileStop[s.Path]})
				places += s.NOutside - s.NOutsideTests
			}
		}
	}
	if len(reach) > 0 {
		f := gfact{Key: "reach", Label: "Reach", Value: plural(places, "place", "places") + " outside the PR · " + plural(len(reach), "declaration", "declarations")}
		slices.SortStableFunc(reach, func(a, b greach) int { return cmp.Compare(b.N, a.N) })
		for _, r := range reach[:min(len(reach), maxGuideReach)] {
			l := glink{Text: "`" + r.Name + "` · " + plural(r.N, "place", "places"), Href: "#" + r.Path, Note: "no stop"}
			if r.Stop > 0 {
				l.Href, l.Note = "#stop-"+strconv.Itoa(r.Stop), "stop "+strconv.Itoa(r.Stop)
			}
			f.Items = append(f.Items, l)
		}
		if v.Page.Map != nil {
			f.Href, f.HrefText = "#map", "Open the map"
		}
		fs = append(fs, f)
	}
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
	fs = append(fs, v.testsFact())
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

// testsFact is the Tests tile: neutral for a changed test, a warning only when one is deleted or weakened; it names a
// single file, and its list says what changed in each file that stays.
func (v *view) testsFact() gfact {
	p, tc := &v.Page, v.TestChanges
	f := gfact{Key: "tests", Label: "Tests", Value: "No test deleted or weakened", Href: "#tests", HrefText: "Open Tests"}
	weak := len(tc.With)+len(tc.Kept)+len(tc.Unsorted) > 0
	var files []string
	for _, k := range p.Tests.Cards {
		files = append(files, v.testPaths(k.ID)...)
		if k.ID != "tests-stay" {
			f.Items = append(f.Items, glink{Text: k.Title, Href: "#" + k.ID})
			continue
		}
		for _, s := range tc.Stay {
			by := map[string]int{}
			for _, fl := range s.Flags {
				by[flagKind(fl.What)]++
			}
			weak = weak || by["deleted"]+by["assertions"]+by["skip"] > 0
			f.Items = append(f.Items, glink{Text: "`" + path.Base(s.Path) + "`: " + cmp.Or(join(flagWhat(by)), "changed"), Href: "#" + k.ID})
		}
	}
	if n := len(p.Tests.Cards); n > 0 {
		f.Value = plural(n, "change", "changes") + " to read"
		if weak { // the orange tile says why it is orange
			f.Value, f.Warn = "Deleted or weakened in "+plural(n, "change", "changes"), "major"
		}
		if len(files) == 1 {
			f.Value = strings.TrimSuffix(f.Value, " in 1 change") + ": `" + path.Base(files[0]) + "`"
		}
	}
	return f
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

// mdHead is a heading's hashes; "#123 fixes it" is an issue, no heading.
var mdHead = regexp.MustCompile(`^#{1,6}(\s+|$)`)

// mdBlock is a PR description as the Guide shows it: a heading a bold line, "- " or "* " lines a list, a blank line
// a new paragraph, the spans through md. Everything else stays text: it is the forge's, untrusted.
func mdBlock(s string) template.HTML {
	var b strings.Builder
	var para []string
	list := false
	flush := func() {
		if len(para) > 0 {
			b.WriteString("<p>" + string(md(strings.Join(para, " "))) + "</p>")
			para = nil
		}
		if list {
			b.WriteString("</ul>")
			list = false
		}
	}
	for l := range strings.Lines(s) {
		l = strings.TrimSpace(l)
		switch {
		case l == "":
			flush()
		case mdHead.MatchString(l):
			flush()
			b.WriteString(`<h4 class="gx-mh">` + string(md(mdHead.ReplaceAllString(l, ""))) + "</h4>")
		case strings.HasPrefix(l, "- ") || strings.HasPrefix(l, "* "):
			if len(para) > 0 {
				flush()
			}
			if !list {
				b.WriteString("<ul>")
				list = true
			}
			b.WriteString("<li>" + string(md(l[2:])) + "</li>")
		default:
			if list {
				flush()
			}
			para = append(para, l)
		}
	}
	flush()
	return template.HTML(b.String()) //nolint:gosec // every piece went through md, which escapes
}
