package job

import (
	"context"
	"diffharbor/internal/forge"
	"diffharbor/internal/proc"
	"diffharbor/internal/review"
	"os/exec"
	"slices"
	"strings"
	"testing"
)

// basePR is the forge's side of baseFiles: what it was asked.
type basePR struct {
	forge.PR
	asked  []string
	skills []string
}

func (p *basePR) File(_ string, names ...string) string {
	p.asked = append(p.asked, "file "+strings.Join(names, ","))
	if names[0] == "./empty.md" {
		return review.EmptyFile
	}
	return "forge"
}

func (p *basePR) NestedRules(string, []string) string {
	p.asked = append(p.asked, "nested")
	return "forge"
}

func (p *basePR) Skills(_ string, dirs []string, _ string) {
	p.asked, p.skills = append(p.asked, "skills"), dirs
}

// The context's reads of the base come from the checkout's objects at the base commit, never the head's; a link,
// a name git spells otherwise or a commit the checkout lacks go to the forge.
func TestBaseFiles(t *testing.T) {
	defer func(pi bool) { proc.AsPi = pi }(proc.AsPi)
	proc.AsPi = false
	origin := t.TempDir()
	sh := func(script string) string {
		c := exec.Command("sh", "-c", "set -e\n"+script)
		c.Dir = origin
		c.Env = append(c.Environ(), "GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@t", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@t")
		out, err := c.CombinedOutput()
		if err != nil {
			t.Fatalf("%v: %s", err, out)
		}
		return strings.TrimSpace(string(out))
	}
	base := sh(`git init -q -b main
git config uploadpack.allowFilter true; git config uploadpack.allowAnySHA1InWant true
mkdir -p .review/skills/x a/b link
echo root > AGENTS.md; : > empty.md; ln -s AGENTS.md CLAUDE.md; echo check > .review/checks.sh; echo skill > .review/skills/x/SKILL.md
echo nested > a/b/AGENTS.md; echo claude > a/CLAUDE.md; ln -s ../AGENTS.md link/AGENTS.md
git add .; git commit -q -m base; git rev-parse HEAD`)
	head := sh(`git checkout -q -b pr; echo evil > .review/checks.sh; echo evil > a/b/AGENTS.md; echo x > a/b/c.go
git add .; git commit -q -m pr; git rev-parse HEAD`)
	sb := &proc.Sandbox{Dir: t.TempDir()}
	if _, err := review.Checkout(t.Context(), sb, "file://"+origin, head, "refs/heads/main", "t"); err != nil {
		t.Fatal(err)
	}
	p := &basePR{}
	b := baseFiles{ctx: context.Background(), p: p, sb: sb, sha: base, token: "t", capped: true}
	for _, c := range []struct {
		names     []string
		want, ask string
	}{
		{[]string{".review/checks.sh"}, "check\n", ""}, // the base's: the PR changed it
		{[]string{"nope", "AGENTS.md"}, "root\n", ""},
		{[]string{"nope"}, "", ""},
		{[]string{"CLAUDE.md"}, "forge", "file CLAUDE.md"}, // a link: the forge follows it
		{[]string{"./AGENTS.md"}, "forge", "file ./AGENTS.md"},
		{[]string{"empty.md"}, "", ""}, // no script, no rules
		{[]string{"./empty.md"}, "", "file ./empty.md"},
	} {
		p.asked = nil
		if got := b.File(c.names...); got != c.want || strings.Join(p.asked, ";") != c.ask {
			t.Errorf("File(%v) = %q, asked %q", c.names, got, p.asked)
		}
	}
	p.asked = nil
	if got := b.NestedRules([]string{"a/b/c.go"}); !strings.Contains(got, "a/b/AGENTS.md (for changes under a/b/)\n\nnested") ||
		!strings.Contains(got, "a/CLAUDE.md (for changes under a/)\n\nclaude") || strings.Contains(got, "evil") || len(p.asked) > 0 {
		t.Errorf("NestedRules = %q, asked %q", got, p.asked)
	}
	if got := b.NestedRules([]string{"link/x.go"}); got != "forge" {
		t.Errorf("NestedRules over a link = %q", got)
	}
	if b.Skills([]string{"nope", ".review/skills"}, t.TempDir()); !slices.Equal(p.skills, []string{".review/skills"}) {
		t.Errorf("Skills asked for %q", p.skills)
	}
	if b.Skills([]string{"nope"}, t.TempDir()); len(p.skills) != 0 {
		t.Errorf("Skills asked for %q", p.skills)
	}
	// a base the checkout lacks: the forge
	p.asked = nil
	b.sha = strings.Repeat("ab", 20)
	if b.File("AGENTS.md"); b.NestedRules([]string{"a/b/c.go"}) != "forge" || strings.Join(p.asked, ";") != "file AGENTS.md;nested" {
		t.Errorf("without the commit, asked %q", p.asked)
	}
}
