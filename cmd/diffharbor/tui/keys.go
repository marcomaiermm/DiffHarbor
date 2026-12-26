package tui

import (
	"diffharbor/internal/proc"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

// action is something a key does. A key is one stroke or several, "g g". The names are the config file's.
type action struct {
	name, what, group string
	def               []string
}

var actions = []action{
	{"down", "down (5j goes five)", "Move", []string{"j"}},
	{"up", "up", "Move", []string{"k"}},
	{"top", "first", "Move", []string{"g g"}},
	{"bottom", "last", "Move", []string{"G"}},
	{"next-file", "next file", "Move", []string{"}"}},
	{"prev-file", "previous file", "Move", []string{"{"}},
	{"next-open", "next open finding", "Move", []string{"tab"}},
	{"focus", "into the text, j and k scroll it", "Move", []string{"l"}},
	{"back", "back to the list", "Move", []string{"h"}},
	{"half-down", "scroll half a page down", "Move", []string{"ctrl+d"}},
	{"half-up", "scroll half a page up", "Move", []string{"ctrl+u"}},
	{"page-down", "scroll a page down", "Move", []string{"ctrl+f", "space"}},
	{"page-up", "scroll a page up", "Move", []string{"ctrl+b"}},
	{"search", "search", "Find", []string{"/"}},
	{"next-match", "next match", "Find", []string{"n"}},
	{"prev-match", "previous match", "Find", []string{"N"}},
	{"filter", "all, open ones, no nits", "Find", []string{"f"}},
	{"command", "command line, :q quits", "Find", []string{":"}},
	{"apply", "apply the fix to the file", "Decide", []string{"a"}},
	{"done", "done, you took care of it", "Decide", []string{"d"}},
	{"skip", "skip, wrong or not worth it", "Decide", []string{"x"}},
	{"undo", "undo, takes an applied fix back", "Decide", []string{"u"}},
	{"edit", "open in your editor", "Decide", []string{"e"}},
	{"copy", "copy as a prompt for your agent", "Decide", []string{"y"}},
	{"copy-all", "copy all open ones as one prompt", "Decide", []string{"Y"}},
	{"again", "review again, only what changed", "Other", []string{"R"}},
	{"keys", "these keys", "Other", []string{"?"}},
	{"quit", "quit", "Other", []string{"q", "Z Z"}},
}

// fixed keys always work and can't be taken, so nobody locks themselves out.
var fixedKeys = map[string]string{
	"down": "down", "up": "up", "right": "focus", "enter": "focus", "left": "back", "esc": "back",
	"home": "top", "end": "bottom", "pgdown": "page-down", "pgup": "page-up", "ctrl+c": "quit",
}

// config is ui.json. Keys holds only what differs from the defaults: new defaults reach everyone else.
type config struct {
	Still bool                `json:"still,omitempty"` // no animation
	Icons string              `json:"icons,omitempty"` // nerd or plain
	Keys  map[string][]string `json:"keys,omitempty"`
}

func configFile() (string, error) {
	d, err := os.UserConfigDir()
	return filepath.Join(d, "diffharbor", "ui.json"), err
}

// loadConfig reads ui.json. One that is broken or contradicts itself is not used, and the error says why.
func loadConfig() (config, error) {
	c := config{Icons: "nerd", Keys: map[string][]string{}}
	f, err := configFile()
	if err != nil {
		return c, err
	}
	b, err := os.ReadFile(f) //nolint:gosec // our config dir
	if errors.Is(err, fs.ErrNotExist) {
		return c, nil
	}
	if err != nil {
		return c, err
	}
	got := config{Icons: c.Icons} // a map of its own: a refused file leaves c alone
	if err := json.Unmarshal(b, &got); err != nil {
		return c, err
	}
	if got.Icons != "nerd" && got.Icons != "plain" {
		return c, fmt.Errorf("icons %q: want nerd or plain", got.Icons)
	}
	if got.Keys == nil {
		got.Keys = map[string][]string{}
	}
	for name, ks := range got.Keys {
		if !slices.ContainsFunc(actions, func(a action) bool { return a.name == name }) {
			return c, fmt.Errorf("no action %q", name)
		}
		for i, k := range ks {
			if err := usable(k); err != nil {
				return c, err
			}
			if o := got.owner(k, name); o != "" {
				return c, fmt.Errorf("%s is on %s and %s", k, name, o)
			}
			if j := slices.IndexFunc(ks[:i], func(o string) bool { return clash(o, k) }); j >= 0 {
				return c, fmt.Errorf("%s has %s and %s: only the shorter one could be typed", name, ks[j], k)
			}
		}
	}
	return got, nil
}

// save writes ui.json, but not over one that loadConfig refused: its other keys would be lost.
func (c config) save() error {
	if _, err := loadConfig(); err != nil {
		return fmt.Errorf("ui.json has to be fixed first: %w", err)
	}
	f, err := configFile()
	if err != nil {
		return err
	}
	b, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return err
	}
	return proc.WriteAtomic(f, append(b, '\n'))
}

