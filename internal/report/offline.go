package report

import (
	"bytes"
	"embed"
	"encoding/base64"
	"encoding/json"
	"io/fs"
	"log"
	"path"
	"regexp"
	"strings"
)

// Langs is Shiki's language for a file extension, a Dockerfile's by its name: the syntax colors the page has
// (syntax.html's lang), the grammars a CI report carries.
var Langs = map[string]string{
	"go": "go", "ts": "typescript", "tsx": "tsx", "js": "javascript", "jsx": "jsx", "mjs": "javascript", "cjs": "javascript",
	"json": "json", "yml": "yaml", "yaml": "yaml", "md": "markdown", "mdx": "mdx", "sql": "sql", "sh": "shellscript", "bash": "shellscript",
	"tf": "hcl", "hcl": "hcl", "lua": "lua", "py": "python", "rs": "rust", "css": "css", "scss": "scss", "html": "html", "vue": "vue",
	"svelte": "svelte", "toml": "toml", "java": "java", "kt": "kotlin", "swift": "swift", "rb": "ruby", "php": "php", "c": "c", "h": "c",
	"cpp": "cpp", "cs": "csharp", "proto": "proto", "graphql": "graphql", "xml": "xml", "dockerfile": "dockerfile",
}

// lang is syntax.html's lang: Shiki's language for the file p, "" for none.
func lang(p string) string {
	name := strings.ToLower(path.Base(p))
	if name == "dockerfile" {
		return "dockerfile"
	}
	return Langs[name[strings.LastIndexByte(name, '.')+1:]]
}

// Jsdelivr is the CDN the page loads its styles, fonts and scripts from.
const Jsdelivr = "https://cdn.jsdelivr.net/"

// cdnFiles holds jsdelivr's files the page loads, by their path there, in cdn/jsdelivr: the image's build fetches them
// (go run ./internal/report/fetch), a checkout has none.
//
//go:embed all:cdn
var cdnFiles embed.FS

// cdn is cdnFiles' jsdelivr folder; a var for tests.
var cdn, _ = fs.Sub(cdnFiles, "cdn/jsdelivr")

var (
	cssLink = regexp.MustCompile(`<link rel="stylesheet" href="(https://cdn\.jsdelivr\.net/[^"]+)">`)
	cdnURL  = regexp.MustCompile(`https://cdn\.jsdelivr\.net/[^"'\s)]+`)
	cssURL  = regexp.MustCompile(`url\(["']?([^)"':]+)["']?\)`) // relative: a font next to its stylesheet
	// jsdelivr's +esm modules import each other by path: from"/npm/…", import"/npm/…", import("/npm/…")
	esImport = regexp.MustCompile(`\b(from|import)(\s*(\()?\s*["'])(/npm/[^"']+)`)
	shikiOne = regexp.MustCompile(`/@shikijs/(langs|themes)@[^/]+/([^/]+)/\+esm$`) // a grammar's or a theme's module
	// where the page's scripts find a file to color: data-path, data-at, and the "p" or "path" of the sheets' JSON
	pathOf = regexp.MustCompile(`(?:data-(?:path|at)=|"(?:p|path)":)"([^"]+)"`)
)

// Roots is the jsdelivr URLs the templates load: where fetch walks from.
func Roots() []string {
	var us []string
	ts, _ := fs.Glob(templates, "templates/*.html")
	for _, n := range ts {
		b, _ := fs.ReadFile(templates, n)
		for _, u := range cdnURL.FindAll(b, -1) {
			us = append(us, string(u))
		}
	}
	return us
}

// Walk visits the jsdelivr URLs roots and what each needs, each once: a stylesheet's fonts next to it, a module's
// imports, of its dynamic ones (import(…)) only the Shiki grammars and themes keep takes, by kind ("langs" or
// "themes") and name. read returns a URL's file; an error skips it and what it needs. fetch and Offline both walk
// with it, so what fetch downloads is what Offline looks for.
func Walk(roots []string, read func(u string) ([]byte, error), keep func(kind, name string) bool) {
	seen := map[string]bool{}
	var visit func(u string)
	visit = func(u string) {
		if seen[u] {
			return
		}
		seen[u] = true
		b, err := read(u)
		if err != nil {
			return
		}
		switch p := strings.TrimPrefix(u, Jsdelivr); path.Ext(p) {
		case ".css":
			for _, m := range cssURL.FindAllSubmatch(b, -1) {
				visit(Jsdelivr + path.Join(path.Dir(p), string(m[1])))
			}
		case ".woff2", ".woff": // a font needs nothing
		default:
			for _, m := range esImport.FindAllSubmatch(b, -1) {
				i := strings.TrimSuffix(Jsdelivr, "/") + string(m[4])
				s := shikiOne.FindStringSubmatch(i)
				if dynamic := len(m[3]) > 0; !dynamic || s != nil && keep(s[1], s[2]) {
					visit(i)
				}
			}
		}
	}
	for _, u := range roots {
		visit(u)
	}
}

