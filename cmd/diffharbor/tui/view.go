package tui

import (
	"cmp"
	"fmt"
	"math"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
)

const top = 3 // lines above the list

func (m *model) wide() bool { return m.w >= 100 }

func (m *model) listWidth() int {
	if !m.wide() {
		return m.w
	}
	return min(max(m.w*43/100, 44), 76)
}

// textWidth is what the text beside the list has.
func (m *model) textWidth() int {
	if !m.wide() {
		return max(m.w-4, 20)
	}
	return min(m.w-m.listWidth()-6, 110)
}

// body is the text of the screen that scrolls.
func (m *model) body() []string {
	if m.at == outPage {
		var out []string
		for _, l := range strings.Split(strings.ReplaceAll(Clean(m.out.text), "\t", "    "), "\n") {
			out = append(out, wrap(l, m.w-8)...)
		}
		return out
	}
	if m.sel() < 0 {
		return m.overview(m.textWidth())
	}
	return m.detail(m.textWidth())
}

// clamp keeps the selection on the screen and the scroll inside the text.
func (m *model) clamp() {
	n := m.h - top - 2
	if n <= 0 || m.at != results && m.at != outPage {
		return
	}
	if m.at == results {
		if m.cur < m.off+1 {
			m.off = max(m.cur-1, 0)
		}
		if m.cur >= m.off+n {
			m.off = m.cur - n + 1
		}
		m.off = min(m.off, max(len(m.rows)-n, 0))
	}
	m.scroll = max(min(m.scroll, len(m.body())-n), 0)
}

func (m *model) View() tea.View {
	v := tea.NewView("")
	v.AltScreen, v.MouseMode, v.WindowTitle = true, tea.MouseModeCellMotion, "DiffHarbor"
	if m.w < 40 || m.h < 12 {
		v.SetContent("A bit more room, please: 40 × 12")
		return v
	}
	var out []string
	switch m.at {
	case home:
		out = m.homeView()
	case live:
		out = m.liveView()
	case keysPage:
		out = append(m.header(), m.keysView(m.h-top-2)...)
	case outPage:
		out = append(m.header(), pad(m.window(m.body(), m.h-top-2), "    ")...)
	case results:
		out = append(m.header(), m.resultsView(m.h-top-2)...)
	}
	for len(out) < m.h-1 {
		out = append(out, "")
	}
	out = append(out[:m.h-1], m.status())
	if m.asking == ":" {
		out = m.over(out, m.cmdline())
	}
	if m.record != nil {
		out = m.over(out, m.recording())
	}
	for i := range out {
		out[i] = ansi.Truncate(out[i], m.w, "")
	}
	v.SetContent(strings.Join(out, "\n"))
	return v
}

func pad(ls []string, s string) []string {
	out := make([]string, len(ls))
	for i := range ls {
		out[i] = s + ls[i]
	}
	return out
}

// center puts each line in the middle of the screen, as one block.
func (m *model) center(ls []string, w int) []string {
	return pad(ls, strings.Repeat(" ", max((m.w-w)/2, 0)))
}

// over lays a box over the screen, in its upper middle.
func (m *model) over(out, box []string) []string {
	w := ansi.StringWidth(box[0])
	x, y := max((m.w-w)/2, 0), max(m.h/4, 1)
	for i, l := range box {
		if y+i < len(out)-1 {
			under := fit(out[y+i], m.w)
			out[y+i] = ansi.Cut(under, 0, x) + "\x1b[m" + l + "\x1b[m" + ansi.Cut(under, x+w, m.w)
		}
	}
	return out
}

// box draws a frame with a title in its border.
func (m *model) box(title string, ls []string, w int) []string {
	line := ink(m.t.lamp)
	out := []string{line.Render("╭─ ") + ink(m.t.lamp).Bold(true).Render(title) + line.Render(" "+strings.Repeat("─", max(w-5-ansi.StringWidth(title), 0))+"╮")}
	for _, l := range ls {
		out = append(out, line.Render("│")+on(m.t.s1, fit(l, w-2))+line.Render("│"))
	}
	return append(out, line.Render("╰"+strings.Repeat("─", w-2)+"╯"))
}

