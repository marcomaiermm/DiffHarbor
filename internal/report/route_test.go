package report

import (
	"diffharbor/internal/review"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
)

// routeOf is the route, one line per edge: flow and order, from, kind, to | status.
func routeOf(r *Route) string {
	var b strings.Builder
	for _, e := range r.Edges {
		fmt.Fprintf(&b, "%s%d %s -%s-> %s|%s\n", e.Flow, e.Order, e.From, e.Kind, e.To, e.Status)
	}
	return b.String()
}

// POST /refunds reaches Refund, which logs (line 4) before it calls Issue (line 5): the calls in line order. Issue
// writes refunds itself, calls Post, unchanged, which reads accounts two calls down, and sends a request to stripe.
// Helper, which no way reaches, is a flow of its own. Use, outside the PR, calls Issue, whose signature changed.
// Issue's call of Audit is on a line the PR doesn't touch: left out.
func TestBuildRoute(t *testing.T) {
	way := func(chain ...Hop) Way {
		return Way{Method: "POST", Route: "/refunds", Path: "api/routes.go", Line: 2, Chain: chain}
	}
	refund := Hop{Name: "Refund", Path: "api/refund.go", Line: 3, In: "api/routes.go", At: 2}
	issue := Hop{Name: "Issue", Path: "svc/issue.go", Line: 3, In: "api/refund.go", At: 5}
	d := Data{
		Diff: newFile("api/refund.go", "package api\n\nfunc Refund() {\n\tlog.Info()\n\tsvc.Issue()\n}\n") +
			newFile("svc/helper.go", "package svc\n\nfunc Helper() {}\n") +
			"diff --git a/svc/issue.go b/svc/issue.go\n--- a/svc/issue.go\n+++ b/svc/issue.go\n@@ -6,0 +6,1 @@\n+\tledger.Post()\n",
		Flow: []review.Step{{Title: "API", Files: []string{"api/refund.go"}}, {Title: "Helpers", Files: []string{"svc/helper.go"}}},
		Symbols: map[string][]Symbol{
			"Refund": {{
				Path: "api/refund.go", Line: 3, From: 3, To: 6, Exact: true, State: "new", Ways: []Way{way(refund)},
				down: []routeCall{{To: declKey{Path: "svc/issue.go", Name: "Issue"}, At: 5}, {To: declKey{Path: "lib/log.go", Name: "Info"}, At: 4}},
			}},
			"Issue": {{
				Path: "svc/issue.go", Line: 3, From: 3, To: 9, Exact: true, State: "signature", Ways: []Way{way(refund, issue)},
				Stores: []StorePath{
					{Kind: "writes", Table: "refunds", At: "svc/issue.go:5"},
					{Kind: "reads", Table: "accounts", At: "ledger/post.go:8", Calls: []StoreCall{{At: "svc/issue.go:6", Callee: "Post"}}},
				},
				Requests: []OutsideCall{{System: "api.stripe.com", Path: "svc/issue.go", Line: 7, Calls: []StoreCall{{At: "svc/issue.go:7", Callee: "Post"}}}},
				down: []routeCall{{
					To: declKey{Path: "ledger/post.go", Name: "Post"}, At: 6,
					Stores: []StorePath{{Kind: "reads", Table: "accounts", At: "ledger/post.go:8"}},
				}, {To: declKey{Path: "svc/audit.go", Name: "Audit"}, At: 8}},
				Outside: []Ref{{Path: "other/use.go", Line: 9, In: "Use"}, {Path: "other/use_test.go", Line: 4, In: "TestUse", Test: true}},
			}},
			"Helper": {{Path: "svc/helper.go", Line: 3, From: 3, To: 3, Exact: true, State: "new"}},
		},
	}
	r := BuildRoute(d)
	if r == nil {
		t.Fatal("no route")
	}
	want := `A1 route:POST /refunds@api/routes.go:2 -http-> api/refund.go#Refund|
A2 api/refund.go#Refund -call-> lib/log.go#Info|new
A3 api/refund.go#Refund -call-> svc/issue.go#Issue|new
A4 svc/issue.go#Issue -db-> table:refunds|
A5 svc/issue.go#Issue -call-> ledger/post.go#Post|new
A6 ledger/post.go#Post -db-> table:accounts|
A7 svc/issue.go#Issue -request-> system:api.stripe.com|
0 other/use.go#Use -call-> svc/issue.go#Issue|affected
`
	if got := routeOf(r); got != want {
		t.Errorf("edges:\n%s\nwant:\n%s", got, want)
	}
	if len(r.Flows) != 2 || r.Flows[0].Route != "/refunds" || r.Flows[1].Route != "Helper" || r.Flows[1].Entry != "svc/helper.go#Helper" {
		t.Errorf("flows %+v", r.Flows)
	}
	cols := map[string]string{}
	for _, n := range r.Nodes {
		cols[n.ID] = n.Col + " " + n.Status + fmt.Sprint(" ", n.Stop)
	}
	for id, c := range map[string]string{
		"route:POST /refunds@api/routes.go:2": "entry unchanged 0", "api/refund.go#Refund": "handler new 1", "svc/issue.go#Issue": "domain signature 0",
		"ledger/post.go#Post": "domain unchanged 0", "table:accounts": "store unchanged 0", "system:api.stripe.com": "dependency unchanged 0",
		"svc/helper.go#Helper": "domain new 2", "other/use.go#Use": "domain unchanged 0",
	} {
		if cols[id] != c {
			t.Errorf("%s: %q, want %q", id, cols[id], c)
		}
	}
}

