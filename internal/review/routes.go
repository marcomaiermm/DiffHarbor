package review

import (
	"bytes"
	"diffharbor/internal/agent"
	"diffharbor/internal/diff"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"sync"

	"cel.dev/cel-go/cel"
	"cel.dev/cel-go/common/ast"
	"cel.dev/cel-go/common/types"
	"cel.dev/cel-go/common/types/ref"
	"cel.dev/cel-go/common/types/traits"
	"cel.dev/cel-go/ext"
)

// Route is an entry of routes: the models and passes of the PRs its paths and its condition both hold for. What it
// leaves out stays the repo's.
type Route struct {
	Name        string      `json:"name"`  // shown in the review's footer and in the usage log
	Paths       []string    `json:"paths"` // globs, one changed file is enough
	When        string      `json:"when"`  // a CEL condition on Facts
	ReviewModel string      `json:"review_model"`
	VerifyModel string      `json:"verify_model"`
	Passes      RoutePasses `json:"passes"`

	pathRe *regexp.Regexp
}

// RoutePasses is a route's passes: a list like the repo's, or how many run on the review model. nil: the repo's.
type RoutePasses []Pass

// UnmarshalJSON takes 1 to 3 or a list.
func (p *RoutePasses) UnmarshalJSON(b []byte) error {
	var n *int
	if json.Unmarshal(b, &n) != nil {
		var ps []Pass
		if err := strict(b, &ps); err != nil {
			return err
		}
		if len(ps) == 0 {
			return errors.New("passes: an empty list, want 1 to 3 passes")
		}
		*p = ps
		return nil
	}
	if n == nil { // null
		return nil
	}
	if *n < 1 || *n > 3 {
		return fmt.Errorf("passes %d: want 1 to 3, or a list", *n)
	}
	*p = make([]Pass, *n)
	for k := 1; k < *n; k++ {
		(*p)[k].same = true
	}
	return nil
}

// UnmarshalJSON refuses unknown keys: a typo in review_model would leave a route without effect.
func (r *Route) UnmarshalJSON(b []byte) error {
	type plain Route
	return strict(b, (*plain)(r))
}

func strict(b []byte, v any) error {
	d := json.NewDecoder(bytes.NewReader(b))
	d.DisallowUnknownFields()
	return d.Decode(v)
}

// routeName goes into comments: no markdown.
var routeName = regexp.MustCompile(`^[\p{L}\p{N}][\p{L}\p{N} ./-]{0,39}$`)

// checkRoutes validates routes and compiles their globs; it returns the models they name.
func checkRoutes(rs []Route) (models []string, err error) {
	if len(rs) > 50 {
		return nil, fmt.Errorf("routes: %d, want at most 50", len(rs))
	}
	seen := map[string]bool{}
	for i, r := range rs {
		if !routeName.MatchString(r.Name) {
			return nil, fmt.Errorf("routes %d: name %q: want 1 to 40 letters, digits, spaces, dots, slashes or hyphens", i+1, r.Name)
		}
		if seen[r.Name] {
			return nil, fmt.Errorf("routes %d: a second %q", i+1, r.Name)
		}
		seen[r.Name] = true
		if len(r.Paths) == 0 && strings.TrimSpace(r.When) == "" {
			return nil, fmt.Errorf("route %s: want paths, when or both", r.Name)
		}
		if len(r.Paths) > 0 {
			if rs[i].pathRe, err = globRe(r.Paths...); err != nil {
				return nil, fmt.Errorf("route %s: paths: %w", r.Name, err)
			}
		}
		if r.When != "" {
			if err := checkWhen(r.When); err != nil {
				return nil, fmt.Errorf("route %s: when: %w", r.Name, err)
			}
		}
		ms, err := checkPasses(r.Passes)
		if err != nil {
			return nil, fmt.Errorf("route %s: %w", r.Name, err)
		}
		models = append(append(models, r.ReviewModel, r.VerifyModel), ms...)
	}
	return models, nil
}

// routed is what Routed took from the route it chose, as far as the server allows its models.
type routed struct {
	name           string
	review, verify string
	passes         bool     // Settings.Passes are the route's
	denied         []string // its models the server's own keep out
}

// Routed returns the settings for a PR that f describes: cfg with the models and passes of the first route that
// holds, cfg itself without one. An error is a ConditionError.
func (cfg Settings) Routed(f Facts) (Settings, error) {
	for _, r := range cfg.Routes {
		if r.pathRe != nil && !f.touches(r.pathRe) {
			continue
		}
		if r.When != "" {
			ok, err := holds(r.When, f)
			if err != nil {
				return cfg, &ConditionError{"route " + r.Name, err}
			}
			if !ok {
				continue
			}
		}
		to := routed{name: r.Name}
		may := func(m, pinned string) string {
			if m != "" && !agent.RouteMay(m, pinned) {
				if !slices.Contains(to.denied, m) {
					to.denied = append(to.denied, m)
				}
				return ""
			}
			return m
		}
		to.review, to.verify = may(r.ReviewModel, agent.Model), may(r.VerifyModel, agent.VerifyModel)
		if r.Passes != nil {
			to.passes, cfg.Passes = true, slices.Clone([]Pass(r.Passes))
			for k := range cfg.Passes {
				cfg.Passes[k].Model = may(cfg.Passes[k].Model, agent.Model)
			}
		}
		cfg.routed = to
		return cfg, nil
	}
	return cfg, nil
}

