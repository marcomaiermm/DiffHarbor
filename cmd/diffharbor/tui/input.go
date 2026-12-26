package tui

import (
	"diffharbor/internal/review"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
)

func (m *model) Init() tea.Cmd {
	return tea.Batch(tea.RequestBackgroundColor, tea.RequestForegroundColor, m.look, m.animate(), func() tea.Msg { return startMsg(m.first) })
}

// clear: everything is decided, which the lighthouse celebrates.
func (m *model) clear() bool {
	n, all := m.handled()
	return m.at == results && n == all && len(m.r.Failed) == 0 && m.sel() == -1
}

// animate asks for the next frame while something moves on the screen.
func (m *model) animate() tea.Cmd {
	if m.moving || m.cfg.Still && m.at != live || m.at != home && m.at != live && !m.clear() {
		return nil
	}
	m.moving = true
	d := 50 * time.Millisecond
	if m.cfg.Still {
		d = time.Second // the clock only
	}
	return tea.Tick(d, func(t time.Time) tea.Msg { return frameMsg(t) })
}

func (m *model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	cmd := m.update(msg)
	m.clamp()
	return m, tea.Batch(cmd, m.animate())
}

func (m *model) update(msg tea.Msg) tea.Cmd {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.w, m.h = msg.Width, msg.Height
	case tea.BackgroundColorMsg:
		if msg.Color != nil {
			m.t, m.colored = newTheme(fromColor(msg.Color), m.t.fg), map[string]colored{}
		}
	case tea.ForegroundColorMsg:
		if msg.Color != nil {
			m.t, m.colored = newTheme(m.t.bg, fromColor(msg.Color)), map[string]colored{}
		}
	case frameMsg:
		m.moving = false
	case startMsg:
		if msg.Review != "" {
			m.review(msg.Review, msg.Full)
		}
	case Status:
		m.env = msg
	case outMsg:
		if m.at == outPage && m.out.title == msg.title { // else the person went on
			m.out = msg
		}
	case filesMsg:
		if msg.run == m.run {
			m.files = msg.files
		}
	case doneMsg:
		if msg.run == m.run {
			m.done(msg)
			return m.look
		}
	case stepMsg:
		if msg.run == m.run {
			m.endStep()
			m.steps = append(m.steps, step{text: Clean(msg.text)})
			var n, of int
			if got, _ := fmt.Sscanf(msg.text, review.StepChanged, &n, &of); got == 2 {
				m.reads, m.partly = fmt.Sprintf("%d of %d files, what changed since the last review", n, of), true
			} else if msg.text == review.StepAll {
				m.reads, m.partly = "every file", false
			}
		}
	case editedMsg:
		m.colored = map[string]colored{}
		if msg.err != nil {
			m.fail(msg.err.Error())
		}
		return m.look
	case tea.MouseWheelMsg:
		d := 1
		if msg.Button == tea.MouseWheelUp {
			d = -1
		}
		switch {
		case m.at == home:
			m.menu = min(max(m.menu+d, 0), len(m.items())-1)
		case m.at == keysPage:
			m.keyCur = min(max(m.keyCur+d, 0), len(actions)-1)
		case m.at == results && !m.inText && (!m.wide() || msg.X < m.listWidth()):
			m.seek(d, 1, anyRow)
		default:
			m.scroll = max(m.scroll+3*d, 0)
		}
	case tea.MouseClickMsg:
		if y := msg.Y - top; m.at == results && y >= 0 && y < len(m.rowAt) {
			if m.wide() && msg.X >= m.listWidth() {
				m.inText = true
			} else if i := m.rowAt[y]; (m.wide() || !m.inText) && i >= 0 && m.rows[i].idx != -2 {
				m.inText = false
				m.goTo(i)
			}
		}
	case tea.KeyPressMsg:
		return m.press(msg)
	default:
		if m.asking != "" {
			var c tea.Cmd
			m.input, c = m.input.Update(msg)
			return c
		}
	}
	return nil
}

func (m *model) press(msg tea.KeyPressMsg) tea.Cmd {
	k := msg.String()
	if k == "ctrl+c" {
		return tea.Quit
	}
	if m.asking != "" {
		return m.typed(msg)
	}
	if m.record != nil {
		m.recordKey(k)
		return nil
	}
	m.note = ""
	if m.strokes == "" && len(k) == 1 && (k >= "1" && k <= "9" || k == "0" && m.count > 0) {
		m.count = min(m.count*10+int(k[0]-'0'), 9999)
		return nil
	}
	if m.strokes != "" && k == "esc" {
		m.strokes, m.count = "", 0
		return nil
	}
	seq := strings.TrimSpace(m.strokes + " " + k)
	name, more := m.cfg.find(seq)
	if more {
		m.strokes = seq
		return nil
	}
	n := m.count
	m.strokes, m.count = "", 0
	return m.do(name, k, n)
}