func (m *model) logo() string { return m.chip(m.ic.anchor+" DiffHarbor", m.t.bg, m.t.lamp) }

func (m *model) header() []string {
	t := m.t
	l := " " + m.logo()
	switch m.at {
	case keysPage:
		l += "  " + ink(t.fg).Bold(true).Render(m.ic.keys+"  Keys")
		if f, err := configFile(); err == nil {
			l += ink(t.mute).Render("   saved in " + tilde(f))
		}
	case outPage:
		l += "  " + ink(t.fg).Bold(true).Render(m.out.title)
	case home, live, results:
		l += "  " + ink(t.violet).Render(m.ic.branch) + " " + ink(t.fg).Render(Clean(m.r.Branch))
		if m.w >= 70 {
			l += ink(t.ghost).Render("  " + what(m.r.Scope, m.r.Against) + ", " + ago(m.r.Time))
			if m.r.Read > 0 || m.r.Incremental { // else an older server didn't say
				l += "  " + m.mode(m.r.Incremental)
			}
		}
	}
	r := ""
	if m.at == results {
		n, all := m.handled()
		if m.w >= 120 {
			left := map[string]int{}
			for i := range m.r.Findings {
				if f := m.finding(i); f.State == Open && !f.Old {
					left[f.sev()]++
				}
			}
			for _, s := range []string{"critical", "major", "minor", "nit"} {
				if left[s] > 0 {
					r += ink(t.sev(s)).Render(m.ic.sev(s)+" "+fmt.Sprint(left[s])) + "   "
				}
			}
		}
		r += t.meter(n, all, min(20, m.w/6)) + ink(t.fg).Bold(true).Render(fmt.Sprintf("  %d", n)) + ink(t.mute).Render(fmt.Sprintf("/%d ", all))
	}
	return []string{"", sides(l, r, m.w-1), ""}
}

func tilde(p string) string {
	if i := strings.Index(p, "/.config"); i > 0 {
		return "~" + p[i:]
	}
	return p
}

// meter is a bar from the water's blue to green.
func (t theme) meter(n, all, w int) string {
	var b strings.Builder
	k := w * n / max(all, 1)
	for i := range w {
		if i < k {
			b.WriteString(ink(mix(t.blue, t.green, float64(i)/float64(w))).Render("━"))
		} else {
			b.WriteString(ink(t.s3).Render("━"))
		}
	}
	return b.String()
}

// status is the bottom line: the mode, what the keys do here, the strokes typed so far.
func (m *model) status() string {
	t := m.t
	mode, c := "NORMAL", t.blue
	var hints [][2]string
	key := func(name, what string) { hints = append(hints, [2]string{m.key(name), what}) }
	switch {
	case m.asking == "/":
		return on(t.s1, fit(" "+m.block(" SEARCH ", t.bg, t.lamp)+"  "+ink(t.lamp).Render(m.ic.search)+" "+m.input.View(), m.w))
	case m.asking == ":":
		mode, c = "COMMAND", t.lamp
	case m.record != nil:
		mode, c = "RECORD", t.red
	case m.at == home:
		hints = [][2]string{{m.key("down") + m.key("up"), "move"}, {"enter", "open"}, {m.key("command"), "command"}, {m.key("quit"), "quit"}}
	case m.at == live:
		mode, c = "REVIEW", t.lamp
		key("quit", "stop")
	case m.at == keysPage:
		mode = "KEYS"
		hints = [][2]string{{"enter", "change"}, {"+", "add a second"}, {"backspace", "default"}, {m.key("back"), "back"}}
	case m.at == outPage:
		key("back", "back")
	default:
		if m.inText {
			mode, c = "TEXT", t.green
		}
		if i := m.sel(); i >= 0 {
			if f := m.finding(i); f.State == Open {
				if f.fixes() {
					key("apply", "apply fix")
				}
				key("done", "done")
				key("skip", "skip")
			} else {
				key("undo", "undo")
			}
			key("edit", "editor")
			key("copy", "copy")
		} else {
			key("copy-all", "copy all")
			key("again", "review again")
		}
		if m.inText {
			key("back", "list")
		} else {
			key("focus", "text")
		}
		key("search", "search")
		key("command", "command")
		key("keys", "keys")
	}
	l := " " + m.block(" "+mode+" ", t.bg, c) + " "
	if m.note != "" {
		n := ink(t.green)
		if m.bad {
			n = ink(t.amber)
		}
		l += " " + n.Render(m.note)
	} else {
		for _, h := range hints {
			if s := " " + m.cap(h[0]) + " " + ink(t.mute).Render(h[1]) + " "; ansi.StringWidth(l+s) < m.w-10 {
				l += s
			}
		}
	}
	r := pretty(m.strokes)
	if m.count > 0 {
		r = fmt.Sprint(m.count) + r
	}
	return on(t.s1, sides(l, ink(t.lamp).Bold(true).Render(r)+"  ", m.w))
}

