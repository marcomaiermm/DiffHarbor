package report

import (
	"encoding/json"
	"os/exec"
	"reflect"
	"strings"
	"testing"
)

// script is a template's text from one mark to the next, both left out.
func script(t *testing.T, file, from, to string) string {
	t.Helper()
	b, err := templates.ReadFile("templates/" + file)
	if err != nil {
		t.Fatal(err)
	}
	_, s, ok := strings.Cut(string(b), from)
	s, _, end := strings.Cut(s, to)
	if !ok || !end {
		t.Fatalf("%s: no %q … %q", file, from, to)
	}
	return s
}

// runJS runs js, which finds in as input and prints JSON, and decodes that into out.
func runJS(t *testing.T, js string, in, out any) {
	t.Helper()
	if _, err := exec.LookPath("node"); err != nil {
		t.Skip("no node")
	}
	arg, err := json.Marshal(in)
	if err != nil {
		t.Fatal(err)
	}
	c := exec.Command("node", "-")
	c.Stdin = strings.NewReader("const input = " + string(arg) + ";\n" + js)
	b, err := c.CombinedOutput()
	if err != nil {
		t.Fatalf("%v: %s", err, b)
	}
	if err := json.Unmarshal(b, out); err != nil {
		t.Fatalf("%v: %s", err, b)
	}
}

// What a changed line marks, in any language: ⟦the words⟧ that changed, not the lines written anew.
func TestWords(t *testing.T) {
	cases := []struct{ name, del, add, wantDel, wantAdd string }{
		{"one word", `x = load(user)`, `x = load(account)`, `x = load(⟦user⟧)`, `x = load(⟦account⟧)`},
		{"two places", `foo(a, b, c)`, `foo(x, b, y)`, `foo(⟦a⟧, b, ⟦c⟧)`, `foo(⟦x⟧, b, ⟦y⟧)`},
		{"one blank joins", `return old name here`, `return new title here`, `return ⟦old name⟧ here`, `return ⟦new title⟧ here`},
		{"part of a name", `  getUser(id)`, `  getUsers(id)`, `  ⟦getUser⟧(id)`, `  ⟦getUsers⟧(id)`},
		{"python, indentation alone", `    return total`, `        return total`, `⟦    ⟧return total`, `⟦        ⟧return total`},
		{"makefile", "\tgo test ./...", "\tgo test -race ./...", "\tgo test ./...", "\tgo test ⟦-race⟧ ./..."},
		{"yaml", `  replicas: 2`, `  replicas: 3`, `  replicas: ⟦2⟧`, `  replicas: ⟦3⟧`},
		{"css", `  margin-top: 4px;`, `  margin-bottom: 4px;`, `  margin-⟦top⟧: 4px;`, `  margin-⟦bottom⟧: 4px;`},
		{"php", `$user->getName();`, `$account->getName();`, `$⟦user⟧->getName();`, `$⟦account⟧->getName();`},
		{"haskell", `total = foldr (+) 0 xs`, `total = foldl' (+) 0 xs`, `total = ⟦foldr⟧ (+) 0 xs`, `total = ⟦foldl'⟧ (+) 0 xs`},
		{"umlauts", `// Größe der Fläche`, `// Größen der Fläche`, `// ⟦Größe⟧ der Fläche`, `// ⟦Größen⟧ der Fläche`},
		{"japanese", `// ユーザーを削除する`, `// ユーザーを作成する`, `// ユーザーを⟦削除⟧する`, `// ユーザーを⟦作成⟧する`},
		{"emoji", `log("done 👍")`, `log("done 👎")`, `log("done ⟦👍⟧")`, `log("done ⟦👎⟧")`},
		{"written anew", `return foo(bar)`, `if err := baz(x); err != nil {`, `return foo(bar)`, `if err := baz(x); err != nil {`},
		{"a short value anew", `"person"`, `"assets"`, `"⟦person⟧"`, `"⟦assets⟧"`},
		{"unchanged", `a b`, `a b`, `a b`, `a b`},
	}
	in := make([][2]string, len(cases))
	for i, c := range cases {
		in[i] = [2]string{c.del, c.add}
	}
	var got [][2]string
	runJS(t, script(t, "words.html", `{{define "wordsjs"}}`, "{{end}}")+`
const show = (l, parts) => parts.reduceRight((s, [a, b]) => s.slice(0, a) + "⟦" + s.slice(a, b) + "⟧" + s.slice(b), l);
console.log(JSON.stringify(input.map(([a, b]) => {
  const [[, , alone]] = mates([a], [b]), [x, y] = words(a, b, alone);
  return [show(a, x), show(b, y)];
})));`, in, &got)
	for i, c := range cases {
		if got[i] != [2]string{c.wantDel, c.wantAdd} {
			t.Errorf("%s: %q, want %q and %q", c.name, got[i], c.wantDel, c.wantAdd)
		}
	}
}

