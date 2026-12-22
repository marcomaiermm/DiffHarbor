// Command shadcn writes shadcn.css: the Tailwind classes of the official shadcn/ui components the page uses, a
// utility per part (cn-tabs-list) and per variant (cn-tabs-list-variant-line). Only the ones the templates or ui.css
// name reach the page. shadcn's own CLI copies them into React projects only. The registry has no versions: the
// committed file is the one the page uses, git diff shows what an update changes.
//
//	go run ./internal/report/shadcn [internal/report]
package main

import (
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"
)

// style is shadcn's: the base whose components have our web components' states, and the look, nova the dense one.
const style = "ui-sdk-nova"

var components = []string{
	"accordion", "badge", "button", "button-group", "card", "checkbox", "command", "context-menu", "dialog",
	"dropdown-menu", "empty", "hover-card", "input", "input-group", "kbd", "separator", "sheet", "table", "tabs", "toggle",
	"toggle-group",
}

func main() {
	dir := "internal/report"
	if len(os.Args) > 1 {
		dir = os.Args[1]
	}
	var b strings.Builder
	fmt.Fprintf(&b, "/* Written by go run ./internal/report/shadcn, don't edit: shadcn/ui's classes, style %s. MIT, see shadcn/LICENSE. */\n", style)
	for _, c := range components {
		src, err := get("https://ui.shadcn.com/r/styles/" + style + "/" + c + ".json")
		if err != nil {
			log.Fatal(err)
		}
		us := utilities(src)
		if len(us) == 0 {
			log.Fatalf("%s: no classes found, shadcn writes its components another way now", c)
		}
		b.WriteString(strings.Join(us, "\n") + "\n")
	}
	if err := os.WriteFile(filepath.Join(dir, "shadcn.css"), []byte(b.String()), 0o644); err != nil {
		log.Fatal(err)
	}
}

// get is the source of a registry item's component.
func get(u string) (string, error) {
	res, err := (&http.Client{Timeout: time.Minute}).Get(u)
	if err != nil {
		return "", err
	}
	defer res.Body.Close()
	var item struct{ Files []struct{ Content string } }
	if err := json.NewDecoder(res.Body).Decode(&item); err != nil {
		return "", fmt.Errorf("%s: %s, %w", u, res.Status, err)
	}
	if res.StatusCode != http.StatusOK || len(item.Files) == 0 {
		return "", fmt.Errorf("%s: %s, no files", u, res.Status)
	}
	return item.Files[0].Content, nil
}

var (
	part     = regexp.MustCompile(`(?ms)^function (\w+)\(.*?^}$`)
	classes  = regexp.MustCompile(`(?s)className=\{cn\((.*?)\bclassName\s*\)`)
	variants = regexp.MustCompile(`(?ms)^const (\w+)Variants = cva\(\s*"([^"]*)"(.*?)^\)`)
	variant  = regexp.MustCompile(`(?ms)^ {6}(\w+): \{(.*?)^ {6}\}`)
	value    = regexp.MustCompile(`(?m)^ {8}"?([\w-]+)"?:\s*"([^"]*)"`)
	quoted   = regexp.MustCompile(`"([^"]*)"`)
	hump     = regexp.MustCompile(`([a-z])([A-Z])`)

	// inert are the classes @apply can't take: marks for shadcn's CLI (cn-*) and for a part's children (group/tabs:
	// it goes in the markup), and what comes from tw-animate-css and shadcn's own stylesheet, which the page lacks.
	inert = regexp.MustCompile(`^(cn-|group/|peer(/|$))|(^|:)(animate-(in|out)$|(fade|zoom|slide)-(in|out)|fill-mode-|no-scrollbar$)`)
)

// utilities is a component's classes as Tailwind utilities: of each part what it passes to cn(), of a cva() its base
// and each variant's value.
func utilities(src string) []string {
	var out []string
	add := func(name, cs string) {
		cs = strings.Join(slices.DeleteFunc(strings.Fields(cs), inert.MatchString), " ")
		if cs != "" {
			out = append(out, fmt.Sprintf("@utility cn-%s { @apply %s; }", strings.ToLower(hump.ReplaceAllString(name, "$1-$2")), cs))
		}
	}
	for _, m := range variants.FindAllStringSubmatch(src, -1) {
		add(m[1], m[2])
		for _, v := range variant.FindAllStringSubmatch(m[3], -1) {
			for _, o := range value.FindAllStringSubmatch(v[2], -1) {
				add(m[1]+"-"+v[1]+"-"+o[1], o[2])
			}
		}
	}
	for _, m := range part.FindAllStringSubmatch(src, -1) {
		if c := classes.FindStringSubmatch(m[0]); c != nil {
			var cs []string
			for _, q := range quoted.FindAllStringSubmatch(c[1], -1) {
				cs = append(cs, q[1])
			}
			add(m[1], strings.Join(cs, " "))
		}
	}
	return out
}
