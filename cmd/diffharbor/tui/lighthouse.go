package tui

import (
	"math"
	"strings"

	"charm.land/lipgloss/v2"
)

// The lighthouse of the "Reviewing" comment (internal/assets/lighthouse.go), drawn for a terminal: the same tower and
// sea, the beam as light on the background, two pixels a cell (▀).

var tower = []string{
	"         ",
	"    _    ",
	"   /^\\   ",
	"  |[ ]|  ",
	" [=====] ",
	"  |   |  ",
	"  |###|  ",
	"  |   |  ",
	"  |###|  ",
	"  |   |  ",
	" /     \\ ",
}

const (
	lampRow   = 3
	sceneRows = 13
)

// light is how bright the sky is at column x, height y (in rows), the lamp turned by a.
func light(x, y, a float64, w int) float64 {
	c, reach := float64(w/2), float64(w/2-3)
	dx, dy := x-c, y-(lampRow+.5)
	v := (.22 + .5*max(math.Sin(a), 0)) * math.Exp(-(dx*dx/26 + dy*dy/4)) // the glow round the lamp
	for age, weight := range []float64{1, .55, .3, .14} {                 // the beam, then its trail
		cos := math.Cos(a - float64(age)*.16)
		d := math.Abs(dx) - 2
		if dx*cos <= 0 || d < 0 {
			continue
		}
		far := d / (reach * math.Abs(cos))
		if far >= 1 {
			continue
		}
		half := .45 + 4.6*d/reach
		if dy > 0 {
			half = .45 + 3*d/reach
		}
		if e := math.Abs(dy) / half; e < 1 {
			v = max(v, weight*(1-e*e)*(1-.7*d/reach)*math.Sqrt(1-far))
		}
	}
	return min(v, 1)
}

// star scatters the sky's points: 0 to 199, always the same for a place.
func star(x, r int) int {
	h := uint32(x*374761393 + r*668265263) //nolint:gosec // a hash: it wraps
	h = (h ^ h>>13) * 1274126177
	return int((h ^ h>>16) % 200)
}

// scene is the lighthouse at time s, in seconds: sceneRows lines of w cells.
func (t theme) scene(w int, s float64) []string {
	a := 2 * math.Pi * s / 5
	c := w / 2
	left := c - len(tower[0])/2
	glow := func(v float64) rgb { return mix(t.bg, t.lamp, math.Round(v*.72*40)/40) }
	lit := func(st lipgloss.Style, c rgb) lipgloss.Style {
		if c == t.bg {
			return st
		}
		return st.Background(c.lip())
	}
	var out []string
	for r := range tower {
		var b strings.Builder
		for x := range w {
			up, lo := light(float64(x), float64(r)+.25, a, w), light(float64(x), float64(r)+.75, a, w)
			ch := " "
			if k := x - left; k >= 0 && k < len(tower[r]) {
				ch = tower[r][k : k+1]
			}
			mid := glow((up + lo) / 2)
			switch h := star(x, r); {
			case r == lampRow && x == c:
				p, on := "o", t.mute
				if sin := math.Sin(a); sin > .3 {
					p, on = "@", t.lamp
				} else if sin > -.5 {
					p, on = "*", t.lamp
				}
				b.WriteString(lit(ink(on).Bold(true), mid).Render(p))
			case ch != " ":
				col := mix(t.fg, t.mute, float64(r)/float64(len(tower)))
				if ch == "#" {
					col = mix(t.lamp, t.mute, .35)
				}
				b.WriteString(lit(ink(col), mid).Render(ch))
			case h < 3 && up < .12 && r < 8 && (x < left || x > left+9): // stars, each with its own twinkle
				tw := .5 + .5*math.Sin(s*1.7+float64(x))
				b.WriteString(lit(ink(mix(t.ghost, t.fg, tw*.6)), mid).Render("·"))
			case glow(up) == t.bg && glow(lo) == t.bg:
				b.WriteByte(' ')
			default:
				b.WriteString(lipgloss.NewStyle().Foreground(glow(up).lip()).Background(glow(lo).lip()).Render("▀"))
			}
		}
		out = append(out, b.String())
	}
	for r := range 2 { // the sea: the nearer row drifts the other way
		var b strings.Builder
		drift, sea := int(s*2.7), t.blue
		if r == 1 {
			drift, sea = -drift, mix(t.blue, t.bg, .4)
		}
		for x := range w {
			ch := string("~-~^~--~"[((x+drift)%8+8)%8])
			edge := min(1, float64(min(x, w-1-x))/float64(max(w/6, 1))) // fades out to the sides
			col := mix(sea, t.lamp, light(float64(x), lampRow+.5, a, w)*.9)
			if foot := " /_______\\ "; r == 0 && x >= left-1 && x-left+1 < len(foot) && foot[x-left+1] != ' ' {
				ch, col, edge = foot[x-left+1:x-left+2], t.mute, 1
			}
			b.WriteString(ink(mix(t.bg, col, .15+.85*edge)).Render(ch))
		}
		out = append(out, b.String())
	}
	return out
}