// ---- start page

type item struct {
	icon, label, about, key string
	do                      func() tea.Cmd
}

func (m *model) items() []item {
	run := func(line string) func() tea.Cmd { return func() tea.Cmd { return m.command(line) } }
	last := "none yet"
	if m.r != nil {
		n, all := m.handled()
		last = fmt.Sprintf("%d of %d open, %s", all-n, all, ago(m.r.Time))
	}
	against, dirty, srv := "", "", cmp.Or(m.env.Server, "none yet")
	if m.host.Against != "" {
		against = "against " + m.host.Against
	}
	if m.env.Dirty > 0 {
		dirty = fmt.Sprintf("%d file(s)", m.env.Dirty)
	}
	var out []item
	if m.env.Server == "" {
		out = append(out, item{m.ic.anchor, "Set up DiffHarbor", "server, model, skill", "S", run("init")})
	}
	if m.running {
		out = append(out, item{m.ic.clock, "The review that runs", clock(time.Since(m.runAt)), "r", run("review")})
	} else {
		out = append(out, item{m.ic.search, "Review this branch", against, "r", run("review branch")},
			item{m.ic.edit, "Review uncommitted work", dirty, "w", run("review uncommitted")})
	}
	return append(out, []item{
		{m.ic.files, "Last review", last, "o", run("last")},
		{m.ic.bolt, "Server", srv, "s", run("server")},
		{m.ic.bot, "Coding agents", "the skill", "i", run("agents")},
		{m.ic.keys, "Keys", "change them", m.key("keys"), run("keys")},
		{m.ic.skip, "Quit", "", m.key("quit"), func() tea.Cmd { return tea.Quit }},
	}...)
}

func (m *model) homeView() []string {
	t := m.t
	items := m.items()
	m.menu = min(m.menu, len(items)-1)
	gap := 1
	if m.h < sceneRows+len(items)*2+7 {
		gap = 0
	}
	need := len(items)*(1+gap) + 5
	var out []string
	if m.h-1-need >= sceneRows {
		out = make([]string, (m.h-1-need-sceneRows)/2)
		out = append(out, t.scene(m.w, m.clock())...)
	}
	out = append(out, "", m.wordmark("DiffHarbor"))
	dot, srv := ink(t.ghost).Render("●"), "no server"
	if m.env.Up {
		dot, srv = ink(t.green).Render("●"), "server up"
	} else if m.env.Server != "" {
		dot, srv = ink(t.red).Render("●"), "server down"
	}
	line := ink(t.violet).Render(m.ic.branch) + " " + ink(t.mute).Render(Clean(cmp.Or(m.host.Branch, "not in a git repository"))+"   ") + dot + ink(t.mute).Render(" "+srv)
	out = append(out, strings.Repeat(" ", max((m.w-ansi.StringWidth(line))/2, 0))+line, "")
	if len(out)+len(items) > m.h-1 { // the smallest screen: every entry before any blank line
		out = out[1 : len(out)-1]
	}
	w := min(m.w-4, 60)
	var menu []string
	for i, it := range items {
		l := "  " + ink(t.blue).Render(it.icon) + "  " + ink(t.fg).Render(it.label)
		r := ink(t.ghost).Render(it.about) + "  " + ink(t.lamp).Bold(true).Render(pretty(it.key)) + "  "
		if i == m.menu {
			l = ink(t.lamp).Render("▌") + " " + ink(t.lamp).Render(it.icon) + "  " + ink(t.fg).Bold(true).Render(it.label)
			menu = append(menu, on(t.s2, sides(l, r, w)))
		} else {
			menu = append(menu, sides(l, r, w))
		}
		if gap > 0 {
			menu = append(menu, "")
		}
	}
	return append(out, m.center(menu, w)...)
}