// downOf keeps calls only, every call site, in line order; an unchanged callee carries what it reaches.
func TestDownOf(t *testing.T) {
	a, b, c := declKey{Path: "a.go", Name: "A"}, declKey{Path: "b.go", Name: "B"}, declKey{Path: "c.go", Name: "C"}
	g := map[declKey][]cgEdge{
		a: {
			{Kind: "calls", Line: 3, SPath: "a.go", SName: "A", TPath: "b.go", TName: "B", TLine: 1},
			{Kind: "references", Line: 4, SPath: "a.go", SName: "A", TPath: "c.go", TName: "C"},
			{Kind: "calls", Line: 5, SPath: "a.go", SName: "A", TPath: "c.go", TName: "C", TLine: 1, Via: "Runner"},
			{Kind: "calls", Line: 6, SPath: "a.go", SName: "A", TPath: "b.go", TName: "B"},
		},
		c: {{Kind: "writes", Line: 2, SPath: "c.go", SName: "C", TName: "items"}},
	}
	got := downOf(g, a, map[declKey][]*Symbol{a: nil, b: {{}}})
	if len(got) != 3 || got[0].To != b || got[0].At != 3 || got[0].Stores != nil || got[1].To != c || got[1].Via != "Runner" ||
		len(got[1].Stores) != 1 || got[1].Stores[0].Table != "items" || got[2].To != b || got[2].At != 6 {
		t.Errorf("%+v", got)
	}
}

// The route's edge cases: a callee the diff calls again on an added line, a read and a write of one table, one route
// registered by two services, changed declarations that only call each other, a lone declaration's empty edges.
func TestBuildRouteCases(t *testing.T) {
	way := func(path string, h Hop) Way {
		return Way{Method: "GET", Route: "/health", Path: path, Line: 1, Chain: []Hop{h}}
	}
	d := Data{
		Diff: "diff --git a/a.go b/a.go\n--- a/a.go\n+++ b/a.go\n@@ -20,0 +20,1 @@\n+\tSave()\n" +
			newFile("b.go", "package x\n\nfunc B() {}\n") + newFile("c.go", "package x\n\nfunc C() {}\n"),
		Symbols: map[string][]Symbol{
			"A": {{
				Path: "a.go", Line: 3, Exact: true, State: "changed", Ways: []Way{way("one/routes.go", Hop{Name: "A", Path: "a.go", In: "one/routes.go", At: 1})},
				down:   []routeCall{{To: declKey{Path: "s.go", Name: "Save"}, At: 10}, {To: declKey{Path: "s.go", Name: "Save"}, At: 20}},
				Stores: []StorePath{{Kind: "reads", Table: "items", At: "a.go:5"}, {Kind: "writes", Table: "items", At: "a.go:6"}},
			}},
			"H": {{Path: "h.go", Line: 3, Exact: true, State: "changed", Ways: []Way{way("two/routes.go", Hop{Name: "H", Path: "h.go", In: "two/routes.go", At: 1})}}},
			"B": {{Path: "b.go", Line: 3, Exact: true, State: "new", down: []routeCall{{To: declKey{Path: "c.go", Name: "C"}, At: 3}}}},
			"C": {{Path: "c.go", Line: 3, Exact: true, State: "new", down: []routeCall{{To: declKey{Path: "b.go", Name: "B"}, At: 3}}}},
		},
	}
	r := BuildRoute(d)
	if r == nil {
		t.Fatal("no route")
	}
	want := `A1 route:GET /health@one/routes.go:1 -http-> a.go#A|
A2 a.go#A -db-> table:items|
A3 a.go#A -db-> table:items|
A4 a.go#A -call-> s.go#Save|new
B1 route:GET /health@two/routes.go:1 -http-> h.go#H|
C1 b.go#B -call-> c.go#C|new
C2 c.go#C -call-> b.go#B|new
`
	if got := routeOf(r); got != want {
		t.Errorf("edges:\n%s\nwant:\n%s", got, want)
	}
	if r.Edges[1].Verb != "reads" || r.Edges[2].Verb != "writes" {
		t.Errorf("verbs %+v", r.Edges[1:3])
	}
	many := Data{Symbols: map[string][]Symbol{}}
	for i := range maxFlows + 2 {
		p := fmt.Sprintf("f%d.go", i)
		many.Diff += newFile(p, "package x\n\nfunc F() {}\n")
		many.Symbols[fmt.Sprintf("F%d", i)] = []Symbol{{Path: p, Line: 3, Exact: true, State: "new"}}
	}
	if r := BuildRoute(many); len(r.Flows) != maxFlows || r.Cut != 2 {
		t.Errorf("flows %d, cut %d: want %d, 2", len(r.Flows), r.Cut, maxFlows)
	}
	lone := BuildRoute(Data{Diff: newFile("b.go", "package x\n\nfunc B() {}\n"), Symbols: map[string][]Symbol{"B": {{Path: "b.go", Line: 3, Exact: true, State: "new"}}}})
	if b, _ := json.Marshal(lone); !strings.Contains(string(b), `"edges":[]`) {
		t.Errorf("%s", b)
	}
}

