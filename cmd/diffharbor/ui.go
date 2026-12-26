package main

import (
	"bytes"
	"context"
	"diffharbor/cmd/diffharbor/tui"
	"diffharbor/internal/review"
	"fmt"
	"io"
	"log"
	"os"
	"regexp"
	"strings"
	"time"

	"charm.land/bubbles/v2/spinner"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/term"
)

// The CLI's looks. Only the terminal's own 16 colors, so its theme decides and light and dark both work. Pipes, CI and
// agents get the plain text: see colored.
var (
	accent = lipgloss.NewStyle().Foreground(lipgloss.Cyan)
	good   = lipgloss.NewStyle().Foreground(lipgloss.Green)
	bad    = lipgloss.NewStyle().Foreground(lipgloss.Red)
	dim    = lipgloss.NewStyle().Faint(true)
	bold   = lipgloss.NewStyle().Bold(true)

	severity = map[string]lipgloss.Style{
		"critical": lipgloss.NewStyle().Foreground(lipgloss.Red).Bold(true),
		"major":    lipgloss.NewStyle().Foreground(lipgloss.Yellow).Bold(true),
		"minor":    lipgloss.NewStyle().Foreground(lipgloss.Cyan),
		"nit":      lipgloss.NewStyle().Faint(true),
	}
)

// title is the line a command's output starts with.
func title(what string) string {
	return accent.Bold(true).Render("◆ DiffHarbor") + " " + dim.Render(what)
}

// step is a line of live's list; it runs until the next one starts.
type step struct {
	text string
	took time.Duration // set when it ended
}

type (
	stepMsg string
	doneMsg struct{ err error }
)

// steps is live's model.
type steps struct {
	title   string
	list    []step
	started time.Time // of the last step
	spin    spinner.Model
	width   int
	done    bool
	err     error
}

func (m steps) Init() tea.Cmd { return m.spin.Tick }

func (m steps) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width = msg.Width
	case stepMsg:
		m.end()
		m.list, m.started = append(m.list, step{text: tui.Clean(string(msg))}), time.Now()
	case doneMsg:
		m.end()
		m.done, m.err = true, msg.err
		return m, tea.Quit
	case spinner.TickMsg:
		var cmd tea.Cmd
		m.spin, cmd = m.spin.Update(msg)
		return m, cmd
	}
	return m, nil
}

func (m *steps) end() {
	if n := len(m.list); n > 0 {
		m.list[n-1].took = time.Since(m.started)
	}
}

func (m steps) View() tea.View {
	var b strings.Builder
	if m.title != "" {
		b.WriteString(m.title + "\n\n")
	}
	for i, s := range m.list {
		mark, took := good.Render("✓"), s.took
		switch last := i == len(m.list)-1; {
		case last && !m.done:
			mark, took = m.spin.View(), time.Since(m.started)
		case last && m.err != nil:
			mark = bad.Render("✗")
		}
		line := "  " + mark + " " + s.text
		if took >= time.Second {
			line += dim.Render("  " + clock(took))
		}
		if m.width > 0 {
			line = lipgloss.NewStyle().MaxWidth(m.width).Render(line) // a wrapped line would break the redraw
		}
		b.WriteString(line + "\n")
	}
	return tea.NewView(b.String())
}

// width is f's columns, 80 when it doesn't tell.
func width(f *os.File) int {
	if w, _, err := term.GetSize(f.Fd()); err == nil && w > 0 {
		return w
	}
	return 80
}

// clock is d as 7s or 3m 07s.
func clock(d time.Duration) string {
	s := int(d.Seconds())
	if s < 60 {
		return fmt.Sprintf("%ds", s)
	}
	return fmt.Sprintf("%dm %02ds", s/60, s%60)
}

// stepWriter makes each log line a step.
type stepWriter struct{ p *tea.Program }

func (w stepWriter) Write(b []byte) (int, error) {
	w.p.Send(stepMsg(bytes.TrimSpace(b)))
	return len(b), nil
}

// live runs work and shows what it logs as a list of steps on stderr, the current one with a spinner and its time.
// Without a terminal the log lines stay as they are.
func live(ctx context.Context, title string, work func() error) error {
	if !colored(os.Stderr) || log.Writer() == io.Discard {
		return work()
	}
	m := steps{title: title, spin: spinner.New(spinner.WithSpinner(spinner.MiniDot), spinner.WithStyle(accent))}
	// No input: Ctrl-C stays a signal, which cancels ctx and so work.
	p := tea.NewProgram(m, tea.WithInput(nil), tea.WithOutput(os.Stderr), tea.WithoutSignalHandler())
	out, flags := log.Writer(), log.Flags()
	log.SetOutput(stepWriter{p})
	log.SetFlags(0)
	defer func() { log.SetOutput(out); log.SetFlags(flags) }()
	res := make(chan error, 1)
	go func() {
		err := work()
		res <- err
		p.Send(doneMsg{err})
	}()
	if _, err := p.Run(); err != nil && ctx.Err() == nil {
		log.SetOutput(out) // the view failed, not the work
		log.Println("display:", err)
	}
	return <-res
}

