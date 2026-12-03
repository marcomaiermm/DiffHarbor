// Command fetch downloads what the report page loads from jsdelivr into internal/report/cdn/jsdelivr, by its path
// there: what the templates load and what that needs (report.Walk), Shiki's grammars of report.Langs and all its
// themes. The image's build runs it before go build embeds them; report.Offline inlines them into a CI job's report.
//
//	go run ./internal/report/fetch [internal/report]
package main

import (
	"diffharbor/internal/report"
	"fmt"
	"io"
	"io/fs"
	"log"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

func main() {
	dir := "internal/report"
	if len(os.Args) > 1 {
		dir = os.Args[1]
	}
	out := filepath.Join(dir, "cdn", "jsdelivr")
	if err := os.RemoveAll(out); err != nil { // an old version's files would ship too
		log.Fatal(err)
	}
	n, size := 0, 0
	save := func(u string) ([]byte, error) {
		p := strings.TrimPrefix(u, report.Jsdelivr)
		if !fs.ValidPath(p) {
			log.Fatalf("%s: not a path to keep", u)
		}
		b, err := get(u)
		if err != nil {
			log.Fatal(err)
		}
		f := filepath.Join(out, filepath.FromSlash(p))
		if err := os.MkdirAll(filepath.Dir(f), 0o755); err != nil {
			log.Fatal(err)
		}
		if err := os.WriteFile(f, b, 0o644); err != nil {
			log.Fatal(err)
		}
		n, size = n+1, size+len(b)
		return b, nil
	}
	// the grammars the page colors with, every theme review.json may pick
	langs := slices.Collect(maps.Values(report.Langs))
	report.Walk(report.Roots(), save, func(kind, name string) bool { return kind == "themes" || slices.Contains(langs, name) })
	fmt.Printf("%d files, %.1f MB in %s\n", n, float64(size)/1e6, out)
}

var client = &http.Client{Timeout: time.Minute}

func get(u string) ([]byte, error) {
	res, err := client.Get(u)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("%s: %s", u, res.Status)
	}
	return io.ReadAll(res.Body)
}
