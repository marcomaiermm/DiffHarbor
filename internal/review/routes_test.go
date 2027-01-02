package review

import (
	"diffharbor/internal/agent"
	"diffharbor/internal/diff"
	"errors"
	"fmt"
	"io/fs"
	"slices"
	"strings"
	"testing"
	"time"
)

const routesYAML = `
review_model: openai/base
routes:
  - name: auth
    paths: ["**/auth/**"]
    review_model: openai/strong:high
    passes: 3
  - name: migration
    when: |
      touches("**/*.sql")
        && lines > 200
    passes:
      - {}
      - focus: data
        model: openai/other
  - name: docs
    when: only(["**/*.md", "docs/**"]) && !risky
    review_model: openai/cheap:low
    verify_model: openai/check
  - name: outside
    when: pr.fork && pr.author != "marco" && pr.base == "main" && !pr.draft
`

func load(t *testing.T, s string) Settings {
	t.Helper()
	cfg, _, err := ReadSettings(files(map[string]string{"review.yaml": s}))
	if err != nil {
		t.Fatal(err)
	}
	return cfg
}

// The first route that holds picks the models and passes; the server's REVIEW_MODEL yields only to ROUTE_MODELS.
func TestRoutes(t *testing.T) {
	defer func(m, v string, r []string) { agent.Model, agent.VerifyModel, agent.RouteModels = m, v, r }(agent.Model, agent.VerifyModel, agent.RouteModels)
	files := func(ps ...string) (fs []FileFacts) {
		for _, p := range ps {
			fs = append(fs, FileFacts{Path: p})
		}
		return fs
	}
	out := PRFacts{Author: "eve", Base: "main", Fork: true}
	for _, c := range []struct {
		name, server  string
		allowed       []string
		f             Facts
		route, models string // the passes' models
		note          string
	}{
		{"none", "", nil, Facts{Files: files("a.go")}, "", "openai/base", ""},
		{"the first of two", "", nil, Facts{Files: files("x/auth/a.sql"), Lines: 900}, "auth", "openai/strong:high openai/strong:high openai/strong:high", "route auth"},
		{"moved out of the folder", "", nil, Facts{Files: []FileFacts{{Path: "lib/a.go", From: "auth/a.go"}}}, "auth", "openai/strong:high openai/strong:high openai/strong:high", "route auth"},
		{"both halves of a condition", "", nil, Facts{Files: files("db/1.sql"), Lines: 201}, "migration", "openai/base openai/other", "route migration"},
		{"one half", "", nil, Facts{Files: files("db/1.sql"), Lines: 200}, "", "openai/base", ""},
		{"only docs", "", nil, Facts{Files: files("a.md", "docs/x.png")}, "docs", "openai/cheap:low", "route docs"},
		{"docs and code", "", nil, Facts{Files: files("a.md", "b.go")}, "", "openai/base", ""},
		{"no files is not only docs", "", nil, Facts{}, "", "openai/base", ""},
		{"risky docs", "", nil, Facts{Files: files("a.md"), Risk: "risky"}, "", "openai/base", ""},
		{"a stranger", "", nil, Facts{Files: files("a.go"), PR: out}, "outside", "openai/base", "route outside"},
		{"pinned by the server", "openai/pin", nil, Facts{Files: files("auth/a.go")}, "auth", "openai/pin openai/pin openai/pin", "route auth (⚠️ not in the server's ROUTE_MODELS: openai/strong:high)"},
		{"allowed by the server", "openai/pin", []string{"openai/strong"}, Facts{Files: files("auth/a.go")}, "auth", "openai/strong:high openai/strong:high openai/strong:high", "route auth"},
		{"allowed at another level", "openai/pin", []string{"openai/strong:low"}, Facts{Files: files("auth/a.go")}, "auth", "openai/pin openai/pin openai/pin", "route auth (⚠️ not in the server's ROUTE_MODELS: openai/strong:high)"},
		{"a pass's model, pinned", "openai/pin", nil, Facts{Files: files("1.sql"), Lines: 900}, "migration", "openai/pin openai/gpt-6-luna:high", "route migration (⚠️ not in the server's ROUTE_MODELS: openai/other)"},
	} {
		agent.Model, agent.RouteModels = c.server, c.allowed
		cfg, err := load(t, routesYAML).Routed(c.f)
		if err != nil {
			t.Errorf("%s: %v", c.name, err)
			continue
		}
		ps, err := cfg.Finders(c.f)
		var ms []string
		for _, p := range ps {
			ms = append(ms, p.Model)
		}
		if got := strings.Join(ms, " "); err != nil || cfg.Route() != c.route || got != c.models || cfg.RouteNote() != c.note {
			t.Errorf("%s: route %q, models %q, note %q, %v", c.name, cfg.Route(), got, cfg.RouteNote(), err)
		}
	}
	agent.Model, agent.VerifyModel, agent.RouteModels = "", "openai/v", []string{"openai/check"}
	docs, _ := load(t, routesYAML).Routed(Facts{Files: files("a.md")})
	if _, v := docs.Models(); v != "openai/check" {
		t.Errorf("an allowed verify model: %q", v)
	}
	agent.RouteModels = nil
	docs, _ = load(t, routesYAML).Routed(Facts{Files: files("a.md")})
	if r, v := docs.Models(); r != "openai/cheap:low" || v != "openai/v" {
		t.Errorf("VERIFY_MODEL pins: %q %q", r, v)
	}
}