// wordmark stands on the shore below the lighthouse: dim, and lit letter by letter as the beam passes over it.
func (m *model) wordmark(name string) string {
	t := m.t
	left := max((m.w-len(name)*2+1)/2, 0)
	a := 2 * math.Pi * m.clock() / 5
	var b strings.Builder
	b.WriteString(strings.Repeat(" ", left))
	for i, r := range name {
		x := float64(left+2*i-m.w/2) / float64(len(name)) // -1 to 1 from the lamp
		// the beam swings right to left past the viewer (sin > 0): it is over x where cos a = x
		near := math.Cos(a) - x
		v := math.Exp(-near*near*5) * max(math.Sin(a), 0)
		b.WriteString(ink(mix(mix(t.fg, t.mute, .55), t.lamp, min(v*1.25, 1))).Bold(true).Render(string(r)) + " ")
	}
	return b.String()
}

// clock drives the lighthouse; without motion it stands where the beam lies flat.
func (m *model) clock() float64 {
	if m.cfg.Still {
		return .25
	}
	return time.Since(m.began).Seconds()
}

// ---- a review under way

func (m *model) liveView() []string {
	t := m.t
	steps := m.steps[max(0, len(m.steps)-max(1, m.h-8)):] // the last ones that fit: the current step stays in sight
	need := len(steps) + 12
	var out []string
	if m.h-1-need >= sceneRows {
		out = make([]string, min((m.h-1-need-sceneRows)/3, 4))
		out = append(out, t.scene(m.w, m.clock())...)
	}
	out = append(out, "")
	w := min(m.w-4, 72)
	head := "Reviewing "
	if m.full {
		head = "Reviewing all of "
	}
	ls := []string{sides(ink(t.fg).Bold(true).Render(head)+ink(t.mute).Render(what(m.scope, m.host.Against)), ink(t.lamp).Bold(true).Render(clock(time.Since(m.runAt))), w)}
	if m.reads != "" {
		ls = append(ls, "", m.mode(m.partly)+"  "+ink(t.mute).Render(m.reads))
	}
	ls = append(ls, "")
	for i, s := range steps {
		if i < len(steps)-1 {
			ls = append(ls, sides(ink(t.green).Render(m.ic.ok)+"  "+ink(t.mute).Render(s.text), ink(t.ghost).Render(clock(s.took)), w))
			continue
		}
		frame := []rune("⠋⠙⠹⠸⠼⠴⠦⠧⠇⠏")
		ls = append(ls, sides(ink(t.lamp).Render(string(frame[int(time.Since(m.began)/(90*time.Millisecond))%len(frame)]))+"  "+ink(t.fg).Bold(true).Render(s.text), ink(t.lamp).Render(clock(time.Since(m.stepAt))), w))
	}
	if len(m.files) == 0 {
		return append(out, m.center(ls, w)...)
	}
	add, del := 0, 0
	names := ""
	for i, f := range m.files {
		add, del = add+f.Add, del+f.Del
		if i < 24 {
			s := m.file(f.Path) + " " + ink(t.mute).Render(Clean(filepath.Base(f.Path))) + "   "
			names += strings.ReplaceAll(s, " ", "\u00a0") + " "
		}
	}
	if more := len(m.files) - 24; more > 0 {
		names += ink(t.ghost).Render(fmt.Sprintf("and\u00a0%d\u00a0more", more))
	}
	ls = append(ls, "", ink(t.fg).Render(fmt.Sprintf("%d file(s)  ", len(m.files)))+ink(t.green).Render(fmt.Sprintf("+%d ", add))+ink(t.red).Render(fmt.Sprintf("−%d", del)), "")
	return append(out, m.center(append(ls, wrap(names, w)...), w)...)
}

