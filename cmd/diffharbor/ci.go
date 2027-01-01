package main

import (
	"cmp"
	"context"
	"diffharbor/internal/agent"
	"diffharbor/internal/forge"
	"diffharbor/internal/forge/forgejo"
	"diffharbor/internal/forge/github"
	"diffharbor/internal/forge/gitlab"
	"diffharbor/internal/job"
	"diffharbor/internal/review"
	"diffharbor/internal/server"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
)

// reportFile is the report a CI job writes into its working directory, for the CI to keep as an artifact.
const reportFile = "diffharbor-report.html"

// skip is why a run isn't one to review: the job says so and passes.
type skip string

func (s skip) Error() string { return string(s) }

// ci reviews the PR of the CI job it runs in, a GitHub or Forgejo Actions pull_request run or a GitLab merge request's
// pipeline, as the server reviews a push: the job's env is the webhook, its token the App's. It returns the exit code:
// 1 when the review's commit status is failure or error, as a required check reads it, the token can't do its part, or
// no model has a key.
func ci(gl gitlab.Config, fj forgejo.Config) int {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM) // a cancelled run stops the review
	defer stop()
	var (
		p   platform
		f   forge.Forge
		e   *forge.Event
		err error
	)
	switch {
	case os.Getenv("FORGEJO_ACTIONS") == "true": // before GitHub's: Forgejo's runner sets GITHUB_ACTIONS too
		p = onForgejo(os.Getenv)
		f, e, err = ciForgejo(os.Getenv, fj)
	case os.Getenv("GITHUB_ACTIONS") == "true":
		p = onGitHub(os.Getenv)
		f, e, err = ciGitHub(os.Getenv)
	case os.Getenv("GITLAB_CI") == "true":
		p = onGitLab(os.Getenv)
		f, e, err = ciGitLab(os.Getenv, gl)
	default:
		log.Println("ci: not in GitHub Actions, Forgejo Actions or GitLab CI")
		return 1
	}
	// A reused build dir (GIT_STRATEGY none, a self-hosted runner) may hold another PR's report: the CI would keep it as
	// this run's, a skip's and a failure's too.
	if err := os.Remove(reportFile); err != nil && !errors.Is(err, fs.ErrNotExist) {
		log.Println("ci:", err)
		return 1
	}
	var why skip
	switch {
	case errors.As(err, &why):
		p.notice(string(why))
		return 0
	case err != nil:
		log.Println("ci:", err)
		return 1
	}
	models, err := reviewModels(f, e)
	if err != nil {
		log.Println("ci:", err)
		return 1
	}
	if err := ready(models); err != nil {
		log.Printf("ci: no model can review: %v. Set a model key %s, see https://marcomaiermm.github.io/DiffHarbor/host/models/", err, p.keyHint)
		return 1
	}
	// The report: in REPORT_S3_URL's bucket for REPORT_URL's server to serve (configure), else a file for the CI.
	switch {
	case job.ReportS3 != nil && job.ReportURL == "":
		log.Println("ci: REPORT_S3_URL needs REPORT_URL, the server that serves the bucket's reports")
		return 1
	case job.ReportS3 == nil: // REPORT_URL alone would serve from this job's disk, gone after it
		job.WriteReportsTo(reportFile, p.link)
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	c := &ciForge{Forge: f, statuses: p.statuses, stop: cancel}
	err = job.Review(ctx, c, e, "")
	switch {
	case c.denied != nil:
		log.Printf("ci: the token may not comment, %s: %v", p.deniedHint, c.denied)
	case err != nil:
		log.Println(e.Key(), err)
	}
	return c.exit(err)
}

// ready is an error, the first model's, when none of models can review.
func ready(models []string) error {
	var first error
	for _, m := range models {
		err := agent.Ready(m)
		if err == nil {
			return nil
		}
		first = cmp.Or(first, err)
	}
	return first
}