// A route that only sets verify_model leaves the review model alone, and one that names a review model is never inverted.
func TestRouteModels(t *testing.T) {
	t.Setenv("OPENAI_API_KEY", "k")
	t.Setenv("ANTHROPIC_API_KEY", "k")
	f := Facts{Files: []FileFacts{{Path: "a.go"}}}
	cfg, _ := load(t, "review_model: openai/base\nroutes: [{name: a, paths: ['*.go'], verify_model: openai/v}]").Routed(f)
	if r, v := cfg.Models(); r != "openai/base" || v != "openai/v" {
		t.Errorf("verify only: %q %q", r, v)
	}
	cfg, _ = load(t, "model_inversion: true\nroutes: [{name: a, paths: ['*.go'], review_model: openai/x}]").Routed(f)
	cfg.Authors = []string{"openai"}
	if r, _ := cfg.Models(); r != "openai/x" || cfg.Inversion() != "" {
		t.Errorf("inverted a route's model: %q %q", r, cfg.Inversion())
	}
}

func TestRoutesRefused(t *testing.T) {
	for bad, why := range map[string]string{
		`{name: a, when: riksy}`:                             "did you mean 'risky'",
		`{name: a, when: "pr.lables"}`:                       "undefined field 'lables'",
		`{name: a, when: "pr.title == ''"}`:                  "undefined field 'title'",
		`{name: a, when: lines}`:                             "of type int",
		`{name: a, when: "lines > "}`:                        "line 1",
		`{name: a, when: "false && touches('[')"}`:           "glob",
		`{name: a, when: "only(['a', '['])"}`:                "glob",
		`{name: a, paths: ["["]}`:                            "glob",
		`{name: a}`:                                          "want paths",
		`{paths: [a]}`:                                       "name",
		`{name: "a](http://x)", paths: [a]}`:                 "name",
		`{name: a, paths: [a], revew_model: x/y}`:            "revew_model",
		`{name: a, paths: [a], review_model: --tools}`:       "provider/id",
		`{name: a, paths: [a], passes: 4}`:                   "1 to 3",
		`{name: a, paths: [a], passes: 0}`:                   "1 to 3",
		`{name: a, paths: [a], passes: []}`:                  "1 to 3",
		`{name: a, paths: [a], passes: [{focus: data}]}`:     "the first",
		`{name: a, paths: [a], passes: [{}, {fokus: data}]}`: "fokus",
		`{name: a, paths: [a]}, {name: a, paths: [b]}`:       "second",
	} {
		_, _, err := ReadSettings(files(map[string]string{"review.yaml": "routes: [" + bad + "]"}))
		if err == nil || !strings.Contains(err.Error(), why) {
			t.Errorf("%s: %v, want %q", bad, err, why)
		}
	}
}

