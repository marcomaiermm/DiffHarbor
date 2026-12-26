package tui

import (
	"fmt"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"charm.land/lipgloss/v2"
	"github.com/alecthomas/chroma/v2"
	"github.com/alecthomas/chroma/v2/lexers"
	"github.com/charmbracelet/x/ansi"
)

// colored is lines and what they look like in color.
type colored struct{ src, out []string }

// highlight is lines of the file path in color, kept as slot until they change.
func (m *model) highlight(slot, path string, lines []string) []string {
	if c, ok := m.colored[slot]; ok && slices.Equal(c.src, lines) {
		return c.out
	}
	out := m.color(path, strings.ReplaceAll(Clean(strings.Join(lines, "\n")), "\t", "    "))
	m.colored[slot] = colored{lines, out}
	return out
}

func (m *model) color(path, src string) []string {
	t := m.t
	lex := lexers.Match(path)
	if lex == nil {
		return strings.Split(src, "\n")
	}
	it, err := chroma.Coalesce(lex).Tokenise(nil, src)
	if err != nil {
		return strings.Split(src, "\n")
	}
	var out []string
	for _, l := range chroma.SplitTokensIntoLines(it.Tokens()) {
		var b strings.Builder
		for _, k := range l {
			v := strings.TrimRight(k.Value, "\n")
			if v == "" {
				continue
			}
			c := t.fg
			switch y := k.Type; {
			case y.InCategory(chroma.Comment):
				c = t.ghost
			case y == chroma.KeywordType || y == chroma.NameClass:
				c = t.cyan
			case y.InCategory(chroma.Keyword):
				c = t.violet
			case y.InSubCategory(chroma.LiteralString):
				c = t.green
			case y.InCategory(chroma.Literal):
				c = t.amber
			case y.InSubCategory(chroma.NameFunction), y == chroma.NameBuiltin:
				c = t.blue
			case y.InCategory(chroma.Operator), y.InCategory(chroma.Punctuation):
				c = t.mute
			}
			b.WriteString(ink(c).Render(v))
		}
		out = append(out, b.String())
	}
	return out
}

var (
	scopeLine = regexp.MustCompile(`^(func|def|class|export|type)\b`)
	heading   = regexp.MustCompile(`^#+ `)
)

// scopeOf is what a line that opens a scope looks like in the file path.
func scopeOf(path string) *regexp.Regexp {
	if ext := filepath.Ext(path); ext == ".md" || ext == ".mdx" { // elsewhere "# " is a comment
		return heading
	}
	return scopeLine
}

// card is the place in the file, as a diff while a fix waits. fits: the fix, if there is one, is in it.
func (m *model) card(i, w int) (out []string, fits bool) {
	t, f := m.t, m.finding(i)
	m.seen.line = 0
	raw, err := m.source(f.Path)
	if err != nil {
		return []string{ink(t.mute).Render("The file is gone.")}, false
	}
	ls := m.highlight("file "+f.Path, f.Path, raw)
	from, n := min(max(m.line(i), 1), len(raw))-1, 1
	var add []string // the fix's lines, in color
	if f.fixes() {
		old, now, at := f.Existing, f.Fix, 0
		if f.State == Applied {
			old, now, at = now, old, m.fixAt(i)
		}
		if p, err := m.place(i, raw, old, now, at); err == nil {
			fits = true
			if at == 0 {
				m.seen.idx, m.seen.line = i, p.from+1
			}
			pre, post := 0, 0 // only the lines that differ
			for n = p.to - p.from; pre < n && pre < len(p.lines) && raw[p.from+pre] == p.lines[pre]; {
				pre++
			}
			for post < n-pre && post < len(p.lines)-pre && raw[p.to-1-post] == p.lines[len(p.lines)-1-post] {
				post++
			}
			from, n = p.from+pre, n-pre-post
			if f.State != Applied {
				add = m.highlight("fix "+f.Path, f.Path, p.lines)
				add = add[min(pre, len(add)):max(min(len(p.lines)-post, len(add)), min(pre, len(add)))]
			}
		}
	}

	tag := ""
	switch {
	case f.State == Applied:
		tag = ink(t.green).Render(m.ic.ok + " fix applied")
	case fits:
		tag = ink(t.green).Render(m.ic.fix + " fix ready")
	case f.fixes() && f.State == Open:
		tag = ink(t.amber).Render("the code changed")
	}
	scope, opens := "", scopeOf(f.Path)
	for k := min(from, len(raw)-1); k >= 0; k-- {
		if opens.MatchString(raw[k]) {
			scope = strings.TrimRight(Clean(raw[k]), " {")
			break
		}
	}
	head := " " + m.file(f.Path) + " " + ink(t.fg).Bold(true).Render(Clean(filepath.Base(f.Path))) + "  " + ink(t.mute).Render(ansi.Truncate(scope, max(w-ansi.StringWidth(filepath.Base(f.Path))-22, 0), "…"))
	out = []string{ink(t.s2).Render(strings.Repeat("▄", w)), on(t.s2, sides(head, tag+"  ", w))}

	line := func(no, sign, s string, c, bg rgb, whole bool) {
		rows, in := []string{ansi.Truncate(s, w-10, "…")}, 0
		if whole { // the lines it is about are shown to their end
			p := ansi.Strip(s)
			in = min(len(p)-len(strings.TrimLeft(p, " ")), w/3)
			rows = strings.Split(lipgloss.Wrap(s, w-10, " "), "\n")
		}
		for j, r := range rows {
			if j > 0 {
				no, sign, r = "", " ", strings.Repeat(" ", in+4)+strings.TrimLeft(r, " ")
			}
			out = append(out, on(bg, fit(ink(c).Render(fmt.Sprintf("%5s %s ", no, sign))+r, w)))
		}
	}
	added := func() {
		for _, s := range add {
			line("", "+", s, t.green, mix(t.s1, t.green, .16), true)
		}
	}
	if from+n == 0 { // above the first line
		added()
	}
	for k := max(from-3, 0); k < min(from+n+3, len(ls)); k++ {
		no := fmt.Sprint(k + 1)
		switch in := k >= from && k < from+n; {
		case in && fits && f.State != Applied:
			line(no, "-", ls[k], t.red, mix(t.s1, t.red, .16), true)
		case in && f.State == Applied:
			line(no, "+", ls[k], t.green, mix(t.s1, t.green, .13), true)
		case in:
			line(no, "▎", ls[k], t.lamp, mix(t.s1, t.lamp, .14), true)
		default:
			line(no, " ", ls[k], t.ghost, t.s1, false)
		}
		if k == from+n-1 {
			added()
		}
	}
	return append(out, ink(t.s1).Render(strings.Repeat("▀", w))), fits
}
