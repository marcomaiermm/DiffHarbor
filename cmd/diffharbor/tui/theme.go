package tui

import (
	"fmt"
	"image/color"
	"path/filepath"
	"strings"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
)

type rgb [3]uint8

func hex(s string) rgb {
	var c rgb
	_, _ = fmt.Sscanf(s, "#%02x%02x%02x", &c[0], &c[1], &c[2])
	return c
}

func fromColor(c color.Color) rgb {
	r, g, b, _ := c.RGBA()
	return rgb{uint8(r >> 8), uint8(g >> 8), uint8(b >> 8)} //nolint:gosec // 16 bits each
}

func (c rgb) lip() color.Color { return color.RGBA{c[0], c[1], c[2], 255} }

func mix(a, b rgb, t float64) rgb {
	var c rgb
	for i := range c {
		c[i] = uint8(float64(a[i])*(1-t) + float64(b[i])*t)
	}
	return c
}

// theme is made from the terminal's own background and foreground: the surfaces are tints of them, so the screen
// belongs to the user's color scheme, dark or light. The signal colors are DiffHarbor's: lamp and water of the logo.
type theme struct {
	bg, fg, s1, s2, s3, mute, ghost             rgb
	lamp, blue, cyan, amber, red, green, violet rgb
}

func newTheme(bg, fg rgb) theme {
	lum := 0.2126*float64(bg[0]) + 0.7152*float64(bg[1]) + 0.0722*float64(bg[2])
	t := theme{bg: bg, fg: fg, lamp: hex("#e0af68"), blue: hex("#7aa2f7"), cyan: hex("#7dcfff"), amber: hex("#ff9e64"), red: hex("#f7768e"), green: hex("#9ece6a"), violet: hex("#bb9af7")}
	if lum > 128 {
		t.lamp, t.blue, t.cyan, t.amber, t.red, t.green, t.violet = hex("#8c6c3e"), hex("#1f5fc4"), hex("#0f6b8a"), hex("#b15c00"), hex("#c4314b"), hex("#3f7d20"), hex("#7c3aed")
	}
	t.s1, t.s2, t.s3 = mix(bg, fg, .045), mix(bg, fg, .09), mix(bg, fg, .17)
	t.mute, t.ghost = mix(fg, bg, .38), mix(fg, bg, .66)
	return t
}

func ink(c rgb) lipgloss.Style { return lipgloss.NewStyle().Foreground(c.lip()) }

// on lays s on c: a style inside it that ends gives c back, not the terminal's background.
func on(c rgb, s string) string {
	set := fmt.Sprintf("\x1b[48;2;%d;%d;%dm", c[0], c[1], c[2])
	return set + strings.ReplaceAll(strings.ReplaceAll(s, "\x1b[0m", "\x1b[m"), "\x1b[m", "\x1b[m"+set) + "\x1b[m"
}

func fit(s string, w int) string {
	s = ansi.Truncate(s, w, "…")
	return s + strings.Repeat(" ", max(w-ansi.StringWidth(s), 0))
}

func sides(l, r string, w int) string {
	return fit(l, w-ansi.StringWidth(r)) + r
}

func wrap(s string, w int) []string { return strings.Split(lipgloss.Wrap(s, max(w, 8), ""), "\n") }

// icons: Nerd Font glyphs, or plain ones every font has.
type iconSet struct {
	critical, major, minor, nit, follow, ok, skip                                             string
	branch, edit, copy, fix, shield, bolt, clock, coin, bot, files, keys, search, anchor, dot string
	capL, capR                                                                                string
}

var nerd = iconSet{
	critical: "\uf490", major: "\uf421", minor: "\uf449", nit: "\uf444", follow: "\uf41b", ok: "\uf49e", skip: "\uf468",
	branch: "\ue725", edit: "\uf448", copy: "\uf4bb", fix: "\uf0ad", shield: "\uf49c", bolt: "\uf0e7", clock: "\uf43a", coin: "\uf155",
	bot: "\uee0d", files: "\uf4d2", keys: "\uf11c", search: "\uf422", anchor: "\uf13d", dot: "\uf444", capL: "\ue0b6", capR: "\ue0b4",
}

var plainIcons = iconSet{
	critical: "▲", major: "◆", minor: "●", nit: "·", follow: "○", ok: "✓", skip: "–",
	branch: "⎇", edit: "✎", copy: "⧉", fix: "✦", shield: "✓", bolt: "!", clock: "◷", coin: "$",
	bot: "◇", files: "≡", keys: "⌨", search: "/", anchor: "◆", dot: "•",
}

func (t theme) sev(s string) rgb {
	switch s {
	case "critical":
		return t.red
	case "major":
		return t.amber
	case "minor":
		return t.blue
	case "follow-up":
		return t.violet
	}
	return t.mute
}

func (i iconSet) sev(s string) string {
	switch s {
	case "critical":
		return i.critical
	case "major":
		return i.major
	case "minor":
		return i.minor
	case "follow-up":
		return i.follow
	}
	return i.nit
}

// file is the icon of a file by its name, in its language's color.
func (m *model) file(path string) string {
	t := m.t
	if m.cfg.Icons == "plain" {
		return ink(t.ghost).Render("▪")
	}
	switch base := filepath.Base(path); {
	case base == "go.mod" || base == "go.sum" || strings.HasSuffix(base, ".go"):
		return ink(t.cyan).Render("\ue627")
	case strings.HasSuffix(base, ".md"):
		return ink(t.blue).Render("\ue73e")
	case strings.HasSuffix(base, ".sh"):
		return ink(t.green).Render("\uf489")
	case strings.HasSuffix(base, ".yml"), strings.HasSuffix(base, ".yaml"):
		return ink(t.violet).Render("\ue615")
	}
	return ink(t.mute).Render("\uf15b")
}

// chip is a label on its own color, with round ends where the font has them.
func (m *model) chip(s string, fg, bg rgb) string {
	return ink(bg).Render(m.ic.capL) + m.block(s, fg, bg) + ink(bg).Render(m.ic.capR)
}

func (m *model) block(s string, fg, bg rgb) string {
	if m.ic.capL == "" {
		s = " " + s + " "
	}
	return ink(fg).Background(bg.lip()).Bold(true).Render(s)
}

// cap is a key as it is printed on a keyboard.
func (m *model) cap(k string) string {
	return ink(m.t.fg).Background(m.t.s3.lip()).Bold(true).Render(" " + pretty(k) + " ")
}