// key is the first key of an action, as shown in hints.
func (m *model) key(name string) string {
	if ks := m.cfg.of(name); len(ks) > 0 {
		return ks[0]
	}
	return ":" + name
}

// do runs an action, n times where that means something (0: no count typed). k is the raw key, for a page's own.
func (m *model) do(name, k string, n int) tea.Cmd {
	times := max(n, 1)
	switch name {
	case "command":
		return m.ask(":")
	case "keys":
		if m.at != keysPage {
			m.from, m.at, m.keyCur = m.at, keysPage, 0
		} else {
			m.at = m.from
		}
		return nil
	case "quit":
		return m.leave()
	case "again":
		if m.at == results {
			m.review(m.r.Scope, false)
			return nil
		}
	}
	switch m.at {
	case home:
		return m.onHome(name, k, times)
	case live:
		return nil
	case results, outPage: // below
	case keysPage:
		m.onKeys(name, k, times)
		return nil
	}

	page := max(m.h-top-3, 2)
	switch name {
	case "half-down":
		m.scroll += times * page / 2
		return nil
	case "half-up":
		m.scroll -= times * page / 2
		return nil
	case "page-down":
		m.scroll += times * page
		return nil
	case "page-up":
		m.scroll -= times * page
		return nil
	}
	if m.at == outPage || m.inText {
		switch name {
		case "down":
			m.scroll += times
			return nil
		case "up":
			m.scroll -= times
			return nil
		case "top":
			m.scroll = 0
			return nil
		case "bottom":
			m.scroll = 1 << 20
			return nil
		case "back":
			if m.at == outPage {
				m.at, m.scroll = m.from, 0
			}
			m.inText = false
			return nil
		}
		if m.at == outPage {
			return nil
		}
	}
	switch name {
	case "down":
		m.seek(1, times, anyRow)
	case "up":
		m.seek(-1, times, anyRow)
	case "top", "bottom":
		switch {
		case n > 0:
			m.nth(n)
		case name == "top":
			m.goTo(0)
		default:
			m.goTo(len(m.rows) - 1)
		}
	case "next-file":
		m.nextFile(1, times)
	case "prev-file":
		m.nextFile(-1, times)
	case "next-open":
		m.seek(1, times, m.isOpen)
	case "focus":
		m.inText = true
	case "search":
		return m.ask("/")
	case "next-match":
		m.find(1, times)
	case "prev-match":
		m.find(-1, times)
	case "filter":
		m.filter = (m.filter + 1) % 3
		m.build()
		m.say("Showing " + []string{"all findings", "the open ones", "all but nits"}[m.filter])
	case "apply":
		m.apply()
	case "done":
		m.set(Done)
	case "skip":
		m.set(Skipped)
	case "undo":
		m.undo()
	case "edit":
		return m.edit()
	case "copy":
		if i := m.sel(); i >= 0 {
			m.say("Copied as a prompt for your agent")
			return tea.SetClipboard(Clean(m.finding(i).Prompt()))
		}
	case "copy-all":
		return m.copyAll()
	}
	return nil
}

func (m *model) onHome(name, k string, n int) tea.Cmd {
	items := m.items()
	switch name {
	case "down":
		m.menu = min(m.menu+n, len(items)-1)
	case "up":
		m.menu = max(m.menu-n, 0)
	case "top":
		m.menu = 0
	case "bottom":
		m.menu = len(items) - 1
	case "focus":
		return items[min(m.menu, len(items)-1)].do()
	default:
		for _, it := range items {
			if it.key == k {
				return it.do()
			}
		}
	}
	return nil
}

// leave closes what is open: a page, then the review, which stops one that runs, then the program.
func (m *model) leave() tea.Cmd {
	switch m.at {
	case home:
		return tea.Quit
	case keysPage, outPage:
		m.at, m.scroll = m.from, 0
	case live, results:
		if m.at == live {
			m.halt()
		}
		m.at, m.inText = home, false
	}
	if m.at == home && m.solo {
		return tea.Quit
	}
	return nil
}

// ---- command line and search

type command struct {
	name, what string
	do         func(m *model, arg string) tea.Cmd
}

