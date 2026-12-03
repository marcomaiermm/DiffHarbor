package main

import (
	"cmp"
	"context"
	"diffharbor/internal/agent"
	"diffharbor/internal/forge"
	"diffharbor/internal/forge/github"
	"diffharbor/internal/forge/gitlab"
	"diffharbor/internal/job"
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

// ci reviews the PR of the CI job it runs in, a GitHub Actions pull_request run or a GitLab merge request's pipeline,
// as the server reviews a push: the job's env is the webhook, its token the App's. It returns the exit code: 1 when
// the review's commit status is failure or error, as a required check reads it, the token can't do its part, or no
// model has a key.
func ci(gl gitlab.Config) int {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM) // a cancelled run stops the review
	defer stop()
	var (
		f   forge.Forge
		e   *forge.Event
		err error
	)
	gh := os.Getenv("GITHUB_ACTIONS") == "true"
	switch {
	case gh:
		f, e, err = ciGitHub(os.Getenv)
	case os.Getenv("GITLAB_CI") == "true":
		f, e, err = ciGitLab(os.Getenv, gl)
	default:
		err = errors.New("not in GitHub Actions or GitLab CI")
	}
	var why skip
	switch {
	case errors.As(err, &why):
		if gh {
			fmt.Println("::notice title=DiffHarbor::" + string(why))
		} else {
			log.Println(why)
		}
		return 0
	case err != nil:
		log.Println("ci:", err)
		return 1
	}
	if err := modelReady(); err != nil {
		hint := "as a masked CI/CD variable that isn't protected (merge request pipelines run on unprotected branches)"
		if gh {
			hint = "in the action step's env, from a secret"
		}
		log.Printf("ci: no model can review: %v. Set a model key %s, see https://marcomaiermm.github.io/DiffHarbor/configuration/#models", err, hint)
		return 1
	}
	// The report: in REPORT_S3_URL's bucket for REPORT_URL's server to serve (configure), else a file for the CI.
	switch {
	case job.ReportS3 != nil && job.ReportURL == "":
		log.Println("ci: REPORT_S3_URL needs REPORT_URL, the server that serves the bucket's reports")
		return 1
	case job.ReportS3 == nil: // REPORT_URL alone would serve from this job's disk, gone after it
		job.ReportURL, job.ReportFile, job.ReportLink = "", reportFile, reportLink(os.Getenv, gh)
		// a reused build dir (GIT_STRATEGY none, a self-hosted runner) may hold another PR's: it isn't this run's
		if err := os.Remove(reportFile); err != nil && !errors.Is(err, fs.ErrNotExist) {
			log.Println("ci:", err)
			return 1
		}
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	c := &ciForge{Forge: f, statuses: gh, stop: cancel}
	err = job.Review(ctx, c, e, "")
	switch {
	case c.denied != nil:
		hint := "GITLAB_TOKEN needs the Developer role and the api scope"
		if gh {
			hint = "the workflow's permissions need pull-requests: write"
		}
		log.Printf("ci: the token may not comment, %s: %v", hint, c.denied)
		return 1
	case err != nil:
		log.Println(e.Key(), err)
	}
	// A failed review's status is success under review.json's allow_failure (the default): so is the job. One that
	// never set a status didn't reach the PR (a token, a permission): that is the job's to fix.
	if c.state == "failure" || c.state == "error" || err != nil && c.state == "" {
		return 1
	}
	return 0
}

// modelReady is an error when neither the review model nor its fallback has a key, as a CI job has no ChatGPT login:
// no pass could run, and the review would clone the PR and run the checks first, then fail as a green job under
// allow_failure.
func modelReady() error {
	err := agent.Check()
	if err == nil {
		return nil
	}
	fm := agent.FallbackFor(cmp.Or(agent.Model, agent.Default()), "review")
	if p, _, _ := strings.Cut(fm, "/"); fm != "" && agent.Available(p) {
		log.Println("ci:", err) // as the server says it: the fallback may serve
		return nil
	}
	return err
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

// reportLink is where the walkthrough links the report file: GitLab's job artifact (shown with GitLab Pages, else a
// download), or the GitHub run's page, which lists the artifact the action uploads.
func reportLink(env func(string) string, gh bool) string {
	if gh {
		return fmt.Sprintf("%s/%s/actions/runs/%s", env("GITHUB_SERVER_URL"), env("GITHUB_REPOSITORY"), env("GITHUB_RUN_ID"))
	}
	return env("CI_JOB_URL") + "/artifacts/file/" + reportFile
}

// ciForge keeps the review's last commit status: the job's exit code. Only GitHub gets the status as well: on GitLab
// the job is the pipeline's. A comment the forge refuses (forge.ErrDenied) stops the review: it would spend the
// model's tokens on findings it can't post, as the walkthrough only logs a failed write.
type ciForge struct {
	forge.Forge
	statuses bool
	state    string
	stop     context.CancelFunc
	denied   error // the refused comment's
}

// Bot is none: nobody answers a comment in a CI job, so the walkthrough asks for a re-run of the job instead.
func (*ciForge) Bot() string { return "" }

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
	if errors.Is(err, forge.ErrDenied) {
		p.f.denied = cmp.Or(p.f.denied, err)
		p.f.stop()
	}
	return n, err
}
