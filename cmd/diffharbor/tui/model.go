package tui

import (
	"cmp"
	"context"
	"diffharbor/internal/forge"
	"diffharbor/internal/review"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"charm.land/bubbles/v2/textinput"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
)

// Host is what the CLI does for the screens.
type Host struct {
	Dir     string // the checkout, "" outside of one
	Branch  string
	Against string // what the branch is reviewed against
	// Review reviews scope, everything again with full, and reports its steps and the changed files. A nil review:
	// nothing to review. same: nothing changed since the last one, which it returns.
	Review func(ctx context.Context, scope string, full bool, step func(string), files func([]File)) (r *Review, same bool, err error)
	Last   func() (*Review, error) // nil: none yet
	Save   func(*Review) error
	Status func(context.Context) Status
	Self   func(ctx context.Context, args ...string) *exec.Cmd // the CLI itself
}

// Status is what the start page shows around the review.
type Status struct {
	Server string // its address, "" for none
	Up     bool
	Dirty  int // uncommitted files
}

// File is a changed file.
type File struct {
	Path     string
	Add, Del int
}

// Start is where the TUI begins: the start page, or with q leaving from there a review of a scope or the last one.
type Start struct {
	Review string
	Full   bool
	Show   bool
}

type screen int

const (
	home screen = iota
	live
	results
	keysPage
	outPage // what a command printed
)

type (
	frameMsg  time.Time
	startMsg  Start
	editedMsg struct{ err error }
	outMsg    struct{ title, text string }
	stepMsg   struct {
		run  int
		text string
	}
	filesMsg struct {
		run   int
		files []File
	}
	doneMsg struct {
		run  int
		r    *Review
		same bool
		err  error
	}
)

type step struct {
	text string
	took time.Duration // set when it ended
}

// row is a line of the list: a finding, or -1 the overview, -2 a heading.
type row struct {
	head string
	idx  int
}

type model struct {
	host     Host
	ctx      context.Context // of the program
	send     func(tea.Msg)
	env      Status
	cfg      config
	t        theme
	ic       iconSet
	w, h     int
	at, from screen // from: where esc goes back to on a page
	solo     bool   // started as `diffharbor review` or show: q leaves, not home
	first    Start

	began  time.Time // of the program: the lighthouse's clock
	moving bool      // a frame is on its way
	menu   int

	run     int // number of the last review started
	running bool
	stop    context.CancelFunc
	work    sync.WaitGroup
	one     sync.Mutex // reviews one after the other: a stopped one cleans up first
	scope   string
	full    bool
	steps   []step
	reads   string // what the running review reads, once the server said
	partly  bool   // only what changed since the last review
	files   []File
	runAt   time.Time
	stepAt  time.Time
	err     error // the review's, for the exit code

	r       *Review                 // nil: none yet
	seen    struct{ idx, line int } // the finding whose fix the card shows and the line it goes to, 0: none
	rows    []row
	rowAt   []int // the row each screen line of the list shows, for the mouse
	cur     int
	off     int
	scroll  int // of the text
	inText  bool
	filter  int // 0 all, 1 open, 2 no nits
	note    string
	bad     bool // note is an error
	count   int
	strokes string // typed so far of a longer key

	input   textinput.Model
	asking  string // ":" or "/" while the input is open
	pick    int    // completion chosen, -1 none
	history []string
	past    int
	query   string

	keyCur  int
	record  []string // the strokes of a new key; nil: not recording
	adding  bool
	out     outMsg
	colored map[string]colored
}

func newModel(ctx context.Context, h Host) *model {
	cfg, err := loadConfig()
	m := &model{
		host: h, ctx: ctx, send: func(tea.Msg) {}, stop: func() {}, cfg: cfg, t: newTheme(hex("#1a1b26"), hex("#c0caf5")),
		began: time.Now(), colored: map[string]colored{}, input: textinput.New(),
	}
	m.input.Prompt = ""
	m.icons()
	m.build()
	if err != nil {
		m.fail("ui.json is not used: " + err.Error())
	}
	return m
}