// commands also has every action by its name: :skip, :copy-all.
var commands []command

func init() {
	commands = []command{
		{"q", "close this, on the start page quit", func(m *model, _ string) tea.Cmd { return m.leave() }},
		{"qa", "quit DiffHarbor", func(*model, string) tea.Cmd { return tea.Quit }},
		{"review", "what changed, or: review branch, uncommitted, full", func(m *model, a string) tea.Cmd {
			scope, full := "branch", false
			if m.at == results {
				scope = m.r.Scope
			}
			for _, w := range strings.Fields(a) {
				switch w {
				case "branch", "uncommitted":
					scope = w
				case "full":
					full = true
				default:
					m.fail("review what? branch, uncommitted or full")
					return nil
				}
			}
			m.review(scope, full)
			return nil
		}},
		{"last", "open the last review", func(m *model, _ string) tea.Cmd { m.last(); return nil }},
		{"home", "the start page", func(m *model, _ string) tea.Cmd { m.at, m.solo = home, false; return nil }},
		{"server", "is the server running?", func(m *model, _ string) tea.Cmd { return m.show("Server", "server", "status") }},
		{"logs", "the local server's log", func(m *model, _ string) tea.Cmd { return m.show("Server log", "server", "logs") }},
		{"init", "set up a server, a model and the skill", func(m *model, _ string) tea.Cmd {
			return tea.ExecProcess(m.host.Self(m.ctx, "init"), func(err error) tea.Msg { return editedMsg{err} })
		}},
		{"stats", "what the review took: models, tokens, cost", func(m *model, _ string) tea.Cmd {
			if m.r == nil || m.r.Stats == "" {
				m.fail("No review to tell of")
				return nil
			}
			m.page("Review stats", m.r.Stats)
			return nil
		}},
		{"agents", "which coding agents know DiffHarbor", func(m *model, _ string) tea.Cmd { return m.show("Coding agents", "skill", "status") }},
		{"map", "change a key: map skip s", func(m *model, a string) tea.Cmd { m.mapKey(a); return nil }},
		{"set", "icons=nerd|plain, motion=on|off", func(m *model, a string) tea.Cmd { m.setOpt(a); return nil }},
		{"noh", "clear the search", func(m *model, _ string) tea.Cmd { m.query = ""; return nil }},
	}
	for _, a := range actions {
		if a.group == "Decide" || a.name == "filter" || a.name == "again" || a.name == "keys" {
			commands = append(commands, command{a.name, a.what, func(m *model, _ string) tea.Cmd {
				if a.name != "keys" && m.at != results {
					m.fail(a.name + " works on a finding: open a review first")
					return nil
				}
				return m.do(a.name, "", 0)
			}})
		}
	}
}

func (m *model) ask(what string) tea.Cmd {
	m.asking, m.pick, m.past = what, -1, len(m.history)
	m.input.Reset()
	return m.input.Focus()
}

// complete is the commands that fit what is typed.
func (m *model) complete() []command {
	v := m.input.Value()
	if m.asking != ":" || strings.Contains(v, " ") {
		return nil
	}
	var out []command
	for _, c := range commands {
		if strings.HasPrefix(c.name, v) {
			out = append(out, c)
		}
	}
	return out
}

func (m *model) typed(msg tea.KeyPressMsg) tea.Cmd {
	cs := m.complete()
	switch k := msg.String(); k {
	case "esc":
		m.asking = ""
		return nil
	case "backspace":
		if m.input.Value() == "" { // as in vim
			m.asking = ""
			return nil
		}
	case "tab", "ctrl+n", "shift+tab", "ctrl+p":
		if len(cs) > 0 {
			if k == "tab" || k == "ctrl+n" {
				m.pick = (m.pick + 1) % len(cs)
			} else {
				m.pick = (max(m.pick, 0) + len(cs) - 1) % len(cs)
			}
		}
		return nil
	case "up", "down":
		if m.asking == ":" && len(m.history) > 0 {
			d := 1
			if k == "up" {
				d = -1
			}
			m.past = min(max(m.past+d, 0), len(m.history))
			v := ""
			if m.past < len(m.history) {
				v = m.history[m.past]
			}
			m.input.SetValue(v)
			m.input.CursorEnd()
		}
		return nil
	case "enter":
		v, what := strings.TrimSpace(m.input.Value()), m.asking
		if m.pick >= 0 && m.pick < len(cs) {
			v = cs[m.pick].name
		}
		m.asking, m.note = "", ""
		if v == "" {
			return nil
		}
		if what == "/" {
			m.query = v
			m.find(1, 1)
			return nil
		}
		m.history = append(m.history, v)
		return m.command(v)
	case "space":
		if m.pick >= 0 && m.pick < len(cs) { // takes the chosen one, an argument follows
			m.input.SetValue(cs[m.pick].name)
			m.input.CursorEnd()
		}
	}
	var c tea.Cmd
	m.input, c = m.input.Update(msg)
	m.pick = -1
	return c
}