// A condition that breaks on a PR fails the review: skipped, its author could dodge the route.
func TestConditionError(t *testing.T) {
	big := make([]FileFacts, 200)
	for _, when := range []string{"files[999].path == 'x'", "files.all(a, files.all(b, files.all(c, a.path + b.path + c.path == '')))"} {
		cfg := load(t, "routes: [{name: a, when: \""+when+"\", passes: 2}]")
		var ce *ConditionError
		if _, err := cfg.Routed(Facts{Files: big}); !errors.As(err, &ce) || ce.Where != "route a" {
			t.Errorf("%s: %v", when, err)
		}
		cfg = load(t, "passes: [{}, {when: \""+when+"\"}]")
		if _, err := cfg.Finders(Facts{Files: big}); !errors.As(err, &ce) || ce.Where != "passes 2" {
			t.Errorf("pass %s: %v", when, err)
		}
	}
}

// The facts are the whole files', also where the review reads less: of a large file, or after a push.
func TestChangedFiles(t *testing.T) {
	a := "diff --git a/auth/a.go b/lib/a.go\nsimilarity index 90%\nrename from auth/a.go\nrename to lib/a.go\n--- a/auth/a.go\n+++ b/lib/a.go\n@@ -1,2 +1,3 @@\n a\n-b\n+c\n+d\n"
	b := "diff --git a/b.go b/b.go\n--- a/b.go\n+++ b/b.go\n@@ -1 +1 @@\n-a\n+b\n"
	rest := "@@ -9 +9 @@\n-a\n+rename from x\n"
	gone := "diff --git a/gone.go b/gone.go\ndeleted file mode 100644\n--- a/gone.go\n+++ /dev/null\n@@ -1 +0,0 @@\n-a\n"
	lock := "diff --git a/go.sum b/go.sum\n--- a/go.sum\n+++ b/go.sum\n@@ -1 +1 @@\n-a\n+b\n"
	none := func(string) bool { return false }
	fa, fb, fgone := FileFacts{"lib/a.go", "auth/a.go", 2, 1, false}, FileFacts{"b.go", "", 2, 2, false}, FileFacts{"gone.go", "", 0, 0, true}
	for _, c := range []struct {
		only map[string]bool
		want []FileFacts
	}{
		{nil, []FileFacts{fa, fb, fgone}},
		{map[string]bool{"b.go": true}, []FileFacts{fb, fgone}},
	} {
		if got := ChangedFiles(a+b+rest+gone+lock, c.only, none); !slices.Equal(got, c.want) {
			t.Errorf("only %v: %+v", c.only, got)
		}
	}
	if f := NewFacts(b, []FileFacts{fb}, diff.Risk{Class: "low"}, PRFacts{}); f.Lines != 2 || f.Risk != "low" || len(f.Files) != 1 {
		t.Errorf("%+v", f)
	}
}