// Offline is a page for a CI job's artifact, read where no server is and maybe no network: the stylesheets it loads
// from jsdelivr in <style>, their fonts as data: URLs, and its modules in an import map of data: URLs, with the
// grammars of its files and the syntax themes (review.json's, Tokyo Night as the fallback). The page's scripts keep
// their URLs: the import map answers them. A file the binary doesn't have still loads from the CDN.
func Offline(page []byte, themes ...string) []byte {
	if _, err := fs.Stat(cdn, "npm"); err != nil {
		log.Println("report: the binary has no jsdelivr files (go run ./internal/report/fetch): the CI report loads them from the CDN")
		return page
	}
	page = cssLink.ReplaceAllFunc(page, func(link []byte) []byte {
		u := string(cssLink.FindSubmatch(link)[1])
		css, err := fs.ReadFile(cdn, strings.TrimPrefix(u, Jsdelivr))
		if err != nil {
			return link
		}
		css = cssURL.ReplaceAllFunc(css, func(m []byte) []byte {
			f := path.Join(path.Dir(strings.TrimPrefix(u, Jsdelivr)), string(cssURL.FindSubmatch(m)[1]))
			b, err := fs.ReadFile(cdn, f)
			if err != nil {
				return m
			}
			return []byte("url(data:font/" + strings.TrimPrefix(path.Ext(f), ".") + ";base64," + base64.StdEncoding.EncodeToString(b) + ")")
		})
		return []byte("<style>" + strings.ReplaceAll(string(css), "</style", `<\/style`) + "</style>")
	})
	want := map[string]bool{"themes/tokyo-night": true}
	for _, t := range themes {
		want["themes/"+t] = true
	}
	for _, m := range pathOf.FindAllSubmatch(page, -1) {
		if l := lang(string(m[1])); l != "" {
			want["langs/"+l] = true
		}
	}
	var roots []string
	erd := bytes.Contains(page, []byte(" data-erd>"))
	for _, u := range cdnURL.FindAll(page, -1) {
		// script.html's ELK lays out an ERD only: 1.5 MB a page without one never loads
		if erd || !bytes.Contains(u, []byte("/npm/elkjs@")) {
			roots = append(roots, string(u))
		}
	}
	mods := map[string]string{} // URL -> data: URL
	Walk(roots, func(u string) ([]byte, error) {
		b, err := fs.ReadFile(cdn, strings.TrimPrefix(u, Jsdelivr))
		if err == nil {
			// absolute, so the import map has them: a data: URL is no base for "/npm/…"
			js := esImport.ReplaceAll(b, []byte("$1${2}"+strings.TrimSuffix(Jsdelivr, "/")+"$4"))
			mods[u] = "data:text/javascript;base64," + base64.StdEncoding.EncodeToString(js)
		}
		return b, err
	}, func(kind, name string) bool { return want[kind+"/"+name] })
	m, _ := json.Marshal(map[string]map[string]string{"imports": mods}) // escapes <: no </script> inside
	// the server's CSP for its pages, with data: modules and no fetch
	head := `<meta http-equiv="Content-Security-Policy" content="default-src 'none'; script-src 'unsafe-inline' data: https://cdn.jsdelivr.net; ` +
		`style-src 'unsafe-inline' https://cdn.jsdelivr.net; img-src data:; font-src data: https://cdn.jsdelivr.net; base-uri 'none'; form-action 'none'">` +
		"\n<script type=\"importmap\">" + string(m) + "</script>"
	return bytes.Replace(page, []byte("<head>"), []byte("<head>\n"+head), 1)
}
