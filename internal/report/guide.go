package report

import (
	"cmp"
	"maps"
	"path"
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
	// the walk's coverage: the diff's files, those the stops show, and the rest by kind, each group a link to its
	// first file
	NFiles, NWalk int
	Left          []glink
	NLeft         int
	Open          []glink // the status's open items, named, each with its stop
	Ran           string  // the status's line on the tests run here, which the Report shows as a stat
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
	Add, Del                 int
	Flows                    []string // the route's flows its boxes sit in
	Findings                 []*card
	Calls                    []gcall
	Blockers, Majors, Minors int
	Nits                     int // apart from the minors, as the findings label them
}

type gfile struct {
	Path     string
	Add, Del int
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
			st.Files = append(st.Files, gfile{f.Path, f.Add, f.Del})
			st.Add, st.Del = st.Add+f.Add, st.Del+f.Del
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
					r := greach{Name: name, Path: s.Path, N: s.NOutside - s.NOutsideTests, Stop: st.N}
					for _, o := range s.Outside {
						if o.Test || isTest(o.Path) {
							continue
						}
						if len(r.Places) == maxReachPlaces {
							break
						}
						r.Places = append(r.Places, glink{Text: path.Base(o.Path) + ":" + strconv.Itoa(o.Line), Href: v.Forge.Line(o.Path, o.Line, v.newLines()), Note: o.In})
					}
					r.More = r.N - len(r.Places)
					st.Reach, st.NReach = append(st.Reach, r), st.NReach+r.N
				}
			}
		}
		slices.SortFunc(st.Reach, func(a, b greach) int { return cmp.Or(cmp.Compare(b.N, a.N), cmp.Compare(a.Name, b.Name)) })
		st.Reach = st.Reach[:min(len(st.Reach), maxGuideReach)]
		for _, k := range v.found {
			if !slices.ContainsFunc(k.Paths, func(p string) bool { return in[p] }) { // Place is the part's label, not the path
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
		st.Flows = v.stopFlows(st.N)
		g.Stops = append(g.Stops, st)
	}
	v.coverage(g)
	g.Open = v.openNamed(g)
	g.Ran = v.ranLine()
	g.Facts = v.facts(g)
	return g
}

// stopFlows is the route's flows that stop n's boxes sit in: its node is the entry, or a call of the flow touches it.
func (v *view) stopFlows(n int) []string {
	if v.Route == nil {
		return nil
	}
	at := map[string]bool{}
	for _, x := range v.Route.Nodes {
		at[x.ID] = x.Stop == n
	}
	var out []string
	for _, f := range v.Route.Flows {
		if at[f.Entry] || slices.ContainsFunc(v.Route.Edges, func(e REdge) bool { return e.Flow == f.ID && (at[e.From] || at[e.To]) }) {
			out = append(out, f.ID)
		}
	}
	return out
}

// coverage is what the stops walk of the diff's files, and the rest by the kinds What the review covered knows: a
// group per kind, linked to its first file in the diff's order.
func (v *view) coverage(g *guide) {
	shown := map[string]bool{}
	for _, st := range g.Stops {
		for _, f := range st.Files {
			shown[f.Path] = true
		}
	}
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
		if shown[p] {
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
	for _, k := range [][3]string{{"deleted", "deleted", "deleted"}, {"tests", "test", "tests"}, {"code", "code file", "code files"}, {"tooling", "doc or config file", "docs and config files"}, {"generated", "generated", "generated"}} {
		if n[k[0]] > 0 {
			g.Left = append(g.Left, glink{Text: plural(n[k[0]], k[1], k[2]), Href: "#" + first[k[0]]})
		}
	}
}

// openNamed is the status's open items by name, as openKinds counts them, each with the stop that shows its file; the
// first maxOpenNamed, then a link to the rest.
func (v *view) openNamed(g *guide) []glink {
	p := &v.Page
	all := slices.Clone(p.Before)
	for _, b := range p.Parts {
		all = append(all, b.Cards...)
	}
	if p.Others != nil {
		all = append(all, p.Others.Cards...)
	}
	all = append(all, p.Tests.Cards...)
	stopOf := map[string]int{}
	for _, st := range g.Stops {
		for _, f := range st.Files {
			stopOf[f.Path] = st.N
		}
	}
	var out []glink
	seen := map[string]bool{}
	for _, c := range all {
		if seen[c.ID] || !slices.Contains([]string{"Difference", "Before merging", "Major finding", "Test change"}, c.Kind) {
			continue
		}
		seen[c.ID] = true
		ps := slices.Concat(c.Paths, v.testPaths(c.ID))
		if len(ps) == 0 && c.GHPlace != "" {
			ps = []string{strings.SplitN(c.GHPlace, ":", 2)[0]}
		}
		l := glink{Text: strings.ToLower(c.Kind[:1]) + c.Kind[1:], Href: "#" + c.ID}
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
	if p.Gap != nil {
		out = append(out, glink{Text: "the gap in the review", Href: "#gap"})
	}
	if len(out) > maxOpenNamed {
		out = append(out[:maxOpenNamed], glink{Text: plural(len(out)-maxOpenNamed, "more", "more"), Href: "#stand"})
	}
	return out
}

// testPaths is the test files of a Test changes card, by its group.
func (v *view) testPaths(id string) []string {
	var ps []string
	switch id {
	case "tests-with":
		for _, f := range v.TestChanges.With {
			ps = append(ps, f.Path)
		}
	case "tests-kept":
		for _, f := range v.TestChanges.Kept {
			ps = append(ps, f.Path)
		}
	case "tests-stay":
		for _, f := range v.TestChanges.Stay {
			ps = append(ps, f.Path)
		}
	}
	return ps
}

// ranLine is the status's stat of the tests run here as a sentence: "No tests ran here: left to CI (test.yml)."
func (v *view) ranLine() string {
	for _, s := range v.Page.Status.Stats {
		if !strings.HasSuffix(s.Label, "run here") {
			continue
		}
		second := strings.TrimSuffix(s.Second, ".") // "No CI workflow on the base branch." ends in one already
		if s.N == "0" {
			return "No tests ran here: " + strings.ToLower(second[:1]) + second[1:] + "."
		}
		return s.N + " " + strings.Replace(s.Label, "run", "ran", 1) + ": " + second + "."
	}
	return ""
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
	fileStop := map[string]int{}
	for _, st := range g.Stops {
		for _, x := range st.Files {
			fileStop[x.Path] = st.N
		}
	}
	var reach []greach
	for _, name := range slices.Sorted(maps.Keys(v.Symbols)) {
		for _, s := range v.Symbols[name] {
			if s.State != "" && s.NOutside > s.NOutsideTests {
				reach = append(reach, greach{Name: name, Path: s.Path, N: s.NOutside - s.NOutsideTests, Stop: fileStop[s.Path]})
			}
		}
	}
	if len(reach) > 0 {
		f := gfact{Key: "reach", Label: "Reach"}
		n := 0
		for _, r := range reach {
			n += r.N
		}
		f.Value = plural(n, "place", "places") + " outside the PR · " + plural(len(reach), "declaration", "declarations")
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