// A TypeScript class whose method the PR changes: the heads' scan sees only the class, the index's lines give the
// method its state, and the flow starts at the method, not at the class or at an interface that calls nothing.
// A level on the project's own logger moves no data: the route leaves it out, a service that only shares a word doesn't.
func TestLogCall(t *testing.T) {
	for k, want := range map[string]bool{
		"LoggingRepository.error": true, "Logger.warn": true, "AppLogger.info": true, "Log.debug": true, "LogService.log": true,
		"CatalogService.info": false, "LoginService.error": false, "LoggingRepository.setContext": false, "PersonRepository.update": false,
	} {
		if logCall.MatchString(k) != want {
			t.Errorf("logCall(%q) = %v", k, !want)
		}
	}
}

func TestBuildRouteMethods(t *testing.T) {
	src := "export class Svc {\n  a = 1;\n  async run(id: string) {\n    return this.repo.get(id);\n  }\n}\nexport interface Opts {\n  id: string;\n}\n"
	d := Data{
		Diff: "diff --git a/svc.ts b/svc.ts\n--- a/svc.ts\n+++ b/svc.ts\n@@ -4,1 +4,1 @@ export class Svc {\n-    return this.repo.find(id);\n+    return this.repo.get(id);\n" +
			"@@ -8,0 +8,1 @@ export interface Opts {\n+  id: string;\n",
		Sources: map[string]string{"svc.ts": src},
		Symbols: map[string][]Symbol{
			"Svc":     {{Kind: "type", Path: "svc.ts", Line: 1, From: 1, To: 6, Exact: true, down: []routeCall{{To: declKey{Path: "repo.ts", Name: "get"}, At: 4}}}},
			"Svc.run": {{Kind: "method", Path: "svc.ts", Line: 3, From: 3, To: 5, Exact: true, owner: "Svc", down: []routeCall{{To: declKey{Path: "repo.ts", Name: "get"}, At: 4}}}},
			"Opts":    {{Kind: "type", Path: "svc.ts", Line: 7, From: 7, To: 9, Exact: true}},
		},
	}
	r := BuildRoute(d)
	if r == nil {
		t.Fatal("no route")
	}
	if got, want := routeOf(r), "A1 svc.ts#Svc.run -call-> repo.ts#get|new\n"; got != want {
		t.Errorf("edges:\n%s\nwant:\n%s", got, want)
	}
	if len(r.Flows) != 1 || r.Flows[0].Entry != "svc.ts#Svc.run" {
		t.Errorf("flows %+v", r.Flows)
	}
	if st := d.Symbols["Svc.run"][0].State; st != "changed" {
		t.Errorf("Svc.run state %q, want changed", st)
	}
}
