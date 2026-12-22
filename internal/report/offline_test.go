package report

import (
	"encoding/base64"
	"encoding/json"
	"io/fs"
	"maps"
	"slices"
	"strings"
	"testing"
	"testing/fstest"
)

// importMap is the data: URLs of Offline's import map, decoded, by URL.
func importMap(t *testing.T, page string) map[string]string {
	t.Helper()
	_, m, ok := strings.Cut(page, `<script type="importmap">`)
	m, _, _ = strings.Cut(m, "</script>")
	var im struct{ Imports map[string]string }
	if err := json.Unmarshal([]byte(m), &im); !ok || err != nil {
		t.Fatalf("no import map: %v", err)
	}
	out := map[string]string{}
	for u, d := range im.Imports {
		b, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(d, "data:text/javascript;base64,"))
		if err != nil {
			t.Fatal(err)
		}
		out[u] = string(b)
	}
	return out
}

// The stylesheet comes inside with its font, the module with what it imports (absolute: a data: URL is no base),
// the grammar of the page's file and the fallback theme; not the grammar no file needs, not the ERD's ELK on a page
// without one, not what the binary lacks.
func TestOffline(t *testing.T) {
	saved := cdn
	t.Cleanup(func() { cdn = saved })
	cdn = fstest.MapFS{
		"npm/f@1/index.css":     {Data: []byte(`@font-face{src:url(./files/a.woff2) format("woff2")}`)},
		"npm/f@1/files/a.woff2": {Data: []byte("font")},
		"npm/hl@1/+esm": {Data: []byte(`import{x}from"/npm/dep@1/+esm";const l={go:()=>import("/npm/@shikijs/langs@1/go/+esm"),` +
			`rb:()=>import("/npm/@shikijs/langs@1/ruby/+esm")},t=()=>import("/npm/@shikijs/themes@1/tokyo-night/+esm");`)},
		"npm/dep@1/+esm":                         {Data: []byte(`export const x=1`)},
		"npm/elkjs@1/+esm":                       {Data: []byte(`export default 1`)},
		"npm/@ui/web@1/browser/menu.js":          {Data: []byte(`import{a}from"./chunks/A.js";import"./chunks/A.js"`)},
		"npm/@ui/web@1/browser/chunks/A.js":      {Data: []byte(`import"../base.js";export const a=1`)},
		"npm/@ui/web@1/browser/base.js":          {Data: []byte(`export{}`)},
		"npm/@shikijs/langs@1/go/+esm":           {Data: []byte(`export default"go"`)},
		"npm/@shikijs/langs@1/ruby/+esm":         {Data: []byte(`export default"ruby"`)},
		"npm/@shikijs/themes@1/tokyo-night/+esm": {Data: []byte(`export default"tn"`)},
	}
	page := `<html><head><link rel="stylesheet" href="https://cdn.jsdelivr.net/npm/f@1/index.css"></head><body>` +
		`<table data-path="a/b.go"></table><script type="module">import "https://cdn.jsdelivr.net/npm/hl@1/+esm";` +
		`import "https://cdn.jsdelivr.net/npm/@ui/web@1/browser/menu.js"; import "https://cdn.jsdelivr.net/npm/gone@1/+esm"; $$("[data-erd]"); import("https://cdn.jsdelivr.net/npm/elkjs@1/+esm")</script></body></html>`
	s := string(Offline([]byte(page), "", ""))
	if !strings.Contains(s, `<style>@font-face{src:url(data:font/woff2;base64,Zm9udA==) format("woff2")}</style>`) || strings.Contains(s, "<link") {
		t.Errorf("stylesheet not inside: %s", s)
	}
	if i, j := strings.Index(s, "Content-Security-Policy"), strings.Index(s, `<script type="importmap">`); i < 0 || j < i || j > strings.Index(s, "<body>") {
		t.Error("the CSP and the import map aren't first in the head")
	}
	m := importMap(t, s)
	got := slices.Sorted(maps.Keys(m))
	want := []string{
		"https://cdn.jsdelivr.net/npm/@shikijs/langs@1/go/+esm", "https://cdn.jsdelivr.net/npm/@shikijs/themes@1/tokyo-night/+esm",
		"https://cdn.jsdelivr.net/npm/@ui/web@1/browser/base.js", "https://cdn.jsdelivr.net/npm/@ui/web@1/browser/chunks/A.js",
		"https://cdn.jsdelivr.net/npm/@ui/web@1/browser/menu.js",
		"https://cdn.jsdelivr.net/npm/dep@1/+esm", "https://cdn.jsdelivr.net/npm/hl@1/+esm",
	}
	if !slices.Equal(got, want) {
		t.Fatalf("modules %q, want %q", got, want)
	}
	if hl := m["https://cdn.jsdelivr.net/npm/hl@1/+esm"]; !strings.HasPrefix(hl, `import{x}from"https://cdn.jsdelivr.net/npm/dep@1/+esm";`) ||
		!strings.Contains(hl, `import("https://cdn.jsdelivr.net/npm/@shikijs/langs@1/ruby/+esm")`) {
		t.Errorf("imports not absolute: %s", hl)
	}
	if a := m["https://cdn.jsdelivr.net/npm/@ui/web@1/browser/chunks/A.js"]; a != `import"https://cdn.jsdelivr.net/npm/@ui/web@1/browser/base.js";export const a=1` {
		t.Errorf("a relative import isn't absolute: %s", a)
	}
	if !strings.Contains(string(Offline([]byte(strings.Replace(page, "<table", "<div class=dbc data-erd></div><table", 1)))), "npm/elkjs@1") {
		t.Error("a page with an ERD has no ELK")
	}
	cdn = fstest.MapFS{}
	if s := string(Offline([]byte(page))); s != page {
		t.Errorf("a binary without the files changed the page: %s", s)
	}
}

// With the files fetched (the image's build runs fetch before go test): every jsdelivr URL of the templates is in
// the binary, and a page keeps none of them outside its import map.
func TestOfflineFetched(t *testing.T) {
	if _, err := fs.Stat(cdn, "npm"); err != nil {
		t.Skip("no jsdelivr files: go run ./internal/report/fetch")
	}
	for _, u := range Roots() {
		if _, err := fs.Stat(cdn, strings.TrimPrefix(u, Jsdelivr)); err != nil {
			t.Errorf("%s not fetched", u)
		}
	}
	b, _, err := Render(Data{Repo: "o/r", Number: 1, SHA: "abc", Diff: prDiff})
	if err != nil {
		t.Fatal(err)
	}
	s := string(Offline(b))
	m := importMap(t, s)
	_, page, _ := strings.Cut(s, "</script>") // past the import map
	for _, u := range cdnURL.FindAllString(page, -1) {
		if _, ok := m[u]; !ok && !strings.Contains(u, "/npm/elkjs@") {
			t.Errorf("%s loads from the CDN", u)
		}
	}
	t.Logf("%d KB, %d modules", len(s)/1024, len(m))
}