// unrouted is cfg with the models it has without its route.
func (cfg Settings) unrouted() Settings {
	cfg.routed = routed{}
	return cfg
}

// Route is the name of the route Routed chose, "" for none.
func (cfg Settings) Route() string { return cfg.routed.name }

// RouteNote names the route for the review's footer, and its models that the server doesn't allow.
func (cfg Settings) RouteNote() string {
	if cfg.routed.name == "" {
		return ""
	}
	n := "route " + cfg.routed.name
	if len(cfg.routed.denied) > 0 {
		n += " (⚠️ not in the server's ROUTE_MODELS: " + strings.Join(cfg.routed.denied, ", ") + ")"
	}
	return n
}

// Facts is what a condition reads. The PR's title, description and branch are left out: its author could pick a
// weaker review with them.
type Facts struct {
	Files []FileFacts // ChangedFiles
	Lines int         // the changed lines this review reads
	Risk  string      // diff.Classify's class of the whole PR
	PR    PRFacts
}

// FileFacts is a changed file.
type FileFacts struct {
	Path    string `cel:"path"`
	From    string `cel:"from"` // its old path when it was renamed
	Added   int    `cel:"added"`
	Removed int    `cel:"removed"` // 0 for a deleted file
	Deleted bool   `cel:"deleted"`
}

// PRFacts is what conditions may read of the PR itself. A review in the terminal has none of it.
type PRFacts struct {
	Draft  bool   `cel:"draft"`
	Author string `cel:"author"`
	Base   string `cel:"base"`
	Fork   bool   `cel:"fork"`
}

// ChangedFiles lists the files of raw, the PR's whole diff, that a condition counts: those the review reads, and those
// it doesn't though the PR changes them, or a PR could hide its change to sensitive code from a route. So a deleted
// file counts, one without lines (moved, binary, empty, another mode), one left out as too large, as a repeated edit
// or because it says it is generated, which its author could write into any file, and one moved to where a review
// doesn't look. What the repo ignores stays out, a deleted file aside, and what Skipped leaves out by its path.
// only (nil = all) limits the files with lines to those a push changed.
func ChangedFiles(raw string, only map[string]bool, ignored func(string) bool) []FileFacts {
	skipped := diff.Skipped(raw)
	var fs []FileFacts
	for _, h := range diff.Heads(raw) {
		hidden := h.From != "" && (ignored(h.Path) || diff.Skip(h.Path))
		switch {
		case h.Deleted:
			fs = append(fs, FileFacts{Path: h.Path, Deleted: true})
		case ignored(h.Path) && (h.From == "" || ignored(h.From)):
		case h.Bare || hidden || (only == nil || only[h.Path]) && !skipped(h.Path):
			fs = append(fs, FileFacts{Path: h.Path, From: h.From, Added: h.Added, Removed: h.Removed})
		}
	}
	return fs
}

// NewFacts are the facts of a review that reads the diff d; files are ChangedFiles.
func NewFacts(d string, files []FileFacts, risk diff.Risk, pr PRFacts) Facts {
	return Facts{Files: files, Lines: diff.Changed(d), Risk: risk.Class, PR: pr}
}

// touches reports whether re matches a changed file, by its old path too: moving a file out of a folder changes it.
func (f Facts) touches(re *regexp.Regexp) bool {
	return slices.ContainsFunc(f.Files, func(x FileFacts) bool { return re.MatchString(x.Path) || x.From != "" && re.MatchString(x.From) })
}

// only reports whether re matches every changed file, by both paths of a renamed one.
func (f Facts) only(re *regexp.Regexp) bool {
	return len(f.Files) > 0 && !slices.ContainsFunc(f.Files, func(x FileFacts) bool {
		return !re.MatchString(x.Path) || x.From != "" && !re.MatchString(x.From)
	})
}

// ConditionError is a condition that loaded but can't be answered for a PR. The review fails: skipped, a route for
// sensitive code could be dodged by a PR built to break its condition.
type ConditionError struct {
	Where string
	Err   error
}

func (e *ConditionError) Error() string { return e.Where + ": when: " + e.Err.Error() }
func (e *ConditionError) Unwrap() error { return e.Err }

// whenCost bounds a condition: CEL's own count of steps, well under a second.
const whenCost = 1_000_000

// pathFuncs are the functions on the changed files, each of a glob or a list of them.
var pathFuncs = map[string]func(Facts, *regexp.Regexp) bool{"touches": Facts.touches, "only": Facts.only}