// mode says whether a review reads only what changed.
func (m *model) mode(partly bool) string {
	if partly {
		return m.chip("INCREMENTAL", m.t.bg, m.t.cyan)
	}
	return m.chip("FULL", m.t.bg, m.t.blue)
}

// what is a scope in words.
func what(scope, against string) string {
	switch ref, ok := strings.CutPrefix(scope, "base:"); {
	case ok:
		return "the branch against " + Clean(ref)
	case scope == "uncommitted":
		return "uncommitted work"
	case against != "":
		return "the branch against " + Clean(against)
	}
	return "the branch"
}

func ago(t time.Time) string {
	switch d := time.Since(t); {
	case d < time.Minute:
		return "just now"
	case d < time.Hour:
		return fmt.Sprintf("%d min ago", int(d.Minutes()))
	case d < 48*time.Hour:
		return fmt.Sprintf("%d h ago", int(d.Hours()))
	default:
		return fmt.Sprintf("%d days ago", int(d.Hours()/24))
	}
}

func clock(d time.Duration) string {
	return fmt.Sprintf("%d:%02d", int(d.Seconds())/60, int(d.Seconds())%60)
}

// ---- findings

func (m *model) resultsView(n int) []string {
	if !m.wide() {
		if m.inText {
			return pad(m.window(m.body(), n), "  ")
		}
		return m.list(m.w, n)
	}
	l, r := m.list(m.listWidth(), n), m.window(m.body(), n)
	edge := ink(m.t.s2).Render("│")
	if m.inText {
		edge = ink(m.t.green).Render("▎")
	}
	out := make([]string, n)
	for i := range out {
		if i < len(l) {
			out[i] = l[i]
		}
		out[i] = fit(out[i], m.listWidth()) + " " + edge + "  "
		if i < len(r) {
			out[i] += r[i]
		}
	}
	return out
}

func (m *model) list(w, n int) []string {
	t := m.t
	heads := 0
	for _, r := range m.rows {
		if r.idx == -2 {
			heads++
		}
	}
	airy := len(m.rows)+heads <= n
	var out []string
	m.rowAt = nil
	put := func(row int, s string) { out, m.rowAt = append(out, s), append(m.rowAt, row) }
	for i := m.off; i < len(m.rows) && len(out) < n; i++ {
		r, sel := m.rows[i], i == m.cur
		if r.idx == -2 {
			if airy {
				put(-1, "")
			}
			dir, base := filepath.Split(r.head)
			icon := ink(t.violet).Render(m.ic.follow)
			if r.head != outOfScope {
				icon = m.file(r.head)
			}
			put(i, fit("  "+icon+" "+ink(t.fg).Bold(true).Render(Clean(base))+" "+ink(t.ghost).Render(Clean(strings.TrimSuffix(dir, "/"))), w))
			continue
		}
		icon, title, line := ink(t.lamp).Render(m.ic.files), "Overview", ""
		c := t.fg
		st := lipgloss.NewStyle()
		if r.idx >= 0 {
			f := m.finding(r.idx)
			icon, title, line = ink(t.sev(f.sev())).Render(m.ic.sev(f.sev())), strings.ReplaceAll(oneLine(f.Title), "`", ""), fmt.Sprint(m.line(r.idx))
			switch f.State {
			case Applied, Done, Settled:
				icon, c = ink(t.green).Render(m.ic.ok), t.ghost
			case Skipped:
				icon, c, st = ink(t.ghost).Render(m.ic.skip), t.ghost, st.Strikethrough(true)
			case Open:
				c = mix(t.fg, t.mute, .35)
				if f.fixes() {
					line = ink(t.green).Render(m.ic.fix) + "  " + ink(t.ghost).Render(line)
				}
			}
		}
		if sel {
			c, st = t.fg, st.Bold(true)
		}
		title = m.mark(ansi.Truncate(title, w-13-ansi.StringWidth(line), "…"), st.Foreground(c.lip()))
		s := "    " + icon + "  " + title
		if r.idx < 0 {
			s = "  " + icon + " " + title
		}
		if sel {
			bar := ink(t.lamp)
			if m.inText {
				bar = ink(t.ghost)
			}
			put(i, on(t.s2, sides(bar.Render("▌")+s[1:], ink(t.mute).Render(line)+"  ", w)))
		} else {
			put(i, sides(s, ink(t.ghost).Render(line)+"  ", w))
		}
	}
	return out
}

