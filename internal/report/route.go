package report

import (
	"cmp"
	"diffharbor/internal/diff"
	"maps"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// Route is the change at declaration level (Guide spec 2.1): from each entry down the calls of the changed
// declarations in line order, to the tables and systems they reach. The Guide's Sequence, its Map and the name
// sheet's graph draw it. Nil without codegraph's index or without a changed declaration.
type Route struct {
	Nodes []RNode `json:"nodes"`
	Edges []REdge `json:"edges"`
	Flows []RFlow `json:"flows"`         // one per entry, in the order the review's steps read them
	Cut   int     `json:"cut,omitempty"` // what the budgets left out: nodes, edges, entries; the Guide says so
}

// RNode is a station of the route. Kind: entry, code, effect (a table or system), affected (outside the PR, names
// a declaration whose signature the PR changes). Col is the Map's column: entry, handler, domain, dependency, store.
type RNode struct {
	ID     string `json:"id"`
	Label  string `json:"label"`
	Path   string `json:"path,omitempty"`
	Line   int    `json:"line,omitempty"`
	Kind   string `json:"kind"`
	Type   string `json:"type"` // route, call (a runner calls it), function, table, system
	Col    string `json:"col"`
	Status string `json:"status"` // new, changed, signature, unchanged
	Stop   int    `json:"stop,omitempty"`
	Test   bool   `json:"test,omitempty"` // affected: in a test file, as Reach counts tests: set by the page (routeCode)
}

// REdge is a call, a request or a query. Flow and Order: the Order-th edge of flow Flow ("A", 3); an affected
// edge is in no flow. Status "new" when the diff adds its line, "affected" for an affected node's call.
type REdge struct {
	From   string `json:"from"`
	To     string `json:"to"`
	Kind   string `json:"kind"` // http, call, interface, db, request
	Status string `json:"status,omitempty"`
	Flow   string `json:"flow,omitempty"`
	Order  int    `json:"order,omitempty"`
	Verb   string `json:"verb,omitempty"` // db: reads, writes
	Via    string `json:"via,omitempty"`  // interface: the interface the call goes through
	At     string `json:"at,omitempty"`   // path:line of the call
	Code   string `json:"code,omitempty"` // the call on that line, the Sequence's label: set by the page (routeCode)
}

// RFlow is an entry and the name of its flow: "A", "POST", "/orders/{id}/refunds"; Method "CALL" for a declaration
// a runner calls, "" for a changed declaration no way reaches.
type RFlow struct {
	ID     string `json:"id"`
	Method string `json:"method,omitempty"`
	Route  string `json:"route"`
	Entry  string `json:"entry"`          // the node it starts at
	Open   bool   `json:"open,omitempty"` // the overview draws it, not a chip: set by the page (openFlows)
	Walk   []int  `json:"walk,omitempty"` // the stops whose texts walk it: a stop draws these, the rest fold (guideView)
}

const maxRouteNodes, maxRouteEdges, maxFlows, maxRouteAffected = 40, 60, 6, 3

// routeCall is a call a changed declaration makes (outside sets Symbol.down): its callee, the call's line, the
// interface it goes through. A callee the PR doesn't change carries what it reaches within maxHops: the route
// draws it one hop deep, its tables and systems straight from it.
type routeCall struct {
	To       declKey
	Line, At int
	Via      string
	Stores   []StorePath
	Requests []OutsideCall
}

// logCall is a call to the project's own logger, `this.logger.error(…)`: a level on a type named for logging. It
// moves no data, so the route leaves it out.
var logCall = regexp.MustCompile(`^(?:\w*Logg(?:er|ing)\w*|Log(?:[A-Z]\w*)?)\.(?:log|trace|debug|verbose|info|warn|warning|error|fatal)$`)

// downOf is the calls of k in line order, every call site: walk keeps a callee's first one on an added line; at
// holds the changed declarations.
func downOf(g map[declKey][]cgEdge, k declKey, at map[declKey][]*Symbol) []routeCall {
	var out []routeCall
	reach := map[declKey]routeCall{} // a callee's tables and systems, once
	for _, e := range g[k] {
		t := e.dst()
		if e.Kind != "calls" || e.TPath == "" || e.Line == 0 || t == k || logCall.MatchString(e.TOwner+"."+e.TName) {
			continue
		}
		r, ok := reach[t]
		if !ok && at[t] == nil {
			r.Stores, r.Requests = storesFrom(g, t), sendersFrom(g, t)
			reach[t] = r
		}
		out = append(out, routeCall{To: t, Line: e.TLine, At: e.Line, Via: e.Via, Stores: r.Stores, Requests: r.Requests})
	}
	return out
}

// router builds a Route.
type router struct {
	r     *Route
	ids   map[string]int // node id -> index in r.Nodes
	edges map[string]bool
	syms  map[declKey]routeSym
	added map[string]bool
	stop  map[string]int // path -> its step, 1-based
	flow  string
	order int
	full  bool
}

type routeSym struct {
	name string
	s    *Symbol
}

type routeKid struct {
	to, kind, verb, via, at string
	line                    int
}

// BuildRoute is d's route; nil when the index found no changed declaration. Symbol.State is set as Render's page
// does, by prepare.
//
//nolint:gocognit // the route step by step: declarations, entries, flows, affected callers
func BuildRoute(d Data) *Route {
	v := prepare(d)
	b := &router{ // Edges [] not null: a lone declaration's flow has none, and the page filters them
		r: &Route{Edges: []REdge{}}, ids: map[string]int{}, edges: map[string]bool{}, syms: map[declKey]routeSym{},
		added: diff.RightLines(d.Diff, false), stop: map[string]int{},
	}
	for i, st := range v.Steps[:v.NSteps] {
		for _, f := range st.Files {
			b.stop[f.Path] = i + 1
		}
	}
	var changed []declKey
	for _, name := range slices.Sorted(maps.Keys(d.Symbols)) {
		for i := range d.Symbols[name] {
			s := &d.Symbols[name][i]
			if !s.Exact {
				continue
			}
			k := s.key(name)
			if _, ok := b.syms[k]; !ok {
				b.syms[k] = routeSym{name, s}
			}
			if s.State != "" && b.syms[k].s == s {
				changed = append(changed, k)
			}
		}
	}
	if len(changed) == 0 {
		return nil
	}
	// the flows: one per entry the ways name (its registration: two services may register one route), ordered by
	// the first step their changed declarations sit in
	type entry struct {
		id, method, route, path string
		line, stop              int
		ways                    []Way
	}
	entries := map[string]*entry{}
	for _, k := range changed {
		for _, w := range b.syms[k].s.Ways {
			id := "route:" + w.Method + " " + w.Route + "@" + w.Path + ":" + strconv.Itoa(w.Line)
			e := entries[id]
			if e == nil {
				e = &entry{id: id, method: w.Method, route: w.Route, path: w.Path, line: w.Line, stop: 1 << 30}
				entries[id] = e
			}
			if st := b.stopOf(k.Path); st > 0 && st < e.stop {
				e.stop = st
			}
			e.ways = append(e.ways, w)
		}
	}
	es := slices.SortedFunc(maps.Values(entries), func(a, c *entry) int {
		return cmp.Or(cmp.Compare(a.stop, c.stop), cmp.Compare(a.route, c.route), cmp.Compare(a.method, c.method), cmp.Compare(a.id, c.id))
	})
	reached := map[declKey]bool{}
	b.r.Cut += max(0, len(es)-maxFlows) // the entries past the budget
	for _, e := range es[:min(len(es), maxFlows)] {
		id := b.node(e.id, RNode{
			Label: e.route, Path: e.path, Line: e.line, Kind: "entry",
			Type: map[bool]string{true: "call", false: "route"}[e.method == "CALL"], Col: "entry", Status: "unchanged",
		})
		if id == "" {
			break
		}
		kids := map[string][]routeKid{} // the ways' calls: each hop names the next
		for _, w := range e.ways {
			from, kind := id, map[bool]string{true: "call", false: "http"}[e.method == "CALL"]
			for _, h := range w.Chain {
				hk := declKey{h.Path, h.Owner, ownName(h.Name)}
				to := declID(hk)
				kids[from] = append(kids[from], routeKid{to: to, kind: kind, at: h.In + ":" + strconv.Itoa(h.At), line: h.At})
				from, kind = to, "call"
				reached[hk] = true
			}
		}
		b.walk(RFlow{Method: e.method, Route: e.route, Entry: id}, id, kids, e.ways)
	}
	// a changed declaration no way reaches: a flow of its own, first those no other changed one calls, then any
	// still off the route (changed ones that call each other)
	called := map[declKey]bool{}
	for _, k := range changed {
		for _, c := range b.syms[k].s.down {
			called[c.To] = true
		}
	}
	// a flow starts at what runs: not at a type that calls nothing, nor at a class whose changed methods hold it
	runs := func(k declKey) bool {
		s := b.syms[k].s
		if s.Kind != "type" { // a function, a method, a constant that holds an arrow function
			return true
		}
		if len(s.down) == 0 {
			return false
		}
		return !slices.ContainsFunc(changed, func(o declKey) bool {
			c := b.syms[o].s
			return o != k && c.Path == s.Path && c.From >= s.From && c.To <= s.To && c.From > 0
		})
	}
	slices.SortStableFunc(changed, func(a, c declKey) int { return cmp.Compare(b.stopOf(a.Path), b.stopOf(c.Path)) })
	for _, rest := range []bool{false, true} {
		for _, k := range changed {
			_, on := b.ids[declID(k)]
			if reached[k] || on || (called[k] && !rest) || !runs(k) {
				continue
			}
			if len(b.r.Flows) >= maxFlows || b.full {
				if rest { // counted once: the last pass sees every declaration still off the route
					b.r.Cut++
				}
				continue
			}
			id := b.decl(k)
			if id == "" {
				break
			}
			b.walk(RFlow{Route: b.syms[k].name, Entry: id}, id, nil, nil)
		}
	}
	b.affected(changed)
	if len(b.r.Flows) == 0 {
		return nil
	}
	return b.r
}

func (b *router) stopOf(p string) int {
	if s := b.stop[p]; s > 0 {
		return s
	}
	return 1 << 20
}

// declID is k's node id: path#name, path#Owner.name for a method.
func declID(k declKey) string {
	if k.Owner != "" {
		return k.Path + "#" + k.Owner + "." + k.Name
	}
	return k.Path + "#" + k.Name
}

// node adds n under id unless it is there; "" past the budget.
func (b *router) node(id string, n RNode) string {
	if _, ok := b.ids[id]; ok {
		return id
	}
	if len(b.r.Nodes) >= maxRouteNodes {
		b.full = true
		b.r.Cut++
		return ""
	}
	n.ID = id
	b.ids[id] = len(b.r.Nodes)
	b.r.Nodes = append(b.r.Nodes, n)
	return id
}

// decl adds the declaration k: its symbol's name and state when the index knows it.
func (b *router) decl(k declKey) string {
	n := RNode{Label: k.Name, Path: k.Path, Kind: "code", Type: "function", Col: "domain", Status: "unchanged", Stop: b.stop[k.Path]}
	if rs, ok := b.syms[k]; ok {
		n.Label, n.Line, n.Status = rs.name, rs.s.Line, cmp.Or(rs.s.State, "unchanged")
	}
	return b.node(declID(k), n)
}

// walk adds the flow f from start: depth first, each node's calls, queries and requests in line order. kids holds
// the ways' calls; a changed declaration adds its own (Symbol.down) that the PR adds or that lead to another changed
// one, an unchanged one only what it reaches.
func (b *router) walk(f RFlow, start string, kids map[string][]routeKid, ways []Way) {
	f.ID = string(rune('A' + len(b.r.Flows))) //nolint:gosec // at most maxFlows
	b.r.Flows = append(b.r.Flows, f)
	b.flow, b.order = f.ID, 0
	handlers := map[string]bool{}
	for _, w := range ways {
		if len(w.Chain) > 0 {
			h := w.Chain[0]
			handlers[declID(declKey{h.Path, h.Owner, ownName(h.Name)})] = true
		}
	}
	seen := map[string]bool{}
	var visit func(id string, effects []routeKid)
	visit = func(id string, effects []routeKid) {
		if seen[id] {
			return
		}
		seen[id] = true
		ks := append(slices.Clone(kids[id]), effects...)
		k, isDecl := b.keyOf(id)
		var down map[string][]routeKid // an unchanged callee's tables and systems
		if rs, ok := b.syms[k]; isDecl && ok && rs.s.State != "" {
			for _, c := range rs.s.down {
				// a long declaration the PR changes in one line calls much the PR doesn't touch: only the calls on
				// added lines, and those into other changed declarations
				if to, ok := b.syms[c.To]; !b.added[k.Path+":"+strconv.Itoa(c.At)] && (!ok || to.s.State == "") {
					continue
				}
				ks = append(ks, routeKid{
					to: declID(c.To), kind: map[bool]string{true: "interface", false: "call"}[c.Via != ""],
					via: c.Via, at: k.Path + ":" + strconv.Itoa(c.At), line: c.At,
				})
				if len(c.Stores)+len(c.Requests) > 0 {
					if down == nil {
						down = map[string][]routeKid{}
					}
					down[declID(c.To)] = effectsOf(c.Stores, c.Requests, false)
				}
			}
			ks = append(ks, effectsOf(rs.s.Stores, rs.s.Requests, true)...)
		}
		slices.SortStableFunc(ks, func(a, c routeKid) int { return cmp.Compare(cmp.Or(a.line, 1<<30), cmp.Or(c.line, 1<<30)) })
		done := map[string]bool{} // a callee once, a table once per verb: a read and a write both show
		for _, kd := range ks {
			if done[kd.to+" "+kd.verb] || b.full {
				continue
			}
			done[kd.to+" "+kd.verb] = true
			to := b.target(kd, handlers)
			if to == "" {
				return
			}
			b.edge(REdge{From: id, To: to, Kind: kd.kind, Verb: kd.verb, Via: kd.via, At: kd.at})
			if kd.kind != "db" && kd.kind != "request" {
				visit(to, down[to])
			}
		}
	}
	visit(start, nil)
}

// effectsOf is the tables and systems as kids: own only the queries and requests of the declaration itself.
func effectsOf(stores []StorePath, reqs []OutsideCall, own bool) []routeKid {
	var out []routeKid
	for _, p := range stores {
		if own && len(p.Calls) > 0 {
			continue
		}
		_, l := splitAt(p.At)
		out = append(out, routeKid{to: "table:" + p.Table, kind: "db", verb: p.Kind, at: p.At, line: l})
	}
	for _, c := range reqs {
		if own && len(c.Calls) > 1 {
			continue
		}
		out = append(out, routeKid{to: "system:" + c.System, kind: "request", at: c.Path + ":" + strconv.Itoa(c.Line), line: c.Line})
	}
	return out
}

func (b *router) keyOf(id string) (declKey, bool) {
	p, n, ok := strings.Cut(id, "#")
	o, m, dot := strings.Cut(n, ".")
	if !dot || strings.Contains(n, " ") {
		o, m = "", n
	}
	return declKey{p, o, m}, ok && !strings.Contains(p, ":")
}

// target adds kd's node: a table, a system, or a declaration (a handler when a way starts at it).
func (b *router) target(kd routeKid, handlers map[string]bool) string {
	name := kd.to[strings.Index(kd.to, ":")+1:]
	switch {
	case strings.HasPrefix(kd.to, "table:"):
		return b.node(kd.to, RNode{Label: name, Kind: "effect", Type: "table", Col: "store", Status: "unchanged"})
	case strings.HasPrefix(kd.to, "system:"):
		return b.node(kd.to, RNode{Label: name, Kind: "effect", Type: "system", Col: "dependency", Status: "unchanged"})
	}
	k, _ := b.keyOf(kd.to)
	id := b.decl(k)
	if id != "" && handlers[id] {
		b.r.Nodes[b.ids[id]].Col = "handler"
	}
	return id
}

func (b *router) edge(e REdge) {
	key := b.flow + "\x00" + e.From + "\x00" + e.To + "\x00" + e.Verb
	if b.edges[key] {
		return
	}
	if len(b.r.Edges) >= maxRouteEdges {
		b.full = true
		b.r.Cut++
		return
	}
	b.edges[key] = true
	if e.Flow == "" && e.Status != "affected" {
		b.order++
		e.Flow, e.Order = b.flow, b.order
	}
	if b.added[e.At] && e.Status == "" {
		e.Status = "new"
	}
	b.r.Edges = append(b.r.Edges, e)
}

// affected adds the places outside the PR that name a declaration whose signature the PR changes: they may break.
func (b *router) affected(changed []declKey) {
	for _, k := range changed {
		rs := b.syms[k]
		id := declID(k)
		if _, ok := b.ids[id]; !ok || rs.s.State != "signature" {
			continue
		}
		n := 0
		for _, r := range rs.s.Outside {
			if r.Test || r.In == "" || n >= maxRouteAffected {
				continue
			}
			from := b.node(declID(declKey{r.Path, r.owner, ownName(r.In)}), RNode{
				Label: r.In, Path: r.Path, Line: r.Line, Kind: "affected",
				Type: "function", Col: "domain", Status: "unchanged",
			})
			if from == "" {
				return
			}
			n++
			b.edge(REdge{From: from, To: id, Kind: "call", Status: "affected", At: r.Path + ":" + strconv.Itoa(r.Line)})
		}
	}
}