// Lines pair by what they hold, not by their place: a line put before them moves no pair, a sign alone pairs with its
// equal only. Inside a changed word the characters that changed; an emoji stays whole.
func TestMates(t *testing.T) {
	var got struct {
		Pairs [][][3]any
		Chars [2][][2]int
		Emoji [2][][2]int
	}
	runJS(t, script(t, "words.html", `{{define "wordsjs"}}`, "{{end}}")+`
const chars = (a, b) => words(a, b, false).slice(2);
console.log(JSON.stringify({ Pairs: input.map(([d, a]) => mates(d, a)), Chars: chars("getUser(id)", "getUsers(id)"), Emoji: chars("ok 👍", "ok 👎") }));`,
		[][2][]string{
			{{"load(user)", "save(user)"}, {"check(ctx)", "load(user, org)", "save(user, org)"}},
			{{"}", "done(all)"}, {"finish(all, now)", "}"}},
			{{"one thing"}, {"else entirely"}},
		}, &got)
	want := [][][3]any{{{0., 1., false}, {1., 2., false}}, {{0., 1., false}}, {{0., 0., true}}}
	if !reflect.DeepEqual(got.Pairs, want) {
		t.Errorf("pairs %v, want %v", got.Pairs, want)
	}
	if len(got.Chars[0]) != 0 || !reflect.DeepEqual(got.Chars[1], [][2]int{{7, 8}}) {
		t.Errorf("characters %v", got.Chars)
	}
	if e := [][2]int{{3, 5}}; !reflect.DeepEqual(got.Emoji, [2][][2]int{e, e}) {
		t.Errorf("an emoji cut in two: %v", got.Emoji)
	}
}

// The page and a CI report's Offline agree on a file's language.
func TestLang(t *testing.T) {
	files := map[string]string{
		"cmd/main.go": "go", "a/types.d.ts": "typescript", "x.mts": "typescript", "src/a.hpp": "cpp", "Dockerfile": "dockerfile",
		"deploy/Dockerfile.prod": "dockerfile", ".env": "dotenv", "app/.env.local": "dotenv", "Makefile": "make", "rules.mk": "make",
		"CMakeLists.txt": "cmake", "notes.txt": "", "views/home.blade.php": "blade", "index.php": "php", "show.html.erb": "erb",
		"lib/a.ex": "elixir", "Main.scala": "scala", "etc/nginx.conf": "nginx", "app.conf": "", ".editorconfig": "ini", "LICENSE": "",
		"go.sum": "", "constructor": "", "R/fit.R": "r", "Gemfile": "ruby", "Gemfile.lock": "",
	}
	var got map[string]string
	table, err := json.Marshal(Langs)
	if err != nil {
		t.Fatal(err)
	}
	runJS(t, "const langs = "+string(table)+";\nconst lang = path => {"+script(t, "syntax.html", "const lang = path => {", "\n};")+`
};
console.log(JSON.stringify(Object.fromEntries(Object.keys(input).map(f => [f, lang(f) ?? ""]))));`, files, &got)
	for f, want := range files {
		if l := lang(f); l != want || got[f] != want {
			t.Errorf("%s: %q in Go, %q on the page, want %q", f, l, got[f], want)
		}
	}
}