// mark renders s, what was searched on the lamp's color.
func (m *model) mark(s string, st lipgloss.Style) string {
	if m.query == "" {
		return st.Render(s)
	}
	at := regexp.MustCompile("(?i)" + regexp.QuoteMeta(m.query)).FindStringIndex(s)
	if at == nil {
		return st.Render(s)
	}
	return st.Render(s[:at[0]]) + ink(m.t.bg).Background(m.t.lamp.lip()).Render(s[at[0]:at[1]]) + st.Render(s[at[1]:])
}

func (m *model) window(ls []string, n int) []string {
	ls = ls[min(max(m.scroll, 0), len(ls)):]
	if len(ls) > n {
		ls = append(ls[:n-1:n-1], ink(m.t.lamp).Render("↓ ")+ink(m.t.mute).Render(fmt.Sprintf("%d more lines, ", len(ls)-n+1))+m.cap(m.key("half-down")))
	}
	return ls
}

var span = regexp.MustCompile("`[^`\n]+`|\\*\\*[^*\\s][^*\n]*\\*\\*")

// markdown renders the inline marks of s; each piece on its own, as styles don't nest.
func (m *model) markdown(st lipgloss.Style, s string) string {
	var b strings.Builder
	at := 0
	for _, x := range span.FindAllStringIndex(s, -1) {
		b.WriteString(st.Render(s[at:x[0]]))
		if p := s[x[0]:x[1]]; p[0] == '`' {
			b.WriteString(st.Foreground(m.t.cyan.lip()).Background(m.t.s1.lip()).Render(strings.Trim(p, "`")))
		} else {
			b.WriteString(st.Bold(true).Render(strings.Trim(p, "*")))
		}
		at = x[1]
	}
	return b.String() + st.Render(s[at:])
}

var label = regexp.MustCompile(`^_([^_]+):_ `)

// oneLine is s safe to draw on one line.
func oneLine(s string) string { return strings.Join(strings.Fields(Clean(s)), " ") }

func (m *model) detail(w int) []string {
	t, i := m.t, m.sel()
	tw := min(w, 92) // longer lines read badly
	f := m.finding(i)
	sev := f.sev()
	head := m.chip(m.ic.sev(sev)+" "+strings.ReplaceAll(sev, "follow-up", "out of scope"), t.bg, t.sev(sev))
	switch f.State {
	case Applied, Done:
		head += " " + m.chip(m.ic.ok+" "+map[State]string{Applied: "fixed", Done: "done"}[f.State], t.bg, t.green)
	case Settled:
		head += " " + m.chip(m.ic.ok+" fixed since the last review", t.bg, t.green)
	case Skipped:
		head += " " + m.chip(m.ic.skip+" skipped", t.fg, t.s3)
	case Open:
		if f.Earlier {
			head += " " + m.chip("from an earlier review", t.fg, t.s3)
		}
	}
	dir, base := filepath.Split(Clean(f.Path))
	if dir != "" {
		dir = strings.ReplaceAll(strings.TrimSuffix(dir, "/"), "/", " › ") + " › "
	}
	head += "  " + ink(t.ghost).Render(dir) + ink(t.fg).Render(base) + ink(t.lamp).Render(fmt.Sprintf(":%d", m.line(i)))
	out := []string{head, ""}
	out = append(out, wrap(m.markdown(ink(t.fg).Bold(true), oneLine(f.Title)), tw)...)
	card, fits := m.card(i, w)
	out = append(append(append(out, ""), card...), "")
	for k, part := range strings.Split(Clean(f.Body), "\n```") {
		if k%2 == 1 { // a code block: its language, then the code
			_, code, _ := strings.Cut(part, "\n")
			out = append(append(out, m.code(f.Path, code, w)...), "")
			continue
		}
		for _, p := range strings.Split(strings.Trim(part, "\n"), "\n\n") {
			out = append(append(out, m.paragraph(p, tw)...), "")
		}
	}
	if f.Fix != "" && !fits { // it has no place in the file: to read
		out = append(append(out, ink(t.green).Render(m.ic.fix+"  Suggested"), ""), m.code(f.Path, f.Fix, w)...)
	}
	return out
}

