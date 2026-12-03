package main

import (
	"context"
	"diffharbor/internal/agent"
	"diffharbor/internal/forge"
	"diffharbor/internal/proc"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"testing"
)

func envOf(m map[string]string) func(string) string { return func(k string) string { return m[k] } }

// with is m and the pairs kv on top.
func with(m map[string]string, kv ...string) map[string]string {
	m = maps.Clone(m)
	for i := 0; i < len(kv); i += 2 {
		m[kv[i]] = kv[i+1]
	}
	return m
}

// skipped is why err skips the run, "" for none.
func skipped(err error) string {
	var s skip
	errors.As(err, &s)
	return string(s)
}

// A pull_request run's payload is the webhook's: a push reviews, a re-run asks for a full review; a fork's PR, a
// Dependabot run and a label don't; another event is an error.
func TestGitHubEvent(t *testing.T) {
	dir := t.TempDir()
	payload := func(action string, head int) string {
		p := filepath.Join(dir, fmt.Sprintf("%s-%d.json", action, head))
		b := fmt.Sprintf(`{"action":%q,"repository":{"id":7,"full_name":"o/r","clone_url":"https://github.com/o/r.git"},`+
			`"pull_request":{"number":3,"head":{"sha":"abc","repo":{"id":%d}}}}`, action, head)
		if err := os.WriteFile(p, []byte(b), 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	run := map[string]string{
		"GITHUB_EVENT_NAME": "pull_request", "GITHUB_EVENT_PATH": payload("synchronize", 7), "GITHUB_ACTOR": "dev",
		"GITHUB_RUN_ATTEMPT": "1", "GITHUB_SERVER_URL": "https://github.com", "GITHUB_REPOSITORY": "o/r", "GITHUB_RUN_ID": "99",
	}
	e, err := githubEvent(envOf(run))
	if err != nil || e == nil || e.Key() != "o/r#3" || e.Kind != "pull_request" || e.Forge != "github" || e.Action != "synchronize" ||
		e.PullRequest.Head.SHA != "abc" || e.Repository.CloneURL != "https://github.com/o/r.git" {
		t.Fatalf("%+v %v", e, err)
	}
	if e, err := githubEvent(envOf(with(run, "GITHUB_RUN_ATTEMPT", "2"))); err != nil || e.Action != "manual" {
		t.Errorf("a re-run: %+v %v", e, err)
	}
	for name, env := range map[string]map[string]string{
		"fork":       with(run, "GITHUB_EVENT_PATH", payload("synchronize", 8)),
		"dependabot": with(run, "GITHUB_ACTOR", "dependabot[bot]"),
		"labeled":    with(run, "GITHUB_EVENT_PATH", payload("labeled", 7)),
	} {
		if e, err := githubEvent(envOf(env)); e != nil || skipped(err) == "" {
			t.Errorf("%s: %+v %v", name, e, err)
		}
	}
	if _, err := githubEvent(envOf(with(run, "GITHUB_EVENT_NAME", "pull_request_target"))); err == nil || skipped(err) != "" {
		t.Errorf("a pull_request_target run doesn't fail: %v", err)
	}
	if l := reportLink(envOf(run), true); l != "https://github.com/o/r/actions/runs/99" {
		t.Errorf("report link %q", l)
	}
}

// A merge request pipeline's variables: the project, its merge request, an incremental review after the first. A
// branch pipeline's: the first of the branch's open merge requests in the project. A fork's pipeline and a merge
// train's are skipped; one without a merge request is an error.
func TestGitLabEvent(t *testing.T) {
	vars := map[string]string{
		"CI_MERGE_REQUEST_IID": "4", "CI_MERGE_REQUEST_PROJECT_PATH": "g/sub/p", "CI_OPEN_MERGE_REQUESTS": "g/sub/p!2,g/sub/p!4",
		"CI_PROJECT_ID": "5", "CI_PROJECT_PATH": "g/sub/p", "CI_PROJECT_URL": "https://gl.example/g/sub/p", "CI_DEFAULT_BRANCH": "main",
		"CI_PROJECT_VISIBILITY": "internal", "CI_JOB_URL": "https://gl.example/g/sub/p/-/jobs/31",
	}
	e, err := gitlabEvent(envOf(vars))
	if err != nil || e == nil || e.Key() != "gitlab/g/sub/p#4" || e.Repository.ID != 5 || e.Kind != "pull_request" ||
		e.Action != "synchronize" || e.Repository.CloneURL != "https://gl.example/g/sub/p.git" ||
		e.Repository.DefaultBranch != "main" || e.Private() {
		t.Fatalf("%+v %v", e, err)
	}
	if e, _ := gitlabEvent(envOf(with(vars, "CI_PROJECT_VISIBILITY", "private"))); !e.Private() {
		t.Error("a private project isn't")
	}
	branch := with(vars, "CI_MERGE_REQUEST_IID", "", "CI_MERGE_REQUEST_PROJECT_PATH", "", "CI_OPEN_MERGE_REQUESTS", "g/up!8,g/sub/p!6,g/sub/p!7")
	if e, err := gitlabEvent(envOf(branch)); err != nil || e == nil || e.Key() != "gitlab/g/sub/p#6" {
		t.Errorf("a branch pipeline: %+v %v", e, err)
	}
	for name, env := range map[string]map[string]string{
		"fork":        with(vars, "CI_MERGE_REQUEST_PROJECT_PATH", "g/up"),
		"fork branch": with(branch, "CI_OPEN_MERGE_REQUESTS", "g/up!8"),
		"merge train": with(vars, "CI_MERGE_REQUEST_EVENT_TYPE", "merge_train"),
	} {
		if e, err := gitlabEvent(envOf(env)); e != nil || skipped(err) == "" {
			t.Errorf("%s: %+v %v", name, e, err)
		}
	}
	if _, err := gitlabEvent(envOf(with(branch, "CI_OPEN_MERGE_REQUESTS", ""))); err == nil || skipped(err) != "" {
		t.Errorf("a branch pipeline without a merge request doesn't fail: %v", err)
	}
	if l := reportLink(envOf(vars), false); l != "https://gl.example/g/sub/p/-/jobs/31/artifacts/file/diffharbor-report.html" {
		t.Errorf("report link %q", l)
	}
}

// Without a model key the job stops before the review; a review model without one whose fallback has one goes on.
func TestModelReady(t *testing.T) {
	for _, r := range agent.Matrix {
		t.Setenv(agent.KeyEnv(r.Name), "")
		for _, set := range r.Need {
			for _, k := range set {
				t.Setenv(k, "")
			}
		}
	}
	dir, model, fallback := proc.DataDir, agent.Model, agent.FallbackModel
	t.Cleanup(func() { proc.DataDir, agent.Model, agent.FallbackModel = dir, model, fallback })
	proc.DataDir, agent.Model, agent.FallbackModel = t.TempDir(), "", "" // no ChatGPT login there
	if modelReady() == nil {
		t.Error("no key: ready")
	}
	t.Setenv("ANTHROPIC_API_KEY", "k")
	if err := modelReady(); err != nil {
		t.Errorf("a key: %v", err)
	}
	agent.Model = "openai/gpt-6.1-terra:high" // without its key or a login, passes move to Anthropic's
	if err := modelReady(); err != nil {
		t.Errorf("a fallback with a key: %v", err)
	}
}

type statusPR struct {
	forge.PR
	got  []string
	note error
}

func (p *statusPR) Status(_, state, _ string)         { p.got = append(p.got, state) }
func (p *statusPR) Note(int64, string) (int64, error) { return 1, p.note }

type statusForge struct {
	forge.Forge
	p *statusPR
}

func (f statusForge) Open(*forge.Event) (forge.PR, error) { return f.p, nil }

// The last status is the job's exit code; GitHub gets the statuses too, GitLab none: the job is the pipeline's.
func TestCIForge(t *testing.T) {
	for _, gh := range []bool{true, false} {
		p := &statusPR{}
		f := &ciForge{Forge: statusForge{p: p}, statuses: gh}
		pr, err := f.Open(&forge.Event{})
		if err != nil {
			t.Fatal(err)
		}
		pr.Status("abc", "pending", "Review in progress")
		pr.Status("abc", "error", "Review failed")
		if f.state != "error" || (len(p.got) == 2) != gh {
			t.Errorf("github %v: state %q, sent %q", gh, f.state, p.got)
		}
	}
}

// A comment the forge refuses stops the review before it spends the model's tokens; one that failed otherwise doesn't.
func TestCIForgeDenied(t *testing.T) {
	for cause, denied := range map[error]bool{forge.ErrDenied: true, errors.New("502 Bad Gateway"): false} {
		ctx, cancel := context.WithCancel(t.Context())
		p := &statusPR{note: fmt.Errorf("walkthrough: %w", cause)}
		f := &ciForge{Forge: statusForge{p: p}, stop: cancel}
		pr, _ := f.Open(&forge.Event{})
		_, _ = pr.Note(0, "x")
		if (f.denied != nil) != denied || (ctx.Err() != nil) != denied {
			t.Errorf("%v: denied %v, stopped %v", cause, f.denied, ctx.Err())
		}
		cancel()
	}
}