// Run opens the TUI and returns when the person leaves it. The error is the review's when it began with one:
// context.Canceled for one that was stopped.
func Run(ctx context.Context, h Host, s Start) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	m := newModel(ctx, h)
	r, err := h.Last()
	if err != nil {
		m.fail("The last review can't be read: " + err.Error())
	}
	switch m.first = s; {
	case s.Show && r == nil:
		return cmp.Or(err, errors.New("no review of this branch yet: diffharbor review"))
	case s.Show:
		m.solo = true
		m.open(r)
	case s.Review != "":
		m.solo, m.at, m.runAt, m.r = true, live, time.Now(), r
		m.build()
	default:
		m.r = r
		m.build()
	}
	p := tea.NewProgram(m, tea.WithContext(ctx))
	m.send = p.Send
	_, err = p.Run()
	if m.running {
		m.err = context.Canceled
	}
	cancel()
	m.work.Wait() // the review's temporary files go
	if err != nil && !errors.Is(err, tea.ErrInterrupted) && !errors.Is(err, tea.ErrProgramKilled) {
		return err
	}
	if m.r != nil && (m.solo && m.err == nil || m.at == results) {
		n, all := m.handled()
		if _, err := lipgloss.Println(ink(m.t.lamp).Bold(true).Render("DiffHarbor") + fmt.Sprintf("  %d of %d handled, diffharbor show opens it again", n, all)); err != nil {
			return err
		}
	}
	if m.solo {
		return m.err
	}
	return nil
}

func (m *model) icons() {
	m.ic = nerd
	if m.cfg.Icons == "plain" {
		m.ic = plainIcons
	}
}

func (m *model) say(s string)  { m.note, m.bad = oneLine(s), false }
func (m *model) fail(s string) { m.note, m.bad = oneLine(s), true }

// ---- findings

// sev is the finding's severity as it is drawn.
func (f *Finding) sev() string {
	if f.FollowUp {
		return "follow-up"
	}
	return f.Severity
}

// fixes reports whether the finding has a fix that can be applied.
func (f *Finding) fixes() bool { return f.Fix != "" && f.Existing != "" }

func (m *model) finding(i int) *Finding { return &m.r.Findings[i] }

func (m *model) shown(f *Finding) bool {
	switch {
	case f.Old:
		return false
	case m.filter == 1:
		return f.State == Open
	case m.filter == 2:
		return f.sev() != "nit"
	}
	return true
}

// open shows r.
func (m *model) open(r *Review) {
	m.r, m.at = r, results
	m.cur, m.off, m.scroll, m.inText, m.filter, m.query = 0, 0, 0, false, 0, ""
	m.colored = map[string]colored{}
	m.build()
}

// build makes the list, keeping the selection on its finding: by file, the one with the worst finding first, what is
// out of scope last.
func (m *model) build() {
	keep := -1
	if len(m.rows) > 0 {
		keep = m.rows[m.cur].idx
	}
	m.rows = []row{{idx: -1}}
	var order []int
	worst := map[string]int{}
	if m.r != nil {
		for i := range m.r.Findings {
			if f := m.finding(i); m.shown(f) {
				order = append(order, i)
				if !f.FollowUp {
					worst[f.Path] = max(worst[f.Path], review.Rank(f.Severity))
				}
			}
		}
	}
	last := func(f *Finding) int {
		if f.FollowUp {
			return 1
		}
		return 0
	}
	slices.SortStableFunc(order, func(i, j int) int {
		a, b := m.finding(i), m.finding(j)
		return cmp.Or(last(a)-last(b), worst[b.Path]-worst[a.Path], cmp.Compare(a.Path, b.Path), review.Rank(b.Severity)-review.Rank(a.Severity), a.Line-b.Line)
	})
	at := ""
	for _, i := range order {
		head := m.finding(i).Path
		if m.finding(i).FollowUp {
			head = outOfScope
		}
		if head != at {
			m.rows, at = append(m.rows, row{head, -2}), head
		}
		m.rows = append(m.rows, row{idx: i})
	}
	m.cur = min(m.cur, len(m.rows)-1)
	for i, r := range m.rows {
		if r.idx == keep {
			m.cur = i
		}
	}
	if m.rows[m.cur].idx == -2 {
		m.cur--
	}
}