func (m *model) code(path, src string, w int) []string {
	var out []string
	for _, l := range m.highlight("snippet "+path+src, path, strings.Split(strings.Trim(src, "\n"), "\n")) {
		out = append(out, on(m.t.s1, fit("  "+l, w)))
	}
	return out
}

// paragraph is one of a finding's text; one that starts with a label, as in "_Verified:_ ", hangs from it.
func (m *model) paragraph(p string, w int) []string {
	t := m.t
	l := label.FindStringSubmatch(p)
	if l == nil {
		return wrap(m.markdown(ink(t.fg), p), w)
	}
	name, icon, c := l[1], m.ic.bolt, t.amber
	switch {
	case strings.HasPrefix(name, "Verified"):
		name, icon, c = "Verified", m.ic.shield, t.green
	case strings.HasPrefix(name, "Unverified"):
		name, icon, c = "Not verified", m.ic.major, t.red
	}
	var out []string
	for j, s := range wrap(m.markdown(ink(t.mute), p[len(l[0]):]), w-17) {
		k := ""
		if j == 0 {
			k = ink(c).Render(icon + "  " + name)
		}
		out = append(out, fit(k, 17)+s)
	}
	return out
}

func (m *model) overview(w int) []string {
	t := m.t
	n, all := m.handled()
	var out []string
	if n == all && len(m.r.Failed) == 0 {
		why := "every finding is decided"
		switch {
		case all == 0 && slices.ContainsFunc(m.r.Findings, func(f Finding) bool { return f.FollowUp && !f.Old }):
			why = "nothing found in the scope of this change"
		case all == 0:
			why = "nothing found"
		}
		out = append(out, t.scene(w, m.clock())...)
		out = append(out, "", ink(t.green).Bold(true).Render(m.ic.ok+"  Harbor clear")+ink(t.mute).Render("  "+why), "")
	}
	c, fixes := map[string]int{}, 0
	for i := range m.r.Findings {
		if f := m.finding(i); !f.Old {
			c[f.sev()]++
			if f.fixes() && f.State == Open {
				fixes++
			}
		}
	}
	type tile struct {
		icon, name string
		n          int
		c          rgb
	}
	var ts []tile
	for _, s := range []string{"critical", "major", "minor", "nit"} {
		if c[s] > 0 {
			ts = append(ts, tile{m.ic.sev(s), s, c[s], t.sev(s)})
		}
	}
	ts = append(ts, tile{m.ic.fix, "fix ready", fixes, t.green}, tile{m.ic.follow, "out of scope", c["follow-up"], t.violet})
	const gap = 2
	tw := (min(w, 92) - gap*(len(ts)-1)) / len(ts)
	lines := make([]string, 4)
	for i, x := range ts {
		if i > 0 {
			for j := range lines {
				lines[j] += strings.Repeat(" ", gap)
			}
		}
		lines[0] += ink(x.c).Render(strings.Repeat("▄", tw))
		lines[1] += on(t.s1, fit("  "+ink(x.c).Render(x.icon)+"  "+ink(t.fg).Bold(true).Render(fmt.Sprint(x.n)), tw))
		lines[2] += on(t.s1, fit("  "+ink(t.mute).Render(x.name), tw))
		lines[3] += ink(t.s1).Render(strings.Repeat("▀", tw))
	}
	out = append(append(out, lines...), "")
	for _, p := range strings.Split(Clean(m.r.Summary), "\n\n") {
		out = append(append(out, wrap(m.markdown(ink(t.fg), p), min(w, 92))...), "")
	}
	fact := func(c rgb, icon, s string) {
		for i, l := range wrap(ink(t.mute).Render(s), min(w, 92)-3) {
			if i > 0 {
				icon = " "
			}
			out = append(out, ink(c).Render(fit(icon, 1))+"  "+l)
		}
	}
	if len(m.r.Failed) > 0 {
		fact(t.red, m.ic.major, "Not reviewed, too large or their part failed: "+Clean(strings.Join(m.r.Failed, ", ")))
	}
	if n := m.r.Settled(); n > 0 {
		fact(t.green, m.ic.ok, fmt.Sprintf("%d earlier finding(s) fixed since the last review", n))
	}
	read := fmt.Sprintf("%s for %d file(s)", clock(m.r.Took), m.r.Files)
	if m.r.Incremental && m.r.Read == 0 {
		read = fmt.Sprintf("nothing new to read since the review before, in %d file(s)", m.r.Files)
	} else if m.r.Incremental {
		read = fmt.Sprintf("%s, read the %d file(s) that changed since the review before, of %d", clock(m.r.Took), m.r.Read, m.r.Files)
	}
	fact(t.blue, m.ic.clock, read)
	if s, _, _ := strings.Cut(m.r.Stats, "\n"); s != "" {
		fact(t.blue, m.ic.bot, Clean(s))
	}
	return out
}