// reviewModels are the models the review may run on. First the one without a route (review.Settings.Models):
// REVIEW_MODEL, else review.yaml's on the PR's base, else the first with credentials. Then those of its routes. A
// review.yaml that doesn't parse names none: the review says why. One that can't be read is an error.
func reviewModels(f forge.Forge, e *forge.Event) ([]string, error) {
	pr, err := f.Open(e)
	if err == nil {
		err = pr.Refresh() // a GitLab event has no base yet
	}
	if err != nil {
		return nil, err
	}
	cfg, src, err := review.ReadSettings(func(n string) (string, error) { return pr.Read(e.PullRequest.Base.SHA, n) })
	if review.Unread(err) {
		return nil, fmt.Errorf("%s: %w", src.Name, err)
	}
	m, _ := cfg.Models()
	ms := []string{m}
	for _, r := range cfg.Routes {
		if r.ReviewModel != "" && agent.RouteMay(r.ReviewModel, agent.Model) {
			ms = append(ms, r.ReviewModel)
		}
	}
	return ms, nil
}

// platform is what a job says and does differently on GitHub Actions and on GitLab CI.
type platform struct {
	notice     func(string) // how a skip shows
	keyHint    string       // where a model key goes
	deniedHint string       // what a token that may not comment lacks
	link       string       // where the walkthrough links the report file
	statuses   bool         // the PR gets the commit statuses too: on GitLab the job is the pipeline's
}

// onGitHub is a GitHub Actions run's: an annotation, the step's secrets, the run's page, which lists the artifact the
// action uploads.
func onGitHub(env func(string) string) platform {
	return platform{
		notice:     func(s string) { fmt.Println("::notice title=DiffHarbor::" + s) },
		keyHint:    "in the action step's env, from a secret",
		deniedHint: "the workflow's permissions need pull-requests: write",
		link:       fmt.Sprintf("%s/%s/actions/runs/%s", env("GITHUB_SERVER_URL"), env("GITHUB_REPOSITORY"), env("GITHUB_RUN_ID")),
		statuses:   true,
	}
}

// onGitLab is a GitLab pipeline's: the job's log, a CI/CD variable, the job's artifact (shown with GitLab Pages, else
// a download).
func onGitLab(env func(string) string) platform {
	return platform{
		notice:     func(s string) { log.Println(s) },
		keyHint:    "as a masked CI/CD variable that isn't protected (merge request pipelines run on unprotected branches)",
		deniedHint: "GITLAB_TOKEN needs the Developer role and the api scope",
		link:       env("CI_JOB_URL") + "/artifacts/file/" + reportFile,
	}
}

// onForgejo is a Forgejo Actions run's: the job's log, the step's secrets, the run's page, which lists the artifact.
func onForgejo(env func(string) string) platform {
	return platform{
		notice:     func(s string) { log.Println(s) },
		keyHint:    "in the step's env, from a secret",
		deniedHint: "FORGEJO_TOKEN needs write access to the repository and its pull requests",
		link:       fmt.Sprintf("%s/%s/actions/runs/%s", env("GITHUB_SERVER_URL"), env("GITHUB_REPOSITORY"), env("GITHUB_RUN_NUMBER")),
		statuses:   true,
	}
}

// ciForgejo is the forge on FORGEJO_TOKEN, a bot user's token in a secret: what it posts is that user's.
func ciForgejo(env func(string) string, cfg forgejo.Config) (forge.Forge, *forge.Event, error) {
	e, err := forgejoEvent(env)
	if err != nil {
		return nil, nil, err
	}
	if cfg.Token == "" {
		return nil, nil, errors.New("FORGEJO_TOKEN is empty: a bot user's access token (write:repository, write:issue, read:user) in a secret, in the step's env")
	}
	cfg.URL = cmp.Or(cfg.URL, env("GITHUB_SERVER_URL"))
	h, err := forgejo.Login(cfg)
	if err != nil {
		return nil, nil, err
	}
	return h, e, nil
}

// forgejoEvent is the PR of a Forgejo Actions run: its event payload is Forgejo's webhook. A skip says why the run
// isn't one to review.
func forgejoEvent(env func(string) string) (*forge.Event, error) {
	if n := env("GITHUB_EVENT_NAME"); n != "pull_request" {
		return nil, fmt.Errorf("a %s run: diffharbor ci reviews pull_request runs (pull_request_target would hand a fork's code your secrets)", n)
	}
	b, err := os.ReadFile(env("GITHUB_EVENT_PATH"))
	if err != nil {
		return nil, err
	}
	e, err := forgejo.Read("pull_request", b)
	switch {
	case err != nil:
		return nil, fmt.Errorf("GITHUB_EVENT_PATH: %w", err)
	case e == nil || !server.Reviews(e):
		return nil, skip("Nothing to review on this run's event.")
	case e.PullRequest.Head.Repo.ID != e.Repository.ID:
		return nil, skip("A fork's PR: its run gets no secrets and a read-only token, so it isn't reviewed.")
	}
	// Forgejo counts a job's attempts, but runners before v12.1.0 hand the job 1 or nothing: a re-run there reviews as
	// a first run would.
	if n, _ := strconv.Atoi(env("GITHUB_RUN_ATTEMPT")); n > 1 {
		e.Action = "manual" // a re-run asks for a review, as `@bot review` does on the server
	}
	return e, nil
}