// What a review doesn't read still picks the route: a PR can't hide a change to sensitive code from it.
func TestHiddenChange(t *testing.T) {
	file := func(from, to, head, hunk string) string {
		s := "diff --git a/" + from + " b/" + to + "\n" + head
		if from != to {
			s += "rename from " + from + "\nrename to " + to + "\n"
		}
		if hunk != "" {
			s += "--- a/" + from + "\n+++ b/" + to + "\n" + hunk
		}
		return s
	}
	const edit = "@@ -1 +1,2 @@\n-a\n+b\n+c\n"
	const marked = "@@ -1 +1,2 @@\n-a\n+// Code generated by x. DO NOT EDIT.\n+c\n"
	if ps, _ := diff.Filter(file("auth/a.go", "auth/a.go", "", marked), "", nil, nil, 1); len(ps) > 0 {
		t.Fatalf("read: %q", ps)
	}
	docs := file("README.md", "README.md", "", edit)
	cfg := load(t, `
ignore: [gen]
routes:
  - {name: auth, paths: ["auth/**"]}
  - {name: docs, when: 'only("**/*.md")'}
passes: [{}, {paths: ["auth/**"]}]`)
	for _, c := range []struct {
		name, raw string
		want      FileFacts // beside the README; none: Path ""
		route     string
	}{
		{"docs alone", "", FileFacts{}, "docs"},
		{"moved", file("auth/a.go", "lib/a.go", "similarity index 100%\n", ""), FileFacts{Path: "lib/a.go", From: "auth/a.go"}, "auth"},
		{"empty", file("auth/a b.go", "auth/a b.go", "new file mode 100644\n", ""), FileFacts{Path: "auth/a b.go"}, "auth"},
		{"mode", file("auth/a.sh", "auth/a.sh", "old mode 100644\nnew mode 100755\n", ""), FileFacts{Path: "auth/a.sh"}, "auth"},
		{"binary", file("auth/k.bin", "auth/k.bin", "Binary files a/auth/k.bin and b/auth/k.bin differ\n", ""), FileFacts{Path: "auth/k.bin"}, "auth"},
		{"binary, deleted", file("auth/k.bin", "auth/k.bin", "deleted file mode 100644\nBinary files a/auth/k.bin and /dev/null differ\n", ""), FileFacts{Path: "auth/k.bin", Deleted: true}, "auth"},
		{"a name that stays quoted", "diff --git \"a/auth/x\\ny.go\" \"b/auth/x\\ny.go\"\n--- \"a/auth/x\\ny.go\"\n+++ \"b/auth/x\\ny.go\"\n" + edit, FileFacts{Path: "auth/x\ny.go", Added: 2, Removed: 1}, "auth"},
		{"moved and quoted", "diff --git \"a/auth/x\\ny.go\" b/lib/a.go\nrename from \"auth/x\\ny.go\"\nrename to lib/a.go\n--- \"a/auth/x\\ny.go\"\n+++ b/lib/a.go\n" + edit, FileFacts{Path: "lib/a.go", From: "auth/x\ny.go", Added: 2, Removed: 1}, "auth"},
		{"moved, with quotes of its own", file(`"auth"`, `"x"`, "similarity index 100%\n", ""), FileFacts{Path: `"x"`, From: `"auth"`}, ""},
		{"edited", file("auth/a.go", "auth/a.go", "", edit), FileFacts{Path: "auth/a.go", Added: 2, Removed: 1}, "auth"},
		{"edited and moved to an ignored path", file("auth/a.go", "gen/a.go", "", edit), FileFacts{Path: "gen/a.go", From: "auth/a.go", Added: 2, Removed: 1}, "auth"},
		{"edited and moved to a path never read", file("auth/a.go", "dist/a.go", "", edit), FileFacts{Path: "dist/a.go", From: "auth/a.go", Added: 2, Removed: 1}, "auth"},
		{"marked as generated", file("auth/a.go", "auth/a.go", "", marked), FileFacts{Path: "auth/a.go", Added: 2, Removed: 1}, "auth"},
		{"marked as generated and moved", file("auth/a.go", "lib/a.go", "", marked), FileFacts{Path: "lib/a.go", From: "auth/a.go", Added: 2, Removed: 1}, "auth"},
		{"ignored", file("gen/x.bin", "gen/x.bin", "Binary files a/gen/x.bin and b/gen/x.bin differ\n", ""), FileFacts{}, "docs"},
	} {
		want := []FileFacts{{Path: "README.md", Added: 2, Removed: 1}}
		if c.want.Path != "" {
			want = append(want, c.want)
		}
		fs := ChangedFiles(docs+c.raw, nil, cfg.Ignored)
		if !slices.Equal(fs, want) {
			t.Errorf("%s: %+v", c.name, fs)
		}
		f := NewFacts(docs, fs, diff.Risk{}, PRFacts{})
		got, err := cfg.Routed(f)
		ps, perr := got.Finders(f)
		if err != nil || perr != nil || got.Route() != c.route || (len(ps) == 2) != (c.route == "auth") || f.Lines != 3 {
			t.Errorf("%s: route %q, %d passes, %d lines, %v %v", c.name, got.Route(), len(ps), f.Lines, err, perr)
		}
	}
}

// touches and only look at every file: the same globs once, and other ones until the limit.
func TestPathCost(t *testing.T) {
	f := Facts{Files: make([]FileFacts, 5000)}
	for i := range f.Files {
		f.Files[i].Path = fmt.Sprintf("src/%d.go", i)
	}
	start := time.Now()
	if ok, err := holds(`files.all(f, only("**/*.go"))`, f); !ok || err != nil {
		t.Errorf("the same glob: %v %v", ok, err)
	}
	if _, err := holds(`files.all(f, touches(f.path))`, f); err == nil || !strings.Contains(err.Error(), "cost limit") {
		t.Errorf("a glob per file: %v", err)
	}
	if d := time.Since(start); d > 10*time.Second { // without both, minutes
		t.Errorf("took %v", d)
	}
}

// files reads settings from fs.
func files(m map[string]string) func(string) (string, error) {
	return func(n string) (string, error) {
		if s, there := m[n]; there {
			return s, nil
		}
		return "", fs.ErrNotExist
	}
}

