package main

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// skillHome is an empty home without agents, in the env and on PATH.
func skillHome(t *testing.T) string {
	home := t.TempDir()
	t.Setenv("HOME", home)
	for _, k := range []string{"PATH", "CLAUDE_CONFIG_DIR", "CODEX_HOME", "XDG_CONFIG_HOME"} {
		t.Setenv(k, "")
	}
	return home
}

func writeSkill(t *testing.T, f, s string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(f), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(f, []byte(s), 0o755); err != nil {
		t.Fatal(err)
	}
}

// oldSkill is what releases before the stub installed, cut short.
const oldSkill = "---\nname: diffharbor\ndescription: Review.\n---\n\n    diffharbor review --agent\n\nIt runs on the DiffHarbor server that `diffharbor connect` saved. If it says there is no server, ask.\n"

const foreignSkill = "---\nname: diffharbor\n---\nRun `diffharbor review --agent`.\n"

func TestSkillTargets(t *testing.T) {
	const claude, shared = ".claude/skills/diffharbor", ".agents/skills/diffharbor"
	for name, c := range map[string]struct {
		files []string // the home's
		env   map[string]string
		want  []skillTarget
	}{
		"none":              {want: []skillTarget{{[]string{"Other agents"}, shared}}},
		"claude only":       {files: []string{".claude/x"}, want: []skillTarget{{[]string{"Claude Code"}, claude}}},
		"claude config dir": {files: []string{".claude/x", "cc/x"}, env: map[string]string{"CLAUDE_CONFIG_DIR": "cc"}, want: []skillTarget{{[]string{"Claude Code"}, "cc/skills/diffharbor"}}},
		"on PATH":           {files: []string{"bin/claude", "bin/codex"}, env: map[string]string{"PATH": "bin"}, want: []skillTarget{{[]string{"Claude Code"}, claude}, {[]string{"Codex"}, shared}}},
		"shared once":       {files: []string{"cx/x", ".config/opencode/x", ".pi/x"}, env: map[string]string{"CODEX_HOME": "cx"}, want: []skillTarget{{[]string{"Codex", "OpenCode", "Pi"}, shared}}},
		"old shared copy":   {files: []string{".claude/x", shared + "/SKILL.md"}, want: []skillTarget{{[]string{"Claude Code"}, claude}, {[]string{"Other agents"}, shared}}},
	} {
		t.Run(name, func(t *testing.T) {
			home := skillHome(t)
			for _, f := range c.files {
				writeSkill(t, filepath.Join(home, f), oldSkill)
			}
			for k, v := range c.env {
				t.Setenv(k, filepath.Join(home, v))
			}
			for i := range c.want {
				c.want[i].Dir = filepath.Join(home, c.want[i].Dir)
			}
			if got, err := skillTargets(); err != nil || !reflect.DeepEqual(got, c.want) {
				t.Fatalf("%v\ngot  %v\nwant %v", err, got, c.want)
			}
		})
	}
}

// ~/.claude/skills linked to the shared dir is one target, not two.
func TestSkillTargetsLinked(t *testing.T) {
	home := skillHome(t)
	writeSkill(t, filepath.Join(home, ".codex/x"), "")
	for _, d := range []string{".claude", ".agents/skills"} {
		if err := os.MkdirAll(filepath.Join(home, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(filepath.Join(home, ".agents/skills"), filepath.Join(home, ".claude/skills")); err != nil {
		t.Fatal(err)
	}
	for range 2 { // before and after the install
		ts, err := skillTargets()
		if err != nil || len(ts) != 1 || strings.Join(ts[0].Agents, ",") != "Claude Code,Codex" {
			t.Fatalf("%v %v", err, ts)
		}
		if _, err := ts[0].install(false); err != nil {
			t.Fatal(err)
		}
	}
}

func TestSkillInstall(t *testing.T) {
	for name, c := range map[string]struct {
		have              string
		force             bool
		state, want, then string
	}{
		"new":            {"", false, "missing", "created", "current"},
		"current":        {skillStub(), false, "current", "unchanged", "current"},
		"older stub":     {skillStub() + "more\n", false, "outdated", "updated", "current"},
		"old release":    {oldSkill, false, "outdated", "updated", "current"},
		"foreign":        {foreignSkill, false, "foreign", "foreign", "foreign"},
		"foreign, force": {foreignSkill, true, "foreign", "updated", "current"},
	} {
		t.Run(name, func(t *testing.T) {
			s := skillTarget{Dir: filepath.Join(t.TempDir(), "skills/diffharbor")}
			if c.have != "" {
				writeSkill(t, s.file(), c.have)
			}
			if got := s.state(); got != c.state {
				t.Fatalf("state %s, want %s", got, c.state)
			}
			if got, err := s.install(c.force); err != nil || got != c.want {
				t.Fatalf("install %s %v, want %s", got, err, c.want)
			}
			if got := s.state(); got != c.then {
				t.Fatalf("then %s, want %s", got, c.then)
			}
		})
	}
}

// Ours goes, also from an agent's dir that isn't found any more; a foreign skill and the user's files stay.
func TestSkillRemove(t *testing.T) {
	home := skillHome(t)
	cc := filepath.Join(home, "cc")
	t.Setenv("CLAUDE_CONFIG_DIR", cc)
	writeSkill(t, filepath.Join(cc, "skills/diffharbor/SKILL.md"), foreignSkill)
	writeSkill(t, filepath.Join(home, ".claude/skills/diffharbor/SKILL.md"), oldSkill)
	writeSkill(t, filepath.Join(home, ".agents/skills/diffharbor/SKILL.md"), skillStub())
	writeSkill(t, filepath.Join(home, ".agents/skills/diffharbor/notes.md"), "mine")
	if err := skillCmd([]string{"remove"}); err != nil {
		t.Fatal(err)
	}
	for f, want := range map[string]bool{
		"cc/skills/diffharbor/SKILL.md":      true,
		".claude/skills":                     true,
		".claude/skills/diffharbor":          false,
		".agents/skills/diffharbor/SKILL.md": false,
		".agents/skills/diffharbor/notes.md": true,
	} {
		if _, err := os.Stat(filepath.Join(home, f)); (err == nil) != want {
			t.Errorf("%s: there %v, want %v", f, err == nil, want)
		}
	}
}

// The stub keeps the guide's name and description and little else.
func TestSkillStub(t *testing.T) {
	s := skillStub()
	front, body, _ := strings.Cut(s, "\n---\n")
	if !strings.HasPrefix(skill, front+"\n---\n") || !strings.Contains(front, "\ndescription: ") || !strings.Contains(body, "`diffharbor skill`") || len(body) > 150 {
		t.Fatalf("%q", s)
	}
	if !oursSkill(s) || !oursSkill(oldSkill) || oursSkill(foreignSkill) {
		t.Fatal("ours or not")
	}
}

// A script sees that a skill of the same name was in the way.
func TestSkillInstallLeft(t *testing.T) {
	home := skillHome(t)
	writeSkill(t, filepath.Join(home, ".agents/skills/diffharbor/SKILL.md"), foreignSkill)
	if err := skillCmd([]string{"install"}); err == nil {
		t.Error("installed nothing, but no error")
	}
	if err := skillCmd([]string{"install", "--force"}); err != nil {
		t.Error(err)
	}
}