// ciGitHub is the forge on the run's token, the action's token input or GITHUB_TOKEN: what it posts is
// github-actions[bot]'s.
func ciGitHub(env func(string) string) (forge.Forge, *forge.Event, error) {
	e, err := githubEvent(env)
	if err != nil {
		return nil, nil, err
	}
	token := cmp.Or(env("INPUT_TOKEN"), env("GITHUB_TOKEN"))
	if token == "" {
		return nil, nil, errors.New("no token: the action's token input, or GITHUB_TOKEN in the step's env")
	}
	return github.UseToken(token), e, nil
}

// githubEvent is the PR of a GitHub Actions run: its event payload is the webhook's. A skip says why the run isn't
// one to review.
func githubEvent(env func(string) string) (*forge.Event, error) {
	if n := env("GITHUB_EVENT_NAME"); n != "pull_request" {
		return nil, fmt.Errorf("a %s run: diffharbor ci reviews pull_request runs (pull_request_target would hand a fork's code your secrets)", n)
	}
	if u := env("GITHUB_API_URL"); u != "" && u != github.APIURL {
		return nil, fmt.Errorf("%s: GitHub Enterprise Server isn't supported yet", u)
	}
	b, err := os.ReadFile(env("GITHUB_EVENT_PATH"))
	if err != nil {
		return nil, err
	}
	e := &forge.Event{Kind: "pull_request", Forge: "github"}
	if err := json.Unmarshal(b, e); err != nil {
		return nil, fmt.Errorf("GITHUB_EVENT_PATH: %w", err)
	}
	switch {
	case env("GITHUB_ACTOR") == "dependabot[bot]":
		return nil, skip("Dependabot's runs get no secrets: its PRs aren't reviewed.")
	case e.PullRequest.Head.Repo.ID != e.Repository.ID: // 0: the fork is gone
		return nil, skip("A fork's PR: its run gets no secrets and a read-only token, so it isn't reviewed.")
	case !server.Reviews(e):
		return nil, skip(fmt.Sprintf("Nothing to review on %q.", e.Action))
	}
	if n, _ := strconv.Atoi(env("GITHUB_RUN_ATTEMPT")); n > 1 {
		e.Action = "manual" // a re-run asks for a review, as `@bot review` does on the server
	}
	return e, nil
}

// ciGitLab is the forge on GITLAB_TOKEN, a project access token in a CI/CD variable: the job's CI_JOB_TOKEN can't
// comment.
func ciGitLab(env func(string) string, cfg gitlab.Config) (forge.Forge, *forge.Event, error) {
	e, err := gitlabEvent(env)
	if err != nil {
		return nil, nil, err
	}
	if cfg.Token == "" {
		return nil, nil, errors.New("GITLAB_TOKEN is empty: a project access token (role Developer, scope api) in a CI/CD variable; CI_JOB_TOKEN can't comment")
	}
	cfg.URL = cmp.Or(cfg.URL, env("CI_SERVER_URL"))
	h, err := gitlab.Login(cfg)
	if err != nil {
		return nil, nil, err
	}
	pipeline, _ := strconv.ParseInt(env("CI_PIPELINE_ID"), 10, 64)
	switch again, err := gitlab.Retried(e.Repository.ID, pipeline, env("CI_JOB_NAME")); {
	case err != nil:
		log.Println("ci: retried:", err) // as a first run: a head reviewed already skips
	case again:
		e.Action = "manual" // a retry asks for a review, as `@bot review` does on the server
	}
	return h, e, nil
}