// command runs a line: a name, or its beginning where only one fits.
func (m *model) command(line string) tea.Cmd {
	name, arg, _ := strings.Cut(line, " ")
	arg = strings.TrimSpace(arg)
	if n, err := strconv.Atoi(name); err == nil && m.at == results {
		m.nth(n)
		return nil
	}
	switch name {
	case "q!", "x", "wq", "quit":
		name = "q"
	case "qa!", "wqa", "xa":
		name = "qa"
	case "help", "h":
		name = "keys"
	}
	var fits []command
	for _, c := range commands {
		if c.name == name {
			return c.do(m, arg)
		}
		if strings.HasPrefix(c.name, name) {
			fits = append(fits, c)
		}
	}
	if len(fits) == 1 {
		return fits[0].do(m, arg)
	}
	if len(fits) > 1 {
		m.fail(":" + name + " could be " + fits[0].name + " or " + fits[1].name)
		return nil
	}
	m.fail("Not a command: " + name)
	return nil
}

func (m *model) setOpt(a string) {
	switch a {
	case "icons=nerd", "icons=plain":
		m.cfg.Icons = strings.TrimPrefix(a, "icons=")
		m.icons()
	case "motion=on", "motion=off":
		m.cfg.Still = a == "motion=off"
	default:
		m.fail("set icons=nerd, icons=plain, motion=on or motion=off")
		return
	}
	m.store(a)
}

func (m *model) store(what string) {
	if err := m.cfg.save(); err != nil {
		m.fail("Not saved: " + err.Error())
		return
	}
	m.say(what + "  saved")
}

// ---- keys

// mapKey is :map action key, the key as shown or as in the file: gg, "g g", ctrl+x.
func (m *model) mapKey(a string) {
	name, k, _ := strings.Cut(a, " ")
	k = strings.TrimSpace(k)
	if name == "" {
		m.from, m.at = m.at, keysPage
		return
	}
	i := slices.IndexFunc(actions, func(x action) bool { return x.name == name })
	if i < 0 || k == "" {
		m.fail("map an action to a key, as in: map skip s")
		return
	}
	if !strings.ContainsAny(k, " +") && !named(k) {
		k = strings.Join(strings.Split(k, ""), " ")
	}
	m.rebind(name, k, false)
}

func (m *model) rebind(name, k string, add bool) {
	if err := usable(k); err != nil {
		m.fail(err.Error())
		return
	}
	lost := m.cfg.owner(k, name)
	m.cfg.bind(name, k, add)
	what := pretty(k) + " is " + name + " now"
	if lost != "" {
		what += ", no longer " + lost
	}
	m.store(what)
}

func (m *model) onKeys(name, k string, n int) {
	a := actions[m.keyCur]
	switch {
	case k == "enter":
		m.record, m.adding = []string{}, false
	case k == "+":
		m.record, m.adding = []string{}, true
	case k == "backspace":
		for _, d := range a.def { // the default may be another action's by now
			if o := m.cfg.owner(d, a.name); o != "" {
				m.fail(pretty(d) + " is " + o + " now: change that first")
				return
			}
		}
		delete(m.cfg.Keys, a.name)
		m.store(a.name + " is back to " + pretty(a.def[0]))
	case name == "down":
		m.keyCur = min(m.keyCur+n, len(actions)-1)
	case name == "up":
		m.keyCur = max(m.keyCur-n, 0)
	case name == "top":
		m.keyCur = 0
	case name == "bottom":
		m.keyCur = len(actions) - 1
	case name == "back":
		m.at = m.from
	}
}

// recordKey takes the strokes of a new key: enter saves them, esc drops them.
func (m *model) recordKey(k string) {
	switch k {
	case "esc":
		m.record = nil
	case "enter":
		if len(m.record) > 0 {
			m.rebind(actions[m.keyCur].name, strings.Join(m.record, " "), m.adding)
			m.record = nil
		}
	case "backspace":
		m.record = m.record[:max(len(m.record)-1, 0)]
	default:
		if len(m.record) < 3 {
			m.record = append(m.record, k)
		}
	}
}
