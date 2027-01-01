package review

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"strings"

	"go.yaml.in/yaml/v3"
)

// SettingsFiles are the names of a repo's settings, at the root. The first that exists holds alone: merged, a key
// taken out of one file would live on in the other, and nobody could tell a list's origin.
var SettingsFiles = []string{"review.yaml", "review.yml", "review.json"}

// Source is the file the settings came from.
type Source struct {
	Name, Text string   // without any file: review.yaml, ""; with a ReadError the file it is about
	Found      bool     // false without any file
	Ignored    []string // the others that exist
}

// Note says which files don't count, "" when there is only one.
func (s Source) Note() string {
	if len(s.Ignored) == 0 {
		return ""
	}
	return strings.Join(s.Ignored, " and ") + " ignored: " + s.Name + " overrides it"
}

// ReadError is a settings file that may be there but couldn't be read: not fs.ErrNotExist. Without its settings a
// review could skip a route for sensitive code, so it fails (ConditionError's reason too).
type ReadError struct{ Err error }

func (e *ReadError) Error() string { return "couldn't be read: " + e.Err.Error() }
func (e *ReadError) Unwrap() error { return e.Err }

// Unread reports whether err, ReadSettings', is a ReadError.
func Unread(err error) bool { return errors.As(err, new(*ReadError)) }

// ReadSettings loads the settings from the first of SettingsFiles that exists; read's error is fs.ErrNotExist for one
// that doesn't. A broken one gives the defaults and why, one that can't be read a ReadError, never the next file's
// settings: that one is out of date.
func ReadSettings(read func(name string) (string, error)) (Settings, Source, error) {
	src := Source{Name: SettingsFiles[0]}
	for _, n := range SettingsFiles {
		switch t, err := read(n); {
		case err == nil && src.Found:
			src.Ignored = append(src.Ignored, n)
		case err == nil:
			src.Name, src.Text, src.Found = n, t, true
		case !src.Found && !errors.Is(err, fs.ErrNotExist): // below the one that counts, it changes nothing
			src.Name = n
			return Settings{}, src, &ReadError{err}
		}
	}
	s := src.Text
	if !strings.HasSuffix(src.Name, ".json") {
		var err error
		if s, err = yamlJSON(s); err != nil {
			return Settings{}, src, err
		}
	}
	cfg, err := LoadSettings(s)
	return cfg, src, err
}

// yamlJSON is a YAML file's settings as JSON, so both formats load and fail alike; "" for one without keys.
func yamlJSON(s string) (string, error) {
	d := yaml.NewDecoder(strings.NewReader(s))
	var doc yaml.Node
	if err := d.Decode(&doc); errors.Is(err, io.EOF) { // empty, or comments only
		return "", nil
	} else if err != nil {
		return "", err
	}
	if err := d.Decode(new(yaml.Node)); !errors.Is(err, io.EOF) {
		return "", errors.New("yaml: a second document after ---, want one")
	}
	if err := plain(&doc); err != nil {
		return "", err
	}
	var v any
	if err := doc.Decode(&v); err != nil {
		return "", err
	}
	switch v.(type) {
	case nil:
		return "", nil
	case map[string]any:
	default:
		return "", errors.New("yaml: want keys with values at the top")
	}
	b, err := json.Marshal(v)
	if err != nil { // a key that is no string, .inf
		return "", fmt.Errorf("yaml: %w", err)
	}
	return string(b), nil
}

// plain refuses tags, which an unquoted !glob is, and keeps what YAML takes for a date a string.
func plain(n *yaml.Node) error {
	if strings.HasPrefix(n.Tag, "!") && !strings.HasPrefix(n.Tag, "!!") {
		return fmt.Errorf("yaml: line %d: put %s in quotes, or YAML reads it as a tag", n.Line, n.Tag)
	}
	if n.Kind == yaml.ScalarNode && n.ShortTag() == "!!timestamp" {
		n.Tag = "!!str"
	}
	for _, c := range n.Content { // an alias's target is in here too, where its anchor is
		if err := plain(c); err != nil {
			return err
		}
	}
	return nil
}