const outOfScope = "Out of scope"

func (m *model) sel() int { return m.rows[m.cur].idx }

func (m *model) goTo(i int) {
	if i != m.cur {
		m.cur, m.scroll = i, 0
	}
}

// seek goes to the nth row from here, in direction d, that ok accepts.
func (m *model) seek(d, n int, ok func(row) bool) {
	for i := m.cur + d; i >= 0 && i < len(m.rows) && n > 0; i += d {
		if m.rows[i].idx != -2 && ok(m.rows[i]) {
			m.goTo(i)
			n--
		}
	}
}

func anyRow(row) bool { return true }

func (m *model) isOpen(r row) bool { return r.idx >= 0 && m.finding(r.idx).State == Open }

// nth goes to the nth finding of the list.
func (m *model) nth(n int) {
	m.cur, m.scroll = 0, 0
	m.seek(1, n, anyRow)
}

func (m *model) nextFile(d, n int) {
	for ; n > 0; n-- {
		p := ""
		if i := m.sel(); i >= 0 {
			p = m.finding(i).Path
		}
		m.seek(d, 1, func(r row) bool { return r.idx < 0 || m.finding(r.idx).Path != p })
		if d < 0 { // to the first finding of that file
			for m.cur > 1 && m.rows[m.cur-1].idx >= 0 {
				m.goTo(m.cur - 1)
			}
		}
	}
}

func (m *model) matches(r row) bool {
	if r.idx < 0 || m.query == "" {
		return false
	}
	f := m.finding(r.idx)
	return strings.Contains(strings.ToLower(f.Path+"\n"+strings.ReplaceAll(f.Title, "`", "")+"\n"+f.Body), strings.ToLower(m.query))
}

// find goes to the next match in direction d, round the end.
func (m *model) find(d, n int) {
	if m.query == "" {
		m.fail("Nothing searched yet: " + pretty(m.key("search")) + " searches")
		return
	}
	for ; n > 0; n-- {
		for k := 1; k <= len(m.rows); k++ {
			if i := ((m.cur+d*k)%len(m.rows) + len(m.rows)) % len(m.rows); m.matches(m.rows[i]) {
				m.goTo(i)
				break
			}
		}
	}
	hits, at := 0, 0
	for i, r := range m.rows {
		if m.matches(r) {
			hits++
			if i == m.cur {
				at = hits
			}
		}
	}
	if hits == 0 {
		m.fail("Not found: " + m.query)
		return
	}
	m.say(fmt.Sprintf("/%s  %d of %d", m.query, at, hits))
}

// handled is how many of the findings in scope are decided.
func (m *model) handled() (n, all int) {
	if m.r == nil {
		return 0, 0
	}
	for i := range m.r.Findings {
		if f := m.finding(i); !f.Old && !f.FollowUp {
			all++
			if f.State != Open {
				n++
			}
		}
	}
	return n, all
}

// decide keeps what became of finding i, for the next review and the next time.
func (m *model) decide(i int, s State) bool {
	f := m.finding(i)
	was := f.State
	f.State = s
	if err := m.host.Save(m.r); err != nil {
		f.State = was // the screen shows what is kept
		m.fail("Not saved: " + err.Error())
		return false
	}
	return true
}

// set marks the selected finding and goes on to the next open one.
func (m *model) set(s State) {
	i := m.sel()
	if i < 0 {
		return
	}
	if m.finding(i).State == Applied {
		m.say("The fix is applied: " + pretty(m.key("undo")) + " takes it back")
		return
	}
	if m.decide(i, s) {
		m.onward()
	}
	m.build()
}

// onward goes to the next open finding, or to the overview when none is left.
func (m *model) onward() {
	from := m.cur
	m.seek(1, 1, m.isOpen)
	if m.cur == from {
		m.seek(-1, 1, m.isOpen)
	}
	if n, all := m.handled(); n == all {
		m.cur, m.scroll, m.inText = 0, 0, false
	}
}

// line is where finding i is now: fixes applied above it since the review moved it.
func (m *model) line(i int) int {
	n := m.finding(i).Line
	return n + m.shift(i, n, false)
}

