package main

import (
	"cmp"
	_ "embed"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
)

// skill is the guide `diffharbor skill` prints. Agents get only a stub that points here, so an update never leaves
// them a stale copy.
//
//go:embed skill.md
var skill string

//go:embed skill_stub.md
var skillStubBody string

const skillUsage = "diffharbor skill [install [--force] | status | remove]"

// skillStub is the SKILL.md agents get: the guide's frontmatter, so they know when to use it, and the stub's body.
func skillStub() string {
	const end = "\n---\n"
	front, _, _ := strings.Cut(skill, end)
	return front + end + "\n" + skillStubBody
}

// oursSkill reports whether a SKILL.md is one diffharbor installed: the stub's marker, or a sentence of the whole
// guide, which releases before the stub copied.
func oursSkill(s string) bool {
	marker, _, _ := strings.Cut(skillStubBody, "\n")
	return strings.Contains(s, marker) || strings.HasPrefix(s, "---\nname: diffharbor\n") &&
		strings.Contains(s, "It runs on the DiffHarbor server that `diffharbor connect` saved.")
}

// skillCmd prints the guide, or installs, checks or removes the stub that sends coding agents to it.
func skillCmd(args []string) error {
	const replaces = "; install --force replaces it"
	switch strings.Join(args, " ") {
	case "":
		fmt.Print(skill)
		return nil
	case "install", "install --force":
		left := false
		err := eachSkill(skillTargets, replaces, func(t skillTarget) (string, error) {
			res, err := t.install(len(args) == 2)
			left = left || res == "foreign" || res == "unreadable"
			return res, err
		})
		if left {
			err = errors.Join(err, errors.New("the skill isn't installed everywhere"))
		}
		return err
	case "status":
		return eachSkill(skillTargets, replaces, func(t skillTarget) (string, error) { return t.state(), nil })
	case "remove":
		return eachSkill(knownSkillTargets, "", skillTarget.remove)
	}
	return fmt.Errorf("%w: %s", errUsage, skillUsage)
}

// eachSkill runs do on every target and prints what came of it, foreign after a skill that isn't ours; one that fails
// doesn't stop the others.
func eachSkill(targets func() ([]skillTarget, error), foreign string, do func(skillTarget) (string, error)) error {
	ts, err := targets()
	if err != nil {
		return err
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	var errs []error
	for _, t := range ts {
		res, err := do(t)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		dir := t.Dir
		if rel, ok := strings.CutPrefix(dir, home+string(filepath.Separator)); ok {
			dir = filepath.Join("~", rel)
		}
		switch res {
		case "foreign":
			dir += "  (another skill, left alone" + foreign + ")"
		case "unreadable":
			dir += "  (left alone" + foreign + ")"
		}
		fmt.Printf("%s\n  %-10s  %s\n", strings.Join(t.Agents, ", "), res, dir)
	}
	return errors.Join(errs...)
}

// skillTarget is a skill dir and the agents that read it.
type skillTarget struct {
	Agents []string
	Dir    string // .../skills/diffharbor
}

// skillTargets is where the agents found here read skills; the dir most agents share when there are none.
func skillTargets() ([]skillTarget, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, err
	}
	claude := cmp.Or(os.Getenv("CLAUDE_CONFIG_DIR"), filepath.Join(home, ".claude"))
	var ts []skillTarget
	if hasAgent("claude", claude) {
		ts = addSkillTarget(ts, "Claude Code", claude)
	}
	shared := filepath.Join(home, ".agents")
	for _, a := range []struct{ name, bin, config string }{
		{"Codex", "codex", cmp.Or(os.Getenv("CODEX_HOME"), filepath.Join(home, ".codex"))},
		{"OpenCode", "opencode", filepath.Join(cmp.Or(os.Getenv("XDG_CONFIG_HOME"), filepath.Join(home, ".config")), "opencode")},
		{"Pi", "pi", filepath.Join(home, ".pi")},
	} {
		if hasAgent(a.bin, a.config) {
			ts = addSkillTarget(ts, a.name, shared)
		}
	}
	// A copy already in the shared dir is some agent's we don't know: it must not go stale either.
	other := addSkillTarget(nil, "Other agents", shared)
	if s := other[0].state(); len(ts) == 0 || s == "current" || s == "outdated" {
		if !slices.ContainsFunc(ts, func(t skillTarget) bool { return realDir(t.Dir) == realDir(other[0].Dir) }) {
			ts = append(ts, other...)
		}
	}
	return ts, nil
}

