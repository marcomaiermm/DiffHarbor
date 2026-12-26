package tui

import (
	"context"
	"diffharbor/internal/review"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
)

func key(s string) tea.KeyPressMsg {
	codes := map[string]rune{"enter": tea.KeyEnter, "esc": tea.KeyEscape, "tab": tea.KeyTab, "backspace": tea.KeyBackspace}
	if c, ok := codes[s]; ok {
		return tea.KeyPressMsg{Code: c}
	}
	if len(s) > 5 && s[:5] == "ctrl+" {
		return tea.KeyPressMsg{Code: rune(s[5]), Mod: tea.ModCtrl}
	}
	return tea.KeyPressMsg{Code: rune(s[0]), Text: s}
}

const goFile = "package a\n\nfunc a() {\n\tone()\n\ttwo()\n}\n\nfunc b() {\n\tthree()\n}\n"

// start is the TUI on a review of a checkout with a few files; saved counts what it keeps.
func start(t *testing.T) (m *model, saved *int) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("HOME", t.TempDir()) // macOS's config dir
	dir := t.TempDir()
	for _, f := range []string{"a.go", "b.go", "sub/c.go"} {
		if err := os.MkdirAll(filepath.Join(dir, "sub"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, f), []byte(goFile), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	f := func(path, sev, title string, line int, old, fix string) Finding {
		return Finding{Comment: review.Comment{Path: path, Severity: sev, Title: title, Line: line, Existing: old, Fix: fix, Body: "Why.\n\n_Verified:_ yes.\n\n```go\nx := 1\n```"}, State: Open}
	}
	later := f("z.go", "minor", "Another time", 1, "", "")
	later.FollowUp = true
	gone := f("a.go", "major", "Long gone", 1, "", "")
	gone.Old, gone.State = true, Done
	r := &Review{Branch: "feat", Scope: "branch", Against: "main", Time: time.Now(), Summary: "Does `x`.", Stats: "model\ntable", Files: 3, Findings: []Finding{
		gone, // 0: not shown
		f("a.go", "major", "Two is wrong", 5, "two()", "zwei()\nzwei()"),
		f("a.go", "minor", "Three is wrong", 9, "\tthree()", "\tdrei()"),
		f("b.go", "minor", "Purge", 4, "nowhere()", "x()"),
		f("sub/c.go", "nit", "Name", 3, "", ""),
		later,
	}}
	saved = new(int)
	m = newModel(context.Background(), Host{
		Dir: dir, Branch: "feat", Against: "main",
		Save:   func(*Review) error { *saved++; return nil },
		Last:   func() (*Review, error) { return r, nil },
		Status: func(context.Context) Status { return Status{} },
		Self:   func(ctx context.Context, _ ...string) *exec.Cmd { return exec.CommandContext(ctx, "true") },
	})
	m.open(r)
	m.Update(tea.WindowSizeMsg{Width: 140, Height: 40})
	return m, saved
}

func (m *model) keys(ks ...string) {
	for _, k := range ks {
		m.Update(key(k))
		m.View()
	}
}

func TestDefaultsDontClash(t *testing.T) {
	c := config{Keys: map[string][]string{}}
	for _, a := range actions {
		for _, k := range a.def {
			if err := usable(k); err != nil {
				t.Error(a.name, err)
			}
			if o := c.owner(k, a.name); o != "" {
				t.Errorf("%s is on %s and %s", k, a.name, o)
			}
		}
	}
}

func TestVimMoves(t *testing.T) {
	m, _ := start(t)
	for _, x := range []struct {
		keys []string
		want int
	}{
		{[]string{"j"}, 1},
		{[]string{"3", "j"}, 4},
		{[]string{"2", "k"}, 2},
		{[]string{"G"}, 5},
		{[]string{"g", "g"}, -1},
		{[]string{"4", "G"}, 4},
		{[]string{"{"}, 3},
		{[]string{"{"}, 1},
		{[]string{"}"}, 3},
		{[]string{"g", "esc", "j"}, 4},
	} {
		if m.keys(x.keys...); m.sel() != x.want {
			t.Errorf("%v: finding %d, want %d", x.keys, m.sel(), x.want)
		}
	}
}

// A fix goes in with the file's indentation, moves what is below it, and comes back out exactly. One whose code is
// gone or that leads out of the checkout writes nothing.
func TestApplyUndo(t *testing.T) {
	m, saved := start(t)
	f := filepath.Join(m.host.Dir, "a.go")
	read := func() string {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	m.keys("1", "G", "a")
	if want := strings.Replace(goFile, "\ttwo()", "\tzwei()\n\tzwei()", 1); read() != want || m.finding(1).State != Applied || *saved != 1 {
		t.Fatalf("%q %s", read(), m.note)
	}
	if m.line(2) != 10 {
		t.Fatal("the finding below is at", m.line(2))
	}
	if m.keys("d"); m.finding(1).State != Applied {
		t.Fatal("d on an applied fix loses it")
	}
	m.keys("j", "a", "k", "u")
	if want := strings.Replace(goFile, "three()", "drei()", 1); read() != want || m.finding(1).State != Open {
		t.Fatalf("%q %s", read(), m.note)
	}
	if m.keys("j", "u"); read() != goFile {
		t.Fatalf("%q %s", read(), m.note)
	}
	if m.keys("j", "a"); !m.bad || m.finding(3).State != Open {
		t.Fatal("a fix without its code was applied")
	}
	m.finding(1).Path = "../a.go"
	if m.keys("1", "G", "a"); !m.bad || m.finding(1).State != Open {
		t.Fatal("a path out of the checkout was written")
	}
}

// Undo takes back the fix where it was written, not the same code next to it. The file keeps its mode, and what an
// agent gets names the line of now.
func TestUndoInPlace(t *testing.T) {
	m, _ := start(t)
	f := filepath.Join(m.host.Dir, "a.go")
	if err := os.WriteFile(f, []byte("package a\n\nfunc a() {\n\tone()\n\ttwo()\n\tzwei()\n}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(f, 0o755); err != nil {
		t.Fatal(err)
	}
	m.finding(1).Fix = "zwei()"
	m.keys("1", "G", "a")
	if fi, err := os.Stat(f); err != nil || fi.Mode().Perm() != 0o755 || m.finding(1).State != Applied {
		t.Fatal(fi, err, m.note)
	}
	byHand := "package a\n\nfunc a() {\n\tone()\n\tdrei()\n\tzwei()\n}\n"
	if err := os.WriteFile(f, []byte(byHand), 0o600); err != nil {
		t.Fatal(err)
	}
	m.keys("u")
	if b, _ := os.ReadFile(f); string(b) != byHand || m.finding(1).State != Open {
		t.Fatalf("%q %s", b, m.note)
	}
	if es, _ := filepath.Glob(f + ".*"); es != nil {
		t.Fatal(es)
	}
	m.finding(1).State, m.finding(1).Existing, m.finding(1).Fix = Applied, "two()", "zwei()\nzwei()"
	if p := m.prompt(2); !strings.Contains(p, "line 10") {
		t.Fatal(p)
	}
}

// The fix goes where the card showed it or nowhere, also when the same code stands close by.
func TestApplyAsDrawn(t *testing.T) {
	m, _ := start(t)
	f := filepath.Join(m.host.Dir, "a.go")
	write := func(s string) {
		t.Helper()
		if err := os.WriteFile(f, []byte(s), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write("package a\n\nfunc a() {\n\tone()\n\ttwo()\n\n\ttwo()\n}\n")
	m.keys("1", "G")
	m.card(m.sel(), 80)
	edited := "package a\n\nfunc a() {\n\tone()\n\tdrei()\n\n\ttwo()\n}\n"
	write(edited)
	m.keys("a")
	if b, _ := os.ReadFile(f); string(b) != edited || m.finding(1).State != Open {
		t.Fatalf("%q %s", b, m.note)
	}
	m.card(m.sel(), 80)
	m.keys("a")
	if m.finding(1).State != Applied {
		t.Fatal("not applied after it was drawn again: ", m.note)
	}
}

// A fix moves what stands below the place it was written to, not below its finding, and moves with the fixes above it.
func TestShift(t *testing.T) {
	m, _ := start(t)
	at := func(line int, was, is string) Finding {
		return Finding{Comment: review.Comment{Path: "a.go", Line: line, Existing: was, Fix: is}, State: Open}
	}
	m.r.Findings = []Finding{at(3, "five", "FIVE\nFIVE"), at(4, "four", "FOUR"), at(1, "one", "ONE\nONE")}
	f := filepath.Join(m.host.Dir, "a.go")
	const src = "one\ntwo\nthree\nfour\nfive\n"
	if err := os.WriteFile(f, []byte(src), 0o600); err != nil {
		t.Fatal(err)
	}
	m.build()
	do := func(i int, act func()) {
		t.Helper()
		m.cur = slices.IndexFunc(m.rows, func(r row) bool { return r.idx == i })
		act()
	}
	do(0, m.apply)
	if m.finding(0).Off != 2 || m.line(1) != 4 {
		t.Fatal(m.finding(0).Off, m.line(1), m.note)
	}
	do(2, m.apply)
	if m.fixAt(0) != 6 || m.line(1) != 5 {
		t.Fatal(m.fixAt(0), m.line(1))
	}
	do(1, m.apply)
	do(0, m.undo)
	do(2, m.undo)
	do(1, m.undo)
	if b, _ := os.ReadFile(f); string(b) != src {
		t.Fatalf("%q", b)
	}
}

// On a narrow terminal the list hides the card: the first key shows the fix, the next one writes it.
func TestApplyNarrow(t *testing.T) {
	m, _ := start(t)
	m.w = 80
	m.keys("1", "G", "a")
	if m.finding(1).State != Open || !m.inText {
		t.Fatal(m.finding(1).State, m.inText)
	}
	m.keys("a")
	if m.finding(1).State != Applied {
		t.Fatal(m.note)
	}
}

// A line added between a finding and its fix moves the fix alone: undo still finds it after the next review.
func TestFollowApplied(t *testing.T) {
	f := Finding{State: Applied, Off: 2}
	f.Path, f.Line = "a.go", 10
	last := &Review{Findings: []Finding{f}}
	at := last.Earlier().Findings[0].Comment.Line
	if at != 12 {
		t.Fatal(at)
	}
	r := &Review{}
	r.Follow(last, review.Carry{Moved: map[int]review.Place{0: {Path: "a.go", Line: at + 1}}})
	if g := r.Findings[0]; g.Line+g.Off != 13 {
		t.Fatalf("%+v", g)
	}
}

// A fix above the first line shows in the card.
func TestCardTop(t *testing.T) {
	m, _ := start(t)
	f := m.finding(1)
	f.Line, f.Existing, f.Fix = 1, "package a", "// License\npackage a"
	if out, fits := m.card(1, 80); !fits || !strings.Contains(ansi.Strip(strings.Join(out, "\n")), "+ // License") {
		t.Fatal(ansi.Strip(strings.Join(out, "\n")))
	}
}

func TestApplyCRLF(t *testing.T) {
	m, _ := start(t)
	f := filepath.Join(m.host.Dir, "a.go")
	crlf := strings.ReplaceAll(goFile, "\n", "\r\n")
	if err := os.WriteFile(f, []byte(crlf), 0o600); err != nil {
		t.Fatal(err)
	}
	m.keys("1", "G", "a")
	b, _ := os.ReadFile(f)
	if string(b) != strings.Replace(crlf, "\ttwo()", "\tzwei()\r\n\tzwei()", 1) {
		t.Fatalf("%q %s", b, m.note)
	}
	m.keys("u")
	if b, _ := os.ReadFile(f); string(b) != crlf {
		t.Fatalf("%q", b)
	}
}

// A review shows its steps and opens at its end; one that was stopped says nothing more, and only one runs at a time.
func TestReview(t *testing.T) {
	m, _ := start(t)
	msgs := make(chan tea.Msg, 20)
	m.send = func(x tea.Msg) { msgs <- x }
	var scopes []string
	m.host.Review = func(ctx context.Context, scope string, full bool, step func(string), files func([]File)) (*Review, bool, error) {
		scopes = append(scopes, fmt.Sprint(scope, full))
		files([]File{{"a.go", 1, 2}})
		step("checkout\x1b[2J")
		if len(scopes) == 1 {
			<-ctx.Done()
			return nil, false, ctx.Err()
		}
		return &Review{Branch: "feat", Findings: []Finding{{Comment: review.Comment{Path: "a.go", Title: "New"}, State: Open}}}, false, nil
	}
	m.keys("R")
	m.Update(<-msgs)
	m.Update(<-msgs)
	if m.at != live || len(m.files) != 1 || len(m.steps) != 1 || m.steps[0].text != "checkout[2J" {
		t.Fatal(m.at, m.files, m.steps)
	}
	m.keys("q")
	m.keys(append([]string{":"}, append(chars("review uncommitted full"), "enter")...)...)
	for range 4 { // the stopped one's end, then the new one's messages
		m.Update(<-msgs)
	}
	m.work.Wait()
	if m.at != results || m.finding(0).Title != "New" || !slices.Equal(scopes, []string{"branchfalse", "uncommittedtrue"}) || m.err != nil {
		t.Fatal(m.at, scopes, m.err)
	}
}

// A model's text can't reach the terminal's controls.
func TestNoEscapes(t *testing.T) {
	m, _ := start(t)
	f := m.finding(1)
	f.Title, f.Body, f.Path, m.r.Summary = "a\x1b]0;x\ab", "c\x1b[2Jd\u202e", "e\x1b[2J.go", "s\x1b[2J"
	m.build()
	for _, k := range []string{"g", "j", "?", "?"} {
		m.keys(k)
		if v := m.View().Content; strings.Contains(v, "\x1b[2J") || strings.Contains(v, "\x1b]") || strings.Contains(v, "\u202e") {
			t.Fatal("an escape sequence got through")
		}
	}
}

func TestRebind(t *testing.T) {
	m, _ := start(t)
	m.keys("?")
	m.keyCur = slices.IndexFunc(actions, func(a action) bool { return a.name == "skip" })
	m.keys("enter", "d", "d", "enter", "h") // dd takes d from done
	if got, _ := loadConfig(); got.of("skip")[0] != "d d" || len(got.of("done")) != 0 {
		t.Fatalf("saved %v", got.Keys)
	}
	if m.keys("j", "d", "d"); m.finding(1).State != Skipped {
		t.Fatal("dd does not skip")
	}
	m.keys(append([]string{":"}, append(chars("map done zz"), "enter")...)...)
	if m.cfg.of("done")[0] != "z z" {
		t.Fatal(m.note)
	}
	m.keys(append([]string{":"}, append(chars("map up 4"), "enter")...)...)
	if m.cfg.of("up")[0] != "k" || !m.bad {
		t.Fatal("a digit was bound")
	}
	m.keys(append([]string{":"}, append(chars("map skip esc"), "enter")...)...)
	if m.cfg.of("skip")[0] != "d d" || m.cfg.of("edit")[0] != "e" || !m.bad {
		t.Fatal("esc was bound, as keys or as letters")
	}
}

func chars(s string) (out []string) {
	for _, r := range s {
		if r == ' ' {
			out = append(out, " ")
		} else {
			out = append(out, string(r))
		}
	}
	return out
}

func TestBrokenConfig(t *testing.T) {
	start(t)
	file, err := configFile()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
		t.Fatal(err)
	}
	for _, s := range []string{`{`, `{"keys":{"nope":["x"]}}`, `{"keys":{"up":["j"]}}`, `{"keys":{"up":["esc"]}}`, `{"keys":{"up":[" "]}}`, `{"keys":{"up":["banana"]}}`, `{"keys":{"top":["g","g g"]}}`, `{"icons":"x"}`} {
		if err := os.WriteFile(file, []byte(s), 0o600); err != nil {
			t.Fatal(err)
		}
		if c, err := loadConfig(); err == nil || c.of("up")[0] != "k" {
			t.Errorf("%s: %v", s, err)
		}
		if err := (config{}).save(); err == nil {
			t.Errorf("%s: overwritten", s)
		}
	}
	t.Setenv("XDG_CONFIG_HOME", "")
	t.Setenv("HOME", "")
	if _, err := loadConfig(); err == nil || (config{}).save() == nil {
		t.Error("without a config dir, ui.json is in the working directory")
	}
}

func TestCommands(t *testing.T) {
	m, _ := start(t)
	m.keys(":", "q", "enter")
	if m.at != home {
		t.Fatal(":q does not close the review")
	}
	m.keys(":", "q")
	if _, cmd := m.Update(key("enter")); cmd == nil {
		t.Fatal(":q does not quit on the start page")
	}
	m.keys(":", "l", "a", "s", "t", "enter", "/", "p", "u", "r", "g", "e", "enter")
	if m.at != results || m.sel() != 3 {
		t.Fatal(m.at, m.sel(), m.note)
	}
	for range 5 { // d goes on to the next open one, out of scope or not, the last to the overview
		m.keys("d")
	}
	if n, all := m.handled(); n != all || !m.clear() {
		t.Fatal(n, all, m.sel())
	}
}

// Every page fits its screen, at any size.
func TestSizes(t *testing.T) {
	m, _ := start(t)
	for _, w := range []int{40, 60, 80, 99, 100, 120, 157, 240} {
		for _, h := range []int{12, 24, 40, 70} {
			m.Update(tea.WindowSizeMsg{Width: w, Height: h})
			for _, at := range []screen{home, live, results, keysPage, outPage} {
				for _, i := range []int{0, 2, len(m.rows) - 1} {
					m.at, m.cur, m.asking = at, i, ""
					m.clamp()
					m.View()
					m.ask(":")
					m.View()
				}
			}
		}
	}
}

// However many steps a large change takes, the one that runs is on the screen.
func TestManySteps(t *testing.T) {
	m, _ := start(t)
	m.at, m.steps = live, nil
	for i := range 20 {
		m.steps = append(m.steps, step{text: fmt.Sprintf("step %d.", i), took: time.Second})
	}
	for _, h := range []int{12, 24, 50} {
		m.w, m.h = 100, h
		ls := m.liveView()
		if out := strings.Join(ls[:min(h-1, len(ls))], "\n"); !strings.Contains(out, "step 19.") {
			t.Errorf("height %d:\n%s", h, out)
		}
	}
}

// What can't be kept isn't shown as decided, and the file is as before.
func TestSaveFails(t *testing.T) {
	m, _ := start(t)
	save := m.host.Save
	m.host.Save = func(*Review) error { return errors.New("disk\nfull") }
	f := filepath.Join(m.host.Dir, "a.go")
	m.keys("1", "G", "a")
	b, _ := os.ReadFile(f)
	if x := m.finding(1); string(b) != goFile || x.State != Open || x.Existing != "two()" || x.Fix != "zwei()\nzwei()" || strings.Contains(m.note, "\n") || !m.bad {
		t.Fatalf("%q %+v %q", b, x, m.note)
	}
	if m.keys("d"); m.finding(1).State != Open || m.sel() != 1 {
		t.Fatal("done, but not saved")
	}
	m.host.Save = save
	m.keys("a")
	m.host.Save = func(*Review) error { return errors.New("disk full") }
	applied, _ := os.ReadFile(f)
	m.keys("u")
	if b, _ := os.ReadFile(f); string(b) != string(applied) || string(b) == goFile || m.finding(1).State != Applied {
		t.Fatalf("%q", b)
	}
	m.host.Save = save
	if err := os.WriteFile(f, []byte("package a\n"), 0o600); err != nil { // the fix went by hand
		t.Fatal(err)
	}
	m.keys("u")
	if b, _ := os.ReadFile(f); string(b) != "package a\n" || m.finding(1).State != Open || m.bad {
		t.Fatalf("%q %s", b, m.note)
	}
}

func TestViews(t *testing.T) {
	m, _ := start(t)
	m.query = "NEEDLE"
	if s := ansi.Strip(m.mark("İİ a needle", ink(m.t.fg))); s != "İİ a needle" {
		t.Errorf("mark %q", s)
	}
	m.query = ""
	m.r.Findings, m.r.Failed = nil, []string{"a.go"}
	m.build()
	if s := strings.Join(m.overview(80), "\n"); strings.Contains(s, "Harbor clear") {
		t.Error("clear, but nothing was reviewed")
	}
	m.at = home
	m.Update(tea.WindowSizeMsg{Width: 60, Height: 12})
	if s := m.View().Content; !strings.Contains(s, "Quit") {
		t.Errorf("the smallest start page lacks an entry:\n%s", ansi.Strip(s))
	}
	for s, want := range map[string]bool{"func a() {": true, "default:": false, "typeof x": false, "class A:": true, "# a comment": false} {
		if scopeOf("a.py").MatchString(s) != want {
			t.Errorf("scope %q", s)
		}
	}
	t.Setenv("VISUAL", " ")
	t.Setenv("EDITOR", "")
	m, _ = start(t)
	m.keys("1", "G")
	if m.edit() == nil {
		t.Error("no editor")
	}
	m.at, m.scope = live, "uncommitted"
	if m.done(doneMsg{}); m.at != home || !strings.Contains(m.note, "no uncommitted changes") {
		t.Error(m.note)
	}
}

// Whether a review is incremental is on its screen, while it runs and after.
func TestMode(t *testing.T) {
	m, _ := start(t)
	m.at, m.running = live, true
	for text, want := range map[string]string{
		"checkout": "", review.StepAll: "FULL", fmt.Sprintf(review.StepChanged, 25, 48): "INCREMENTAL",
	} {
		m.reads = ""
		m.Update(stepMsg{m.run, text})
		out := ansi.Strip(strings.Join(m.liveView(), "\n"))
		if got := strings.Contains(out, "INCREMENTAL") || strings.Contains(out, "FULL"); got != (want != "") || !strings.Contains(out, want) {
			t.Errorf("%s:\n%s", text, out)
		}
	}
	m.at, m.r.Read, m.r.Incremental = results, 25, true
	if s := ansi.Strip(m.View().Content); !strings.Contains(s, "INCREMENTAL") {
		t.Error(s)
	}
}