// shift is how far the fixes applied since the review, finding i's aside, moved a line of its file: one of the file
// as reviewed, with now one as it is now.
func (m *model) shift(i, line int, now bool) int {
	var above []*Finding
	for j := range m.r.Findings {
		if o := m.finding(j); j != i && o.State == Applied && !o.Old && o.Path == m.finding(i).Path {
			above = append(above, o)
		}
	}
	slices.SortStableFunc(above, func(a, b *Finding) int { return a.Line + a.Off - b.Line - b.Off })
	n := 0
	for _, o := range above {
		at := o.Line + o.Off
		if now {
			at += n
		}
		if at < line {
			n += strings.Count(o.Fix, "\n") - strings.Count(o.Existing, "\n")
		}
	}
	return n
}

// source is the lines of a file of the checkout; as a root, so a path can't lead out of it.
func (m *model) source(path string) ([]string, error) {
	root, err := os.OpenRoot(m.host.Dir)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	b, err := root.ReadFile(path)
	return strings.Split(string(b), "\n"), err
}

// placed is a change of a file's lines [from, to), counted from 0.
type placed struct {
	from, to int
	lines    []string // what they become
}

var (
	errMoved = errors.New("the code here is not what was reviewed any more: nothing written")
	errDrawn = errors.New("the file changed since this was drawn: nothing written, look again")
)

// place finds where the lines old stand in src, near finding i, to become now there: in the file's indentation and
// line endings. With at it is that line or nowhere: what we wrote there ourselves.
func (m *model) place(i int, src []string, old, now string, at int) (placed, error) {
	if at > 0 {
		o := strings.Split(old, "\n")
		if at-1+len(o) > len(src) || !slices.Equal(src[at-1:at-1+len(o)], o) {
			return placed{}, errMoved
		}
		return placed{at - 1, at - 1 + len(o), strings.Split(now, "\n")}, nil
	}
	f := m.finding(i)
	c := forge.Finding{Comment: review.Comment{Path: f.Path, Line: m.line(i), Existing: old, Fix: now}}
	text := map[string]string{}
	for k, l := range src {
		text[fmt.Sprintf("%s:%d", f.Path, k+1)] = l
	}
	forge.Place(&c, text)
	if c.Start == 0 {
		return placed{}, errMoved
	}
	p := placed{c.Start - 1, c.End, strings.Split(strings.TrimSuffix(c.Fix, "\n"), "\n")}
	if strings.HasSuffix(src[p.from], "\r") {
		for k, l := range p.lines {
			p.lines[k] = strings.TrimSuffix(l, "\r") + "\r"
		}
	}
	return p, nil
}

// swap writes now where old stands in finding i's file, by place's at, and returns both as they are in the file and
// the line.
func (m *model) swap(i int, old, now string, at int) (was, is string, line int, err error) {
	path := m.finding(i).Path
	src, err := m.source(path)
	if err != nil {
		return "", "", 0, err
	}
	p, err := m.place(i, src, old, now, at)
	if err != nil {
		return "", "", 0, err
	}
	if at == 0 && m.seen.idx == i && m.seen.line > 0 && m.seen.line != p.from+1 { // not the place the person said yes to
		return "", "", 0, errDrawn
	}
	from, to := strings.Join(src, "\n"), strings.Join(slices.Concat(src[:p.from], p.lines, src[p.to:]), "\n")
	return strings.Join(src[p.from:p.to], "\n"), strings.Join(p.lines, "\n"), p.from + 1, m.write(path, from, to)
}