var mdSpan = regexp.MustCompile("`[^`\n]+`|\\*\\*[^*\\s][^*\n]*\\*\\*")

// markdown is s in st with its inline code and bold text styled; the rest reads well as it is. Each part is rendered
// on its own: a style inside another one would end it.
func markdown(st lipgloss.Style, s string) string {
	var b strings.Builder
	plain := func(s string) {
		for i, l := range strings.Split(s, "\n") { // by line: Render pads the lines of a block to one width
			if i > 0 {
				b.WriteByte('\n')
			}
			if l != "" {
				b.WriteString(st.Render(l))
			}
		}
	}
	at := 0
	for _, m := range mdSpan.FindAllStringIndex(s, -1) {
		plain(s[at:m[0]])
		if span := s[m[0]:m[1]]; span[0] == '`' {
			b.WriteString(st.Foreground(lipgloss.Cyan).Render(strings.Trim(span, "`")))
		} else {
			b.WriteString(st.Bold(true).Render(strings.Trim(span, "*")))
		}
		at = m[1]
	}
	plain(s[at:])
	return b.String()
}

// bar is s wrapped to width behind a bar in st's color.
func bar(st lipgloss.Style, s string, width int) string {
	s = lipgloss.Wrap(strings.TrimRight(s, "\n"), max(width-4, 20), "")
	return indent(s, "  "+st.Render("│")+" ")
}

// showPretty is show's text for a terminal: the same content and order.
func showPretty(w io.Writer, r review.Result, settled, width int) error {
	r = cleaned(r)
	width = min(width, 100) // longer lines read badly
	var b strings.Builder
	b.WriteString("\n")
	if r.Summary != "" {
		b.WriteString(lipgloss.Wrap(markdown(lipgloss.NewStyle(), r.Summary), width, "") + "\n")
	}
	item := func(c review.Comment, st lipgloss.Style, label string) {
		head := st.Render("● "+label) + dim.Render(fmt.Sprintf("  :%d", c.Line))
		if c.Earlier {
			head += dim.Render("  earlier")
		}
		b.WriteString("\n  " + head + "\n" + bar(st, markdown(bold, c.Title), width))
		if c.Body != "" {
			b.WriteString(bar(st, markdown(lipgloss.NewStyle(), c.Body), width))
		}
		if c.Fix != "" { // unwrapped: code to copy
			b.WriteString(indent(dim.Render("fix"), "  "+st.Render("│")+" "))
			for l := range strings.Lines(strings.TrimRight(c.Fix, "\n") + "\n") {
				b.WriteString("  " + st.Render("│") + " " + good.TabWidth(lipgloss.NoTabConversion).Render("+ "+strings.TrimRight(l, "\n")) + "\n")
			}
		}
	}
	path := func(p string) { b.WriteString("\n" + bold.Render(p) + "\n") }
	cs := byFile(r.Comments)
	for i, c := range cs {
		if i == 0 || c.Path != cs[i-1].Path {
			path(c.Path)
		}
		item(c, severity[c.Severity], c.Severity)
	}
	if len(r.FollowUps) > 0 {
		b.WriteString("\n" + dim.Render("Out of scope, for an issue of its own") + "\n")
	}
	for i, c := range r.FollowUps {
		if i == 0 || c.Path != r.FollowUps[i-1].Path {
			path(c.Path)
		}
		item(c, dim, "follow-up")
	}
	b.WriteString("\n")
	if len(r.Failed) > 0 {
		b.WriteString(bad.Render("✗ Not reviewed, the review of their part failed: ") + strings.Join(r.Failed, ", ") + "\n")
	}
	if len(cs) == 0 {
		b.WriteString(good.Render("✓") + " No findings.\n")
	} else {
		var n []string
		for _, s := range counts(cs) {
			n = append(n, severity[s.severity].Render(s.String()))
		}
		b.WriteString(fmt.Sprintf("%d finding(s)  ", len(cs)) + strings.Join(n, dim.Render(" · ")) + "\n")
	}
	if settled > 0 {
		b.WriteString(good.Render("✓") + fmt.Sprintf(" %d earlier finding(s) fixed\n", settled))
	}
	_, err := lipgloss.Fprint(w, b.String())
	return err
}
