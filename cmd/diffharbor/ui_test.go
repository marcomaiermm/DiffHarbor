package main

import (
	"bytes"
	"diffharbor/internal/review"
	"errors"
	"strings"
	"testing"
	"time"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
)

// The terminal's text says what the plain one says, within the width; a fix stays unwrapped.
func TestShowPretty(t *testing.T) {
	var b bytes.Buffer
	if err := showPretty(&b, result, 0, 40); err != nil {
		t.Fatal(err)
	}
	out := ansi.Strip(b.String())
	for _, want := range []string{"Adds a cache.", "a.go\n", "● critical  :12", "│ Nil map", "│ + m := map[string]int{}", "Old race", "c.go", "4 finding(s)  1 critical · 1 major · 1 minor · 1 nit"} {
		if !strings.Contains(out, want) {
			t.Errorf("no %q in\n%s", want, out)
		}
	}
	if strings.Index(out, "a.go") > strings.Index(out, "b.go") {
		t.Error("the file with the worst finding isn't first")
	}
}

func TestMarkdown(t *testing.T) {
	for in, want := range map[string]string{
		"a `b*c` and **d**\nlonger line": "a b*c and d\nlonger line",
		"2 ** 3 ** 4 `open":              "2 ** 3 ** 4 `open",
		"":                               "",
	} {
		if got := ansi.Strip(markdown(lipgloss.NewStyle(), in)); got != want {
			t.Errorf("%q: %q, want %q", in, got, want)
		}
	}
}

func TestSteps(t *testing.T) {
	var m steps
	for _, msg := range []any{stepMsg("one"), stepMsg("two"), doneMsg{errors.New("x")}} {
		next, _ := m.Update(msg)
		m = next.(steps) //nolint:forcetypeassert // its own Update
	}
	if out := ansi.Strip(m.View().Content); !strings.Contains(out, "✓ one") || !strings.Contains(out, "✗ two") {
		t.Fatal(out)
	}
	if got := clock(187 * time.Second); got != "3m 07s" {
		t.Fatal(got)
	}
}

func TestServerURL(t *testing.T) {
	if u, err := serverURL(" https://a.example/ "); err != nil || u != "https://a.example" {
		t.Fatal(u, err)
	}
	for _, bad := range []string{"", "a.example", "ftp://a.example", "http://"} {
		if _, err := serverURL(bad); err == nil {
			t.Errorf("took %q", bad)
		}
	}
}

// The model read untrusted code: what it repeats must not drive the terminal. A fix keeps its tabs.
func TestShowClean(t *testing.T) {
	r := review.Result{Summary: "s\x1b[2J", Comments: []review.Comment{{Path: "a\x1b]0;x\a.go", Severity: "major\x1b[2J", Title: "t\x1b[2J", Body: "b\x9b2J", Fix: "\tif x {\x1b[2J\n\t}"}}}
	var pretty, plain bytes.Buffer
	if err := errors.Join(showPretty(&pretty, r, 0, 80), show(&plain, r, 0, false, "text")); err != nil {
		t.Fatal(err)
	}
	for _, out := range []string{pretty.String(), plain.String()} {
		if strings.Contains(out, "\x1b[2J") || strings.Contains(out, "\x1b]") || strings.Contains(out, "\u009b") || !strings.Contains(out, "\tif x {") {
			t.Fatalf("%q", out)
		}
	}
}