func (c config) of(name string) []string {
	if ks, ok := c.Keys[name]; ok {
		return ks
	}
	for _, a := range actions {
		if a.name == name {
			return a.def
		}
	}
	return nil
}

// named reports whether k is one key's name, not strokes to type one after the other.
func named(k string) bool {
	return fixedKeys[k] != "" || slices.Contains([]string{"space", "tab", "backspace", "delete", "insert"}, k) || functionKey.MatchString(k)
}

var functionKey = regexp.MustCompile(`^f[1-9][0-9]?$`)

// clash reports whether two keys can't both be typed: the same, or one the start of the other.
func clash(a, b string) bool {
	return a == b || strings.HasPrefix(a, b+" ") || strings.HasPrefix(b, a+" ")
}

// usable reports why k can't be bound.
func usable(k string) error {
	first, _, _ := strings.Cut(k, " ")
	if k == "" || k != strings.Join(strings.Fields(k), " ") {
		return fmt.Errorf("the key %q: want strokes with one space between them", k)
	}
	if len(first) == 1 && first[0] >= '0' && first[0] <= '9' {
		return errors.New("digits are counts, as in 5j")
	}
	for _, s := range strings.Fields(k) {
		if fixedKeys[s] != "" {
			return fmt.Errorf("%s always stays what it is", pretty(s))
		}
		if len([]rune(s)) > 1 && !named(s) && !strings.Contains(s, "+") {
			return fmt.Errorf("%q is no key: want strokes with a space between them, as in g g", s)
		}
	}
	return nil
}

// owner is the name of an action, other than the one called not, that has a key clashing with k; "" for none.
func (c config) owner(k, not string) string {
	for _, a := range actions {
		if a.name == not {
			continue
		}
		for _, o := range c.of(a.name) {
			if clash(o, k) {
				return a.name
			}
		}
	}
	return ""
}

// bind gives name the key k, alone or with those it has, and takes it from the action that had it.
func (c config) bind(name, k string, add bool) {
	for o := c.owner(k, name); o != ""; o = c.owner(k, name) {
		c.Keys[o] = slices.DeleteFunc(slices.Clone(c.of(o)), func(x string) bool { return clash(x, k) })
	}
	ks := []string{k}
	if add {
		ks = append(slices.DeleteFunc(slices.Clone(c.of(name)), func(x string) bool { return clash(x, k) }), k)
	}
	c.Keys[name] = ks
}

// find is the action of the strokes typed so far; more: they start a longer key.
func (c config) find(seq string) (name string, more bool) {
	if n := fixedKeys[seq]; n != "" {
		return n, false
	}
	for _, a := range actions {
		for _, k := range c.of(a.name) {
			if k == seq {
				return a.name, false
			}
			more = more || strings.HasPrefix(k, seq+" ")
		}
	}
	return "", more
}

// pretty is a key as people write it: gg, ^D, ␣.
func pretty(k string) string {
	var b strings.Builder
	for _, s := range strings.Fields(k) {
		if c, ok := strings.CutPrefix(s, "ctrl+"); ok {
			s = "^" + strings.ToUpper(c)
		}
		switch s {
		case "space":
			s = "␣"
		case "tab":
			s = "⇥"
		case "enter":
			s = "⏎"
		}
		b.WriteString(s)
	}
	return b.String()
}