// baseEnv holds all but pathFuncs, which read one PR's facts: whenEnv adds them.
var baseEnv = sync.OnceValues(func() (*cel.Env, error) {
	return cel.NewEnv(
		ext.NativeTypes(reflect.TypeFor[FileFacts](), reflect.TypeFor[PRFacts](), ext.ParseStructTags(true)),
		cel.Variable("files", cel.ListType(cel.ObjectType("review.FileFacts"))),
		cel.Variable("lines", cel.IntType),
		cel.Variable("risk", cel.StringType),
		cel.Variable("risky", cel.BoolType),
		cel.Variable("pr", cel.ObjectType("review.PRFacts")),
	)
})

// pathCalls answers pathFuncs for one evaluation: the same globs once, and each new ones at the cost of a look at
// every file, which CEL would count as one step.
type pathCalls struct {
	f    Facts
	seen map[string]ref.Val
	cost uint64 // the last call's
}

func (c *pathCalls) call(name string, v ref.Val) ref.Val {
	gs := globs(v)
	key := name + "\x00" + strings.Join(gs, "\x00")
	c.cost = 1 + uint64(len(gs))
	if r, there := c.seen[key]; there {
		return r
	}
	c.cost += uint64(len(key) + len(c.f.Files)*max(len(gs), 1))
	var r ref.Val
	if re, err := globRe(gs...); err != nil {
		r = types.NewErr("%s: %v", name, err)
	} else {
		r = types.Bool(pathFuncs[name](c.f, re))
	}
	c.seen[key] = r
	return r
}

// CallCost is CEL's hook for what a call cost, asked right after it.
func (c *pathCalls) CallCost(name, _ string, _ []ref.Val, _ ref.Val) *uint64 {
	if pathFuncs[name] == nil {
		return nil
	}
	return &c.cost
}

func whenEnv(c *pathCalls) (*cel.Env, error) {
	env, err := baseEnv()
	if err != nil {
		return nil, err
	}
	var opts []cel.EnvOption
	for name := range pathFuncs {
		call := cel.UnaryBinding(func(v ref.Val) ref.Val { return c.call(name, v) })
		opts = append(opts, cel.Function(name,
			cel.Overload(name+"_string", []*cel.Type{cel.StringType}, cel.BoolType, call),
			cel.Overload(name+"_list", []*cel.Type{cel.ListType(cel.StringType)}, cel.BoolType, call)))
	}
	return env.Extend(opts...)
}

// globs are the argument of a path function.
func globs(v ref.Val) (gs []string) {
	l, ok := v.(traits.Lister)
	if !ok {
		return []string{fmt.Sprint(v.Value())}
	}
	for it := l.Iterator(); it.HasNext() == types.True; {
		gs = append(gs, fmt.Sprint(it.Next().Value()))
	}
	return gs
}

// compile parses and type-checks a condition.
func compile(env *cel.Env, when string) (*cel.Ast, error) {
	a, iss := env.Compile(when)
	if iss.Err() != nil {
		e := iss.Errors()[0]
		return nil, fmt.Errorf("%s (line %d, column %d)", e.Message, e.Location.Line(), e.Location.Column()+1)
	}
	if a.OutputType() != cel.BoolType {
		return nil, fmt.Errorf("it is of type %s, want true or false", a.OutputType())
	}
	return a, nil
}

// checkWhen reports what is wrong with a condition before any PR: its syntax, names, types and globs.
func checkWhen(when string) error {
	env, err := whenEnv(&pathCalls{})
	if err != nil {
		return err
	}
	a, err := compile(env, when)
	if err != nil {
		return err
	}
	ast.PreOrderVisit(a.NativeRep().Expr(), ast.NewExprVisitor(func(e ast.Expr) {
		if e.Kind() != ast.CallKind || pathFuncs[e.AsCall().FunctionName()] == nil {
			return
		}
		args := e.AsCall().Args()
		if args[0].Kind() == ast.ListKind {
			args = args[0].AsList().Elements()
		}
		for _, x := range args {
			if x.Kind() == ast.LiteralKind {
				_, gerr := globRe(globs(x.AsLiteral())...)
				err = errors.Join(err, gerr)
			}
		}
	}))
	return err
}

// holds answers a condition for a PR.
func holds(when string, f Facts) (bool, error) {
	calls := &pathCalls{f: f, seen: map[string]ref.Val{}}
	env, err := whenEnv(calls)
	if err != nil {
		return false, err
	}
	a, err := compile(env, when)
	if err != nil {
		return false, err
	}
	p, err := env.Program(a, cel.CostLimit(whenCost), cel.CostTracking(calls))
	if err != nil {
		return false, err
	}
	v, _, err := p.Eval(map[string]any{"files": f.Files, "lines": f.Lines, "risk": f.Risk, "risky": f.Risk == "risky", "pr": f.PR})
	if err != nil {
		return false, err
	}
	return v == types.True, nil
}
