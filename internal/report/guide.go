package report

import (
	"cmp"
	"maps"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"diffharbor/internal/checks"
	"diffharbor/internal/diff"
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

// gcall is a call of the route at a stop: its number in its flow ("A3"), who calls whom, how, and the line: At
// names the file only where the row before is in another one, Href opens the line.
type gcall struct {
	No, From, To, How, Code, At, Href, Status string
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
	Findings                 []*card
	Calls                    []gcall
	CallHow                  bool // a call that isn't a plain call: the table's How column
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
	N          int
}

const maxGuideReach = 5

// guideView is the Guide of v's reading order; nil without one (a PR the guide pass gave no steps).
func (v *view) guideView() *guide {
	if len(v.Flow) == 0 || v.NSteps == 0 {
		return nil
	}
	v.routeCode()
	if v.Route != nil {
		openFlows(v.Route)
	}
	g := &guide{Story: v.Story}
	for i, vs := range v.Steps[:v.NSteps] { // a step's texts and files from one Flow entry, numbered as the report's
		fs := v.Flow[vs.Flow-1]
		st := gstop{N: i + 1, Title: fs.Title, Why: fs.Why, Check: fs.Check, IO: fs.IO, Background: fs.Background, Detail: fs.Detail}
		st.Pill, st.Full = pillOf(fs.Title)
		in := map[string]bool{}
		for _, f := range vs.Files {
			in[f.Path] = true
			st.Files = append(st.Files, gfile{f.Path, f.Add, f.Del})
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
		st.CallHow = slices.ContainsFunc(st.Calls, func(c gcall) bool { return c.How != "call" })
		g.Stops = append(g.Stops, st)
	}
	g.Facts = v.facts(g)
	return g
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
	inPR := map[string]bool{} // a line links only into a file the diff shows
	for _, p := range diff.Paths(v.Diff) {
		inPR[p] = true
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
			if inPR[p] {
				c.Href = "#" + e.At
			}
			if p != last {
				c.At = p[strings.LastIndex(p, "/")+1:] + ":" + l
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
// first stop; the others follow as chips. Without a box at a stop every flow is open.
func openFlows(r *Route) {
	stop := map[string]int{}
	for _, n := range r.Nodes {
		stop[n.ID] = n.Stop
	}
	at, first := make([]map[int]bool, len(r.Flows)), make([]int, len(r.Flows))
	for i, f := range r.Flows {
		at[i], first[i] = map[int]bool{}, 1<<30
		ids := []string{f.Entry}
		for _, e := range r.Edges {
			if e.Flow == f.ID {
				ids = append(ids, e.From, e.To)
			}
		}
		for _, id := range ids {
			if s := stop[id]; s > 0 {
				at[i][s], first[i] = true, min(first[i], s)
			}
		}
	}
	seen := map[int]bool{}
	for {
		best, most := -1, 0
		for i := range r.Flows {
			n := 0
			for s := range at[i] {
				if !seen[s] {
					n++
				}
			}
			if !r.Flows[i].Open && (n > most || n == most && n > 0 && first[i] < first[best]) {
				best, most = i, n
			}
		}
		if best < 0 {
			break
		}
		r.Flows[best].Open = true
		maps.Copy(seen, at[best])
	}
	if len(seen) == 0 {
		for i := range r.Flows {
			r.Flows[i].Open = true
		}
	}
	idx := map[string]int{}
	for i, f := range r.Flows {
		idx[f.ID] = i
	}
	slices.SortStableFunc(r.Flows, func(a, b RFlow) int {
		if a.Open != b.Open {
			return map[bool]int{true: -1, false: 1}[a.Open]
		}
		if a.Open {
			return cmp.Compare(first[idx[a.ID]], first[idx[b.ID]])
		}
		return 0
	})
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
