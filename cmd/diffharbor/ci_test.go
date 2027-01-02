package main

import (
	"context"
	"diffharbor/internal/agent"
	"diffharbor/internal/forge"
	"diffharbor/internal/forge/forgejo"
	"diffharbor/internal/proc"
	"diffharbor/internal/review"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"strings"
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
	if l := onGitHub(envOf(run)).link; l != "https://github.com/o/r/actions/runs/99" {
		t.Errorf("report link %q", l)
	}
}

// A Forgejo Actions run's payload is Forgejo's webhook: a push reviews, a re-run asks for a full review; a fork's PR
// and a label skip, another event and no FORGEJO_TOKEN are errors before any call.
func TestForgejoEvent(t *testing.T) {
	dir := t.TempDir()
	payload := func(action string, head int) string {
		p := filepath.Join(dir, fmt.Sprintf("%s-%d.json", action, head))
		b := fmt.Sprintf(`{"action":%q,"repository":{"id":7,"full_name":"o/r"},"pull_request":{"number":3,"head":{"sha":"abc","repo":{"id":%d}}}}`, action, head)
		if err := os.WriteFile(p, []byte(b), 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	run := map[string]string{
		"GITHUB_EVENT_NAME": "pull_request", "GITHUB_EVENT_PATH": payload("synchronized", 7),
		"GITHUB_RUN_ATTEMPT": "1", "GITHUB_SERVER_URL": "https://fj", "GITHUB_REPOSITORY": "o/r", "GITHUB_RUN_NUMBER": "4",
	}
	for name, env := range map[string]map[string]string{
		"fork":    with(run, "GITHUB_EVENT_PATH", payload("synchronized", 8)),
		"labeled": with(run, "GITHUB_EVENT_PATH", payload("label_updated", 7)),
	} {
		if f, _, err := ciForgejo(envOf(env), forgejo.Config{Token: "t"}); f != nil || skipped(err) == "" {
			t.Errorf("%s: %v", name, err)
		}
	}
	if _, _, err := ciForgejo(envOf(with(run, "GITHUB_EVENT_NAME", "pull_request_target")), forgejo.Config{Token: "t"}); err == nil || skipped(err) != "" {
		t.Errorf("a pull_request_target run doesn't fail: %v", err)
	}
	if e, err := forgejoEvent(envOf(run)); err != nil || e.Repository.FullName != "o/r" || e.Action != "synchronize" {
		t.Errorf("a push: %+v %v", e, err)
	}
	if e, err := forgejoEvent(envOf(with(run, "GITHUB_RUN_ATTEMPT", "2"))); err != nil || e.Action != "manual" {
		t.Errorf("a re-run: %+v %v", e, err)
	}
	if _, _, err := ciForgejo(envOf(run), forgejo.Config{}); err == nil || skipped(err) != "" {
		t.Errorf("no token: %v", err)
	}
	if l := onForgejo(envOf(run)).link; l != "https://fj/o/r/actions/runs/4" {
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
	if l := onGitLab(envOf(vars)).link; l != "https://gl.example/g/sub/p/-/jobs/31/artifacts/file/diffharbor-report.html" {
		t.Errorf("report link %q", l)
	}
}

type statusPR struct {
	forge.PR
	got    []string
	write  error  // what Note and Post return
	cfg    string // the base's review.json
	unread error  // its review.yaml's
}

func (p *statusPR) Status(_, state, _ string)         { p.got = append(p.got, state) }
func (p *statusPR) Note(int64, string) (int64, error) { return 1, p.write }
func (p *statusPR) Post(string, review.Result, []forge.Thread, string, string) (int, error) {
	return 0, p.write
}
func (p *statusPR) Refresh() error { return nil }
func (p *statusPR) Read(_, name string) (string, error) {
	switch {
	case p.unread != nil && name == "review.yaml":
		return "", p.unread
	case name != "review.json":
		return "", fs.ErrNotExist
	}
	return p.cfg, nil
}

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

// A comment or review the forge refuses stops the review before it spends the model's tokens and fails the job; a
// write that failed otherwise doesn't.
func TestCIForgeDenied(t *testing.T) {
	writes := map[string]func(forge.PR) error{
		"note": func(pr forge.PR) error { _, err := pr.Note(0, "x"); return err },
		"post": func(pr forge.PR) error { _, err := pr.Post("abc", review.Result{}, nil, "", ""); return err },
	}
	for name, write := range writes {
		for cause, denied := range map[error]bool{forge.ErrDenied: true, errors.New("502 Bad Gateway"): false} {
			ctx, cancel := context.WithCancel(t.Context())
			p := &statusPR{write: fmt.Errorf("%s: %w", name, cause)}
			f := &ciForge{Forge: statusForge{p: p}, stop: cancel}
			pr, _ := f.Open(&forge.Event{})
			_ = write(pr)
			if (f.denied != nil) != denied || (ctx.Err() != nil) != denied || (f.exit(nil) == 1) != denied {
				t.Errorf("%s, %v: denied %v, stopped %v", name, cause, f.denied, ctx.Err())
			}
			cancel()
		}
	}
}

// The models the job checks: review.json's on the base, unless REVIEW_MODEL is set, and those its routes may use.
func TestReviewModels(t *testing.T) {
	defer func(m string, r []string) { agent.Model, agent.RouteModels = m, r }(agent.Model, agent.RouteModels)
	plain := `{"review_model":"google/gemini-3-pro:high"}`
	routes := `{"review_model":"openai/x","routes":[{"name":"a","paths":["a"],"review_model":"google/y:high"},{"name":"b","paths":["b"],"passes":2}]}`
	for _, c := range []struct{ name, cfg, server, allowed, want string }{
		{"the repo's", plain, "", "", "google/gemini-3-pro:high"},
		{"REVIEW_MODEL", plain, "anthropic/z", "", "anthropic/z"},
		{"a route's", routes, "", "", "openai/x google/y:high"},
		{"a route's, not allowed", routes, "anthropic/z", "", "anthropic/z"},
		{"a route's, allowed", routes, "anthropic/z", "google/y", "anthropic/z google/y:high"},
	} {
		agent.Model, agent.RouteModels = c.server, []string{c.allowed}
		ms, err := reviewModels(statusForge{p: &statusPR{cfg: c.cfg}}, &forge.Event{})
		if got := strings.Join(ms, " "); err != nil || got != c.want {
			t.Errorf("%s: %q %v", c.name, got, err)
		}
	}
}

// A settings file that can't be read is what the job reports, not a missing key for the model of another one.
func TestReviewModelsUnread(t *testing.T) {
	_, err := reviewModels(statusForge{p: &statusPR{cfg: `{"review_model":"openai/x"}`, unread: errors.New("502")}}, &forge.Event{})
	if err == nil || err.Error() != "review.yaml: couldn't be read: 502" {
		t.Error(err)
	}
}

// One model with its key is enough, a route's too; without any the first one's error says what is missing.
func TestReady(t *testing.T) {
	for _, k := range []string{"OPENAI_API_KEY", "ANTHROPIC_API_KEY", "DEEPSEEK_API_KEY", "AWS_REGION", "AZURE_OPENAI_API_KEY"} {
		t.Setenv(k, "")
	}
	t.Setenv("GEMINI_API_KEY", "")
	defer func(d string) { proc.DataDir = d }(proc.DataDir) // no saved ChatGPT login
	proc.DataDir = t.TempDir()
	ms := []string{"anthropic/x", "google/y"}
	if err := ready(ms); err == nil || !strings.Contains(err.Error(), "anthropic") {
		t.Errorf("no key: %v", err)
	}
	t.Setenv("GEMINI_API_KEY", "k")
	if err := ready(ms); err != nil {
		t.Errorf("a route's key: %v", err)
	}
	if ready(ms[:1]) == nil {
		t.Error("ready without a route")
	}
}

// The job fails on a refused comment, a failed status or an error before any status; it passes on a review that
// returned before one (nothing to do) and on a failed one whose status allow_failure made success.
func TestCIExit(t *testing.T) {
	boom := errors.New("boom")
	for _, c := range []struct {
		state  string
		denied error
		err    error
		want   int
	}{
		{"", nil, nil, 0},
		{"success", nil, nil, 0},
		{"success", nil, boom, 0},
		{"failure", nil, nil, 1},
		{"error", nil, boom, 1},
		{"", nil, boom, 1},
		{"pending", forge.ErrDenied, boom, 1},
	} {
		f := &ciForge{state: c.state, denied: c.denied}
		if got := f.exit(c.err); got != c.want {
			t.Errorf("%+v: exit %d", c, got)
		}
	}
}
