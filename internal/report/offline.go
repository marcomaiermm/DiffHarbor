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

// Langs is Shiki's language for a file's extension or its whole name, lowercase and without a leading dot: the syntax
// colors the page has (syntax.html's lang), the grammars a CI report carries.
var Langs = map[string]string{
	"go": "go", "ts": "typescript", "mts": "typescript", "cts": "typescript", "tsx": "tsx", "js": "javascript", "jsx": "jsx",
	"mjs": "javascript", "cjs": "javascript", "json": "json", "jsonc": "jsonc", "json5": "json5", "yml": "yaml", "yaml": "yaml",
	"md": "markdown", "markdown": "markdown", "mdx": "mdx", "sql": "sql", "prisma": "prisma", "graphql": "graphql", "gql": "graphql",
	"proto": "proto", "xml": "xml", "svg": "xml", "csproj": "xml", "toml": "toml", "ini": "ini", "cfg": "ini", "properties": "ini",
	"editorconfig": "ini", "env": "dotenv", "nginx.conf": "nginx",
	"html": "html", "htm": "html", "css": "css", "scss": "scss", "sass": "sass", "less": "less", "vue": "vue", "svelte": "svelte",
	"astro": "astro", "erb": "erb", "blade.php": "blade", "twig": "twig", "hbs": "handlebars", "handlebars": "handlebars",
	"cshtml": "razor", "razor": "razor",
	"sh": "shellscript", "bash": "shellscript", "zsh": "shellscript", "fish": "fish", "ps1": "powershell", "psm1": "powershell",
	"psd1": "powershell", "bat": "bat", "cmd": "bat", "dockerfile": "dockerfile", "containerfile": "dockerfile", "makefile": "make",
	"gnumakefile": "make", "mk": "make", "cmake": "cmake", "cmakelists.txt": "cmake", "tf": "hcl", "tfvars": "hcl", "hcl": "hcl",
	"bicep": "bicep", "nix": "nix", "groovy": "groovy", "gradle": "groovy", "jenkinsfile": "groovy",
	"py": "python", "pyi": "python", "rb": "ruby", "rake": "ruby", "gemspec": "ruby", "gemfile": "ruby", "rakefile": "ruby",
	"php": "php", "lua": "lua", "pl": "perl", "pm": "perl", "r": "r", "jl": "julia",
	"rs": "rust", "c": "c", "h": "c", "cpp": "cpp", "cc": "cpp", "cxx": "cpp", "hpp": "cpp", "hh": "cpp", "hxx": "cpp", "zig": "zig",
	"java": "java", "kt": "kotlin", "kts": "kotlin", "scala": "scala", "sc": "scala", "clj": "clojure", "cljs": "clojure",
	"cljc": "clojure", "edn": "clojure", "cs": "csharp", "fs": "fsharp", "fsx": "fsharp", "fsi": "fsharp", "vb": "vb",
	"swift": "swift", "m": "objective-c", "dart": "dart", "ex": "elixir", "exs": "elixir", "erl": "erlang",
	"hrl": "erlang", "gleam": "gleam", "hs": "haskell", "ml": "ocaml", "mli": "ocaml", "sol": "solidity", "gd": "gdscript",
	"glsl": "glsl", "vert": "glsl", "frag": "glsl", "wgsl": "wgsl",
}

// lang is syntax.html's lang: Shiki's language for the file p, "" for none. The longest ending counts, x.blade.php
// before .php; a Dockerfile's and an .env's may be anything.
func lang(p string) string {
	name := strings.TrimPrefix(strings.ToLower(path.Base(p)), ".")
	for end, more := name, true; more; _, end, more = strings.Cut(end, ".") {
		if l, ok := Langs[end]; ok {
			return l
		}
	}
	if first, _, _ := strings.Cut(name, "."); first == "dockerfile" || first == "env" {
		return Langs[first]
	}
	return ""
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
	// jsdelivr's modules import each other by path, its +esm ones from the root, a package's own files next to them:
	// from"/npm/…", import"./…", import("/npm/…")
	esImport = regexp.MustCompile(`\b(from|import)(\s*(\()?\s*["'])((?:/npm|\.\.?)/[^"']+)`)
	shikiOne = regexp.MustCompile(`/@shikijs/(langs|themes)@[^/]+/([^/]+)/\+esm$`) // a grammar's or a theme's module
	// where the page's scripts find a file to color: data-path, data-at, and the "p" or "path" of the sheets' JSON
	pathOf = regexp.MustCompile(`(?:data-(?:path|at)=|"(?:p|path)":)"([^"]+)"`)
)

// absImport is the URL of what the module u imports as i: "/npm/…", or "./…" next to it.
func absImport(u, i string) string {
	if !strings.HasPrefix(i, "/") {
		i = path.Join("/", path.Dir(strings.TrimPrefix(u, Jsdelivr)), i)
	}
	return Jsdelivr + i[1:]
}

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
				i := absImport(u, string(m[4]))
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
			// absolute, so the import map has them: a data: URL is no base for "/npm/…" or "./…"
			js := esImport.ReplaceAllFunc(b, func(m []byte) []byte {
				i := string(esImport.FindSubmatch(m)[4]) // the match's end
				return []byte(strings.TrimSuffix(string(m), i) + absImport(u, i))
			})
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