// ---- keys and command line

func (m *model) keysView(n int) []string {
	t := m.t
	w := min(m.w-4, 84)
	var ls []string
	at, group := 0, ""
	for i, a := range actions {
		if a.group != group {
			if group = a.group; i > 0 {
				ls = append(ls, "")
			}
			ls = append(ls, "  "+ink(t.lamp).Bold(true).Render(a.group))
		}
		caps := ""
		for _, k := range m.cfg.of(a.name) {
			caps += m.cap(k) + " "
		}
		if caps == "" {
			caps = ink(t.red).Render("no key ")
		}
		if _, own := m.cfg.Keys[a.name]; own {
			caps += ink(t.lamp).Render(m.ic.edit)
		}
		s := "    " + fit(caps, 14) + fit(ink(t.fg).Render(a.name), 14) + ink(t.mute).Render(a.what)
		if i == m.keyCur {
			at = len(ls)
			s = on(t.s2, fit(ink(t.lamp).Render("▌")+s[1:], w))
		}
		ls = append(ls, s)
	}
	from := min(max(at-n/2, 0), max(len(ls)-n, 0))
	return m.center(ls[from:min(from+n, len(ls))], w)
}

func (m *model) recording() []string {
	t, a := m.t, actions[m.keyCur]
	k := ink(t.ghost).Render("press the keys, one or several")
	seq := strings.Join(m.record, " ")
	if seq != "" {
		k = m.cap(seq)
		if err := usable(seq); err != nil {
			k += "  " + ink(t.red).Render(err.Error())
		} else if o := m.cfg.owner(seq, a.name); o != "" {
			k += "  " + ink(t.amber).Render("takes it from "+o)
		}
	}
	return m.box("Key for "+a.name, []string{"", "  " + k, "", "  " + m.cap("enter") + ink(t.mute).Render(" save   ") + m.cap("esc") + ink(t.mute).Render(" cancel"), ""}, min(m.w-4, 62))
}

func (m *model) cmdline() []string {
	t := m.t
	w := min(m.w-4, 66)
	m.input.SetWidth(w - 10)
	ls := []string{" " + ink(t.lamp).Bold(true).Render("❯") + " " + m.input.View()}
	cs := m.complete()
	if len(cs) > 0 {
		ls = append(ls, ink(t.s3).Render(strings.Repeat("─", w-2)))
	}
	from := max(m.pick-7, 0)
	for i := from; i < min(from+8, len(cs)); i++ {
		s := "  " + fit(ink(t.blue).Render(cs[i].name), 14) + ink(t.mute).Render(cs[i].what)
		if i == m.pick {
			s = on(t.s3, fit(ink(t.lamp).Render("▌")+s[1:], w-2))
		}
		ls = append(ls, s)
	}
	if len(cs) > 8 {
		ls = append(ls, ink(t.ghost).Render(fmt.Sprintf("  %d in all, tab moves", len(cs))))
	}
	return m.box(m.ic.keys+"  Command", ls, w)
}