// Only a file that isn't there makes the next one count: one that can't be read is an error, with no settings at all.
func TestReadSettingsUnread(t *testing.T) {
	json := map[string]string{"review.json": `{"profile":"quiet"}`}
	for _, c := range []struct {
		name, bad string
		fs        map[string]string
		from      string
		unread    bool
	}{
		{"yaml beside json", "review.yaml", json, "review.yaml", true},
		{"json alone", "review.json", nil, "review.json", true},
		{"json below yaml", "review.json", map[string]string{"review.yaml": "profile: quiet"}, "review.yaml", false},
	} {
		cfg, src, err := ReadSettings(func(n string) (string, error) {
			if n == c.bad {
				return "", errors.New("502 Bad Gateway")
			}
			return files(c.fs)(n)
		})
		if Unread(err) != c.unread || (err != nil) != c.unread || src.Name != c.from || (cfg.Profile == "quiet") == c.unread || src.Found == c.unread ||
			err != nil && err.Error() != "couldn't be read: 502 Bad Gateway" {
			t.Errorf("%s: %+v %q %v", c.name, src, cfg.Profile, err)
		}
	}
}

// YAML wins over JSON as a whole, also when it is broken, and both formats load alike.
func TestReadSettings(t *testing.T) {
	js := `{"profile":"quiet","ignore":["old"]}`
	for _, c := range []struct {
		name              string
		fs                map[string]string
		from, profile     string
		note, err, ignore string
	}{
		{"none", nil, "review.yaml", "", "", "", ""},
		{"json", map[string]string{"review.json": js}, "review.json", "quiet", "", "", "old"},
		{"yaml over json, not merged", map[string]string{"review.yaml": "profile: assertive", "review.json": js}, "review.yaml", "assertive", "review.json ignored: review.yaml overrides it", "", ""},
		{"all three", map[string]string{"review.yaml": "profile: chill", "review.yml": "a: b", "review.json": js}, "review.yaml", "chill", "review.yml and review.json ignored: review.yaml overrides it", "", ""},
		{"yml", map[string]string{"review.yml": "profile: chill"}, "review.yml", "chill", "", "", ""},
		{"broken yaml, json left alone", map[string]string{"review.yaml": "profile: [", "review.json": js}, "review.yaml", "", "review.json ignored: review.yaml overrides it", "yaml", ""},
		{"empty yaml", map[string]string{"review.yaml": "", "review.json": js}, "review.yaml", "", "review.json ignored: review.yaml overrides it", "", ""},
		{"empty json", map[string]string{"review.json": ""}, "review.json", "", "", "", ""},
		{"comments only", map[string]string{"review.yaml": "# nothing yet\n"}, "review.yaml", "", "", "", ""},
		{"off is no boolean", map[string]string{"review.yaml": "report: off\ndrafts: off"}, "review.yaml", "", "", "", ""},
		{"a list", map[string]string{"review.yaml": "- a"}, "review.yaml", "", "", "at the top", ""},
		{"two documents", map[string]string{"review.yaml": "a: b\n---\nc: d"}, "review.yaml", "", "", "second document", ""},
		{"an unquoted !", map[string]string{"review.yaml": "ignore:\n  - src\n  - !src/a.ts"}, "review.yaml", "", "", "line 3: put !src/a.ts in quotes", ""},
		{"an unquoted *", map[string]string{"review.yaml": "ignore:\n  - **/x"}, "review.yaml", "", "", "line", ""},
		{"a date", map[string]string{"review.yaml": "ignore: [2026-01-01]"}, "review.yaml", "", "", "", "2026-01-01"},
		{"a wrong value", map[string]string{"review.yaml": "profile: loud"}, "review.yaml", "", "", "profile", ""},
	} {
		cfg, src, err := ReadSettings(files(c.fs))
		if (err == nil) != (c.err == "") || err != nil && !strings.Contains(err.Error(), c.err) || src.Name != c.from || cfg.Profile != c.profile ||
			src.Note() != c.note || strings.Join(cfg.Ignore, ",") != c.ignore {
			t.Errorf("%s: %q %q %v note %q, %v", c.name, src.Name, cfg.Profile, cfg.Ignore, src.Note(), err)
		}
	}
}