// write makes a file of the checkout that reads from read to, as a whole: a full disk leaves the old one.
func (m *model) write(path, from, to string) error {
	root, err := os.OpenRoot(m.host.Dir)
	if err != nil {
		return err
	}
	defer root.Close()
	fi, err := root.Lstat(path)
	if err != nil {
		return err
	}
	if !fi.Mode().IsRegular() || fi.Mode().Perm()&0o222 == 0 {
		return fmt.Errorf("%s is no file to write to", path)
	}
	tmp := fmt.Sprintf("%s.%d.tmp", path, time.Now().UnixNano())
	f, err := root.OpenFile(tmp, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	_, err = f.WriteString(to)
	err = errors.Join(err, f.Chmod(fi.Mode().Perm()), f.Close())
	if b, e := root.ReadFile(path); err == nil && (e != nil || string(b) != from) { // saved in an editor meanwhile
		err = errMoved
	}
	if err == nil {
		err = root.Rename(tmp, path)
	}
	if err != nil {
		_ = root.Remove(tmp)
	}
	return err
}

// fixAt is the line finding i's fix was written to.
func (m *model) fixAt(i int) int {
	n := m.finding(i).Line + m.finding(i).Off
	return n + m.shift(i, n, false)
}

func (m *model) apply() {
	i := m.sel()
	if i < 0 || m.finding(i).State == Applied {
		return
	}
	f := m.finding(i)
	if !f.fixes() {
		m.fail("No ready fix here: " + pretty(m.key("copy")) + " copies it as a prompt for your agent")
		return
	}
	if !m.wide() && !m.inText { // the list alone: nobody has seen yet what it writes
		m.inText, m.scroll = true, 0
		m.say("This is the fix: " + pretty(m.key("apply")) + " writes it")
		return
	}
	was, is, at, err := m.swap(i, f.Existing, f.Fix, 0)
	if err != nil {
		m.fail(err.Error())
		return
	}
	old, fix := f.Existing, f.Fix
	f.Existing, f.Fix, f.Off = was, is, at-m.shift(i, at, true)-f.Line // for undo
	if !m.decide(i, Applied) {
		if _, _, _, err := m.swap(i, is, was, at); err != nil {
			m.fail("Not saved, and the fix is still in the file: " + err.Error())
		}
		f.Existing, f.Fix, f.Off = old, fix, 0
	} else {
		m.say("Fix written to " + filepath.Base(f.Path) + ", " + pretty(m.key("undo")) + " takes it back")
	}
	m.build()
}

func (m *model) undo() {
	i := m.sel()
	if i < 0 || m.finding(i).State == Open {
		return
	}
	f, note, swapped, at := m.finding(i), "Open again", false, m.fixAt(i)
	if f.State == Applied {
		switch _, _, _, err := m.swap(i, f.Fix, f.Existing, at); {
		case errors.Is(err, errMoved): // changed by hand since
			note = "Open again, the file stays as it is: the fix isn't where it was any more"
		case err != nil:
			m.fail(err.Error())
			return
		default:
			swapped = true
		}
	}
	if m.decide(i, Open) {
		m.say(note)
	} else if swapped {
		if _, _, _, err := m.swap(i, f.Existing, f.Fix, at); err != nil {
			m.fail("Not saved, and the fix is out of the file: " + err.Error())
		}
	}
	m.build()
}

// prompt is finding i for an agent, at its line of now.
func (m *model) prompt(i int) string {
	c := m.finding(i).Comment
	c.Line = m.line(i)
	return c.Prompt()
}

func (m *model) copyAll() tea.Cmd {
	var b strings.Builder
	n := 0
	b.WriteString("Check these review findings and fix the ones that hold:\n\n")
	if m.r != nil {
		for i := range m.r.Findings {
			if f := m.finding(i); f.State == Open && !f.FollowUp {
				b.WriteString(m.prompt(i) + "\n\n")
				n++
			}
		}
	}
	if n == 0 {
		m.say("Nothing open to copy")
		return nil
	}
	m.say(fmt.Sprintf("Copied %d open finding(s) as one prompt", n))
	return tea.SetClipboard(Clean(b.String()))
}

func (m *model) edit() tea.Cmd {
	i := m.sel()
	if i < 0 {
		return nil
	}
	path, line := m.finding(i).Path, m.line(i)
	if !filepath.IsLocal(path) {
		return nil
	}
	args := strings.Fields(cmp.Or(strings.TrimSpace(os.Getenv("VISUAL")), strings.TrimSpace(os.Getenv("EDITOR")), "vi"))
	p := filepath.Join(m.host.Dir, path)
	switch filepath.Base(args[0]) {
	case "code", "cursor", "codium":
		args = append(args, "-g", fmt.Sprintf("%s:%d", p, line))
	case "zed", "subl":
		args = append(args, fmt.Sprintf("%s:%d", p, line))
	default:
		args = append(args, fmt.Sprintf("+%d", line), p)
	}
	return tea.ExecProcess(exec.CommandContext(m.ctx, args[0], args[1:]...), func(err error) tea.Msg { return editedMsg{err} }) //nolint:gosec // the user's own editor
}

// ---- review, and what else the CLI does

// review starts one, or goes to the one that runs.
func (m *model) review(scope string, full bool) {
	m.at, m.scroll = live, 0
	if m.running {
		if scope != m.scope || full && !m.full {
			m.fail("Another review is running: stop it with " + pretty(m.key("quit")) + " first")
		}
		return
	}
	ctx, cancel := context.WithCancel(m.ctx)
	m.run++
	m.running, m.stop, m.err = true, cancel, nil
	m.scope, m.full, m.steps, m.files, m.reads = scope, full, nil, nil, ""
	m.runAt, m.stepAt = time.Now(), time.Now()
	run, send, do := m.run, m.send, m.host.Review
	m.work.Go(func() {
		defer cancel()
		m.one.Lock()
		defer m.one.Unlock()
		r, same, err := do(ctx, scope, full, func(s string) { send(stepMsg{run, s}) }, func(fs []File) { send(filesMsg{run, fs}) })
		send(doneMsg{run, r, same, err})
	})
}

// halt stops the review that runs.
func (m *model) halt() {
	if m.running {
		m.stop()
		m.run++ // what it still sends is dropped
		m.running, m.err = false, context.Canceled
	}
}

func (m *model) done(msg doneMsg) {
	m.running = false
	m.endStep()
	watched := m.at == live
	switch {
	case msg.err != nil:
		m.err = msg.err
		if !watched {
			m.fail("The review failed: " + msg.err.Error())
			return
		}
		m.at, m.from, m.scroll, m.out = outPage, home, 0, outMsg{"The review failed", strings.TrimPrefix(msg.err.Error(), "usage: ")}
	case msg.r == nil:
		if watched {
			m.at, m.solo = home, false
		}
		if r, err := m.host.Last(); err == nil && m.at == home { // its open findings went with the change
			m.r, m.cur, m.off = r, 0, 0
			m.build()
		}
		if m.scope == "uncommitted" {
			m.say("Nothing to review: no uncommitted changes")
		} else {
			m.say("Nothing to review: no changes in " + what(m.scope, m.host.Against))
		}
	case watched:
		m.open(msg.r)
		if msg.same {
			m.say("Nothing changed since this review, :review full reads everything again")
		}
	case m.at == home:
		m.r = msg.r
		m.cur, m.off = 0, 0
		m.build()
		m.say("The review is done")
	default: // the person is in another one
		m.say("The review is done, :last opens it")
	}
}

func (m *model) endStep() {
	if n := len(m.steps); n > 0 && m.steps[n-1].took == 0 {
		m.steps[n-1].took = max(time.Since(m.stepAt), 1)
	}
	m.stepAt = time.Now()
}

func (m *model) last() {
	r, err := m.host.Last()
	switch {
	case err != nil:
		m.fail(err.Error())
	case r == nil:
		m.fail("No review of this branch yet")
	default:
		m.open(r)
	}
}

// look asks for the status, which takes a moment.
func (m *model) look() tea.Msg {
	ctx, cancel := context.WithTimeout(m.ctx, 5*time.Second)
	defer cancel()
	return m.host.Status(ctx)
}

func (m *model) page(title, text string) {
	if m.at != outPage && m.at != keysPage {
		m.from = m.at
	}
	m.at, m.scroll, m.out = outPage, 0, outMsg{title, text}
}

// show runs one of the CLI's commands and shows what it prints.
func (m *model) show(title string, args ...string) tea.Cmd {
	m.page(title, "…")
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(m.ctx, 30*time.Second)
		defer cancel()
		b, err := m.host.Self(ctx, args...).CombinedOutput()
		if err != nil && len(b) == 0 {
			b = []byte(err.Error())
		}
		return outMsg{title, strings.TrimSpace(string(b))}
	}
}