// knownSkillTargets is every dir install may have written to, also for agents that are gone and, from releases that
// ignored CLAUDE_CONFIG_DIR, ~/.claude.
func knownSkillTargets() ([]skillTarget, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, err
	}
	def := filepath.Join(home, ".claude")
	ts := addSkillTarget(nil, "Claude Code", cmp.Or(os.Getenv("CLAUDE_CONFIG_DIR"), def))
	ts = addSkillTarget(ts, "Claude Code", def)
	for _, a := range []string{"Codex", "OpenCode", "Pi"} {
		ts = addSkillTarget(ts, a, filepath.Join(home, ".agents"))
	}
	return ts, nil
}

// addSkillTarget adds agent, which reads config/skills, to ts; agents whose dirs are the same one, links followed,
// share a target.
func addSkillTarget(ts []skillTarget, agent, config string) []skillTarget {
	dir := filepath.Join(config, "skills", "diffharbor")
	for i, t := range ts {
		if realDir(t.Dir) != realDir(dir) {
			continue
		}
		if !slices.Contains(t.Agents, agent) {
			ts[i].Agents = append(ts[i].Agents, agent)
		}
		return ts
	}
	return append(ts, skillTarget{Agents: []string{agent}, Dir: dir})
}

// realDir is dir with the links in the part of it that exists followed.
func realDir(dir string) string {
	if r, err := filepath.EvalSymlinks(dir); err == nil {
		return r
	}
	parent := filepath.Dir(dir)
	if parent == dir {
		return dir
	}
	return filepath.Join(realDir(parent), filepath.Base(dir))
}

// hasAgent reports whether an agent is here: its config dir, or its binary on PATH before its first start.
func hasAgent(bin, config string) bool {
	if fi, err := os.Stat(config); err == nil && fi.IsDir() { //nolint:gosec // the user's own config dir
		return true
	}
	_, err := exec.LookPath(bin)
	return err == nil
}

func (t skillTarget) file() string { return filepath.Join(t.Dir, "SKILL.md") }

// state is current, outdated, missing, unreadable or foreign: a skill of that name we didn't install.
func (t skillTarget) state() string {
	b, err := os.ReadFile(t.file())
	switch {
	case errors.Is(err, os.ErrNotExist):
		return "missing"
	case err != nil:
		return "unreadable"
	case !oursSkill(string(b)):
		return "foreign"
	case string(b) != skillStub():
		return "outdated"
	}
	return "current"
}

// install writes the stub and returns created, updated, unchanged, or what only force replaces: foreign, unreadable.
func (t skillTarget) install(force bool) (string, error) {
	done := "updated"
	switch s := t.state(); {
	case s == "current":
		return "unchanged", nil
	case (s == "foreign" || s == "unreadable") && !force:
		return s, nil
	case s == "missing":
		done = "created"
	}
	if err := os.MkdirAll(t.Dir, 0o755); err != nil {
		return "", err
	}
	return done, os.WriteFile(t.file(), []byte(skillStub()), 0o644)
}

// remove deletes our SKILL.md, and its dir when nothing else is in it; it returns removed, or why not: missing, foreign, unreadable.
func (t skillTarget) remove() (string, error) {
	if s := t.state(); s != "current" && s != "outdated" {
		return s, nil
	}
	dir := realDir(t.Dir)
	if err := os.Remove(t.file()); err != nil {
		return "", err
	}
	if os.Remove(dir) == nil { // fails, as it should, when the user keeps files there
		_ = os.Remove(t.Dir) // a link to dir, now dangling
	}
	return "removed", nil
}