// gitlabEvent is the merge request of a GitLab pipeline from its predefined variables: a merge request pipeline's, or
// in a project of branch pipelines the branch's open one in the project. Refresh reads the rest. A skip says why the
// pipeline isn't one to review.
func gitlabEvent(env func(string) string) (*forge.Event, error) {
	mrs := env("CI_OPEN_MERGE_REQUESTS") // the branch's, "group/project!12,…" by their target projects
	if n := env("CI_MERGE_REQUEST_IID"); n != "" {
		mrs = env("CI_MERGE_REQUEST_PROJECT_PATH") + "!" + n
	}
	iid := 0
	for r := range strings.SplitSeq(mrs, ",") {
		if p, n, _ := strings.Cut(r, "!"); p == env("CI_PROJECT_PATH") && iid == 0 {
			iid, _ = strconv.Atoi(n)
		}
	}
	switch {
	case mrs == "":
		return nil, errors.New("no merge request: the job runs in merge request pipelines, or in those of a branch with an open one (ci/gitlab.yml's rules)")
	case iid == 0:
		return nil, skip("A fork's pipeline gets none of the project's CI/CD variables: a maintainer can run it in the project.")
	case env("CI_MERGE_REQUEST_EVENT_TYPE") == "merge_train":
		return nil, skip("A merge train's pipeline: the merge request's own pipelines reviewed it.")
	}
	id, err := strconv.ParseInt(env("CI_PROJECT_ID"), 10, 64)
	if err != nil {
		return nil, fmt.Errorf("CI_PROJECT_ID: %w", err)
	}
	e := &forge.Event{Kind: "pull_request", Forge: "gitlab", Action: "synchronize"} // a push: incremental after the first
	e.Repository.ID, e.Repository.FullName, e.Repository.DefaultBranch = id, env("CI_PROJECT_PATH"), env("CI_DEFAULT_BRANCH")
	e.Repository.CloneURL = env("CI_PROJECT_URL") + ".git"
	e.Repository.Visibility = "public" // internal too, as from a webhook (forge.Event.Private)
	if env("CI_PROJECT_VISIBILITY") == "private" {
		e.Repository.Visibility = "private"
	}
	e.PullRequest.Number = iid
	e.Sender.Login = env("GITLAB_USER_LOGIN")
	return e, nil
}

// ciForge keeps the review's last commit status: the job's exit code. Only GitHub gets the status as well: on GitLab
// the job is the pipeline's. A comment or review the forge refuses (forge.ErrDenied) stops the review and fails the
// job: it would spend the model's tokens on findings it can't post, as the walkthrough only logs a failed write.
type ciForge struct {
	forge.Forge
	statuses bool
	state    string
	stop     context.CancelFunc
	denied   error // the refused write's
}

// Bot is none: nobody answers a comment in a CI job, so the walkthrough asks for a re-run of the job instead.
func (*ciForge) Bot() string { return "" }

// exit is the job's exit code after a review that returned err: 1 when the token may not comment, the last status is
// failure or error, or the review set none (it didn't reach the PR: a token, a permission, the job's to fix). A failed
// review's status is success under review.yaml's allow_failure (the default): so is the job.
func (f *ciForge) exit(err error) int {
	if f.denied != nil || f.state == "failure" || f.state == "error" || err != nil && f.state == "" {
		return 1
	}
	return 0
}

func (f *ciForge) Open(e *forge.Event) (forge.PR, error) {
	p, err := f.Forge.Open(e)
	if err != nil {
		return nil, err
	}
	return ciPR{p, f}, nil
}

type ciPR struct {
	forge.PR
	f *ciForge
}

func (p ciPR) Status(sha, state, desc string) {
	p.f.state = state
	log.Println("status:", state, desc)
	if p.f.statuses {
		p.PR.Status(sha, state, desc)
	}
}

func (p ciPR) Note(id int64, body string) (int64, error) {
	n, err := p.PR.Note(id, body)
	p.f.refused(err)
	return n, err
}

// Post is Note's for the findings: a token that may comment but not review (GitHub's issues: write alone) fails the job.
func (p ciPR) Post(sha string, r review.Result, threads []forge.Thread, raw, footer string) (int, error) {
	n, err := p.PR.Post(sha, r, threads, raw, footer)
	p.f.refused(err)
	return n, err
}

// refused keeps err when the forge refused the token a write (forge.ErrDenied), and stops the review.
func (f *ciForge) refused(err error) {
	if errors.Is(err, forge.ErrDenied) {
		f.denied = cmp.Or(f.denied, err)
		f.stop()
	}
}
