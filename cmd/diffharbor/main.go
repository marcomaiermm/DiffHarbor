// GitHub/GitLab webhook -> checks + Pi review + Pi verification -> one PR review with inline comments. Stdlib, golang.org/x/tools (VTA) and Charm (the CLI's terminal UI).
//
//	diffharbor serve serve on :3000; diffharbor alone does too without a terminal or with DATA_DIR set
//	diffharbor login log in to a model subscription (ChatGPT/Codex) in Pi, stored in $DATA_DIR/pi
//	diffharbor dry   review `git diff HEAD` of cwd, print JSON
//	diffharbor stats [repo] print what became of the findings of closed PRs, per repo: owner/repo, gitlab/group/project
//	diffharbor ci    review the PR of the GitHub Actions or GitLab CI job it runs in
//	diffharbor vta   the calls VTA resolves in the Go module of cwd (report runs it)
//	diffharbor init|review|connect|server|skill|update|version  the CLI for the dev loop, see cli.go
//	go test         self-check
package main

import (
	"cmp"
	"context"
	"diffharbor/internal/agent"
	"diffharbor/internal/checks"
	"diffharbor/internal/forge/forgejo"
	"diffharbor/internal/forge/github"
	"diffharbor/internal/forge/gitlab"
	"diffharbor/internal/job"
	"diffharbor/internal/knowledge"
	"diffharbor/internal/proc"
	"diffharbor/internal/report"
	"diffharbor/internal/review"
	"diffharbor/internal/server"
	"diffharbor/internal/store"
	"diffharbor/internal/ticket"
	"diffharbor/internal/vault"
	"encoding/json"
	"fmt"
	"log"
	"os"
	"os/exec"
	"os/signal"
	"slices"
	"strconv"
	"strings"
)

// version is set at build time: -ldflags "-X main.version=..."
var version = "dev"

func dry() error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt) // Ctrl-C kills the passes' process groups too
	defer stop()
	context.AfterFunc(ctx, stop) // a second Ctrl-C kills dry
	sb, err := agent.Workspace(ctx, "")
	if err != nil {
		return err
	}
	defer sb.Close()
	cwd, err := os.Getwd()
	if err != nil {
		return err
	}
	r, stats, err := review.Tree(ctx, sb, cwd, "", nil, false)
	if err != nil {
		return err
	}
	b, _ := json.MarshalIndent(r, "", "  ")
	fmt.Println(string(b), "\n"+stats)
	fmt.Fprintln(os.Stderr, agent.Usage(context.Background(), sb))
	return nil
}

// login opens Pi on the bot's credential store; Pi refreshes the token from then on.
func login() error {
	fmt.Println("In Pi: /login -> OpenAI (ChatGPT Plus/Pro) -> Device code login, then /quit.")
	c := exec.Command("pi")
	c.Env = slices.DeleteFunc(os.Environ(), func(e string) bool { return strings.HasPrefix(e, "REPORT_S3_") }) // the server's
	c.Env = append(c.Env, "PI_CODING_AGENT_DIR="+agent.AuthDir())
	c.Stdin, c.Stdout, c.Stderr = os.Stdin, os.Stdout, os.Stderr
	if err := c.Run(); err != nil {
		return err
	}
	_, err := agent.OpenAIToken()
	return err
}

// configure reads the server's settings from the env, the one place that does. Model keys and
// <PROVIDER>_BASE_URL stay in the env: Pi's passes take them by name (agent.Matrix, agent.Workspace).
func configure() server.Config {
	proc.DataDir = cmp.Or(os.Getenv("DATA_DIR"), proc.DataDir)
	proc.CacheDir = cmp.Or(os.Getenv("CACHE_DIR"), proc.CacheDir)
	agent.Model, agent.VerifyModel = os.Getenv("REVIEW_MODEL"), os.Getenv("VERIFY_MODEL")
	agent.FallbackModel, agent.FallbackVerifyModel = os.Getenv("FALLBACK_MODEL"), os.Getenv("FALLBACK_VERIFY_MODEL")
	agent.Inversion = os.Getenv("MODEL_INVERSION")
	for m := range strings.SplitSeq(os.Getenv("ROUTE_MODELS"), ",") {
		if m = strings.TrimSpace(m); m != "" {
			agent.RouteModels = append(agent.RouteModels, m)
		}
	}
	ticket.URL, ticket.APIKey = os.Getenv("ITSAPLAN_URL"), os.Getenv("ITSAPLAN_API_KEY")
	ticket.LinearKey, ticket.Provider = os.Getenv("LINEAR_API_KEY"), os.Getenv("TICKET_PROVIDER")
	job.ReportURL = strings.TrimSuffix(os.Getenv("REPORT_URL"), "/")
	if v := os.Getenv("REVIEW_AUTHORS"); v != "" {
		var err error
		if job.ReviewAuthors, err = job.ParseAuthors(v); err != nil {
			log.Fatal("REVIEW_AUTHORS: ", err)
		}
	}
	if u := os.Getenv("REPORT_S3_URL"); u != "" {
		s, err := store.NewS3(u, os.Getenv("REPORT_S3_ACCESS_KEY"), os.Getenv("REPORT_S3_SECRET_KEY"),
			cmp.Or(os.Getenv("REPORT_S3_REGION"), "us-east-1"))
		if err != nil {
			log.Fatal(err)
		}
		job.ReportS3 = s
	}
	// MAX_JOBS>1 runs jobs of different repos at once, from 3 on reviews of one repo's PRs too: they share /tmp, /var/tmp, /dev/shm, the loopback network, the
	// process list and the container's limits. Fine when all repos are one team's; keep 1 when untrusted repos of
	// different owners are reviewed side by side.
	jobs, err := strconv.Atoi(cmp.Or(os.Getenv("MAX_JOBS"), "1"))
	if err != nil || jobs < 1 {
		log.Fatalf("MAX_JOBS=%q: want a positive number of jobs that run at once", os.Getenv("MAX_JOBS"))
	}
	return server.Config{
		MaxJobs: jobs,
		GitHub: github.Config{
			AppID: os.Getenv("GITHUB_APP_ID"), KeyB64: os.Getenv("GITHUB_APP_PRIVATE_KEY_B64"), Secret: os.Getenv("GITHUB_WEBHOOK_SECRET"),
		},
		GitLab: gitlab.Config{
			URL: os.Getenv("GITLAB_URL"), Token: os.Getenv("GITLAB_TOKEN"), ReadToken: os.Getenv("GITLAB_READ_TOKEN"),
			Secret: os.Getenv("GITLAB_WEBHOOK_SECRET"), Findings: os.Getenv("GITLAB_FINDINGS"),
			Aliases: os.Getenv("GITLAB_BOT_ALIASES"),
		},
		Forgejo: forgejo.Config{
			URL: os.Getenv("FORGEJO_URL"), Token: os.Getenv("FORGEJO_TOKEN"), ReadToken: os.Getenv("FORGEJO_READ_TOKEN"),
			Secret: os.Getenv("FORGEJO_WEBHOOK_SECRET"),
		},
	}
}

func main() {
	if len(os.Args) > 1 && os.Args[1] == "vta" { // report's, in a job's sandbox: stdout is its answer
		if err := report.VTA(); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}
	cmd := ""
	if len(os.Args) > 1 {
		cmd = os.Args[1]
	}
	if cli(cmd, os.Args[min(2, len(os.Args)):]) { // the CLI's, see usage
		return
	}
	log.Printf("diffharbor %s", version)
	job.Version = version
	cfg := configure()
	if len(os.Args) > 1 && os.Args[1] == "stats" {
		if len(os.Args) > 3 {
			log.Fatal("usage: diffharbor stats [owner/repo | gitlab/group/project]")
		}
		repo := ""
		if len(os.Args) > 2 {
			repo = os.Args[2]
		}
		if err := job.Stats(os.Stdout, repo); err != nil {
			log.Fatal(err)
		}
		return
	}
	if proc.AsPi { // git and Pi run as a repo's user, next to the PR's code: they get the vault's tokens, not the keys
		if err := vault.Start(); err != nil {
			log.Fatal(err)
		}
	}
	if _, err := ticket.Active(); err != nil {
		log.Fatal(err)
	}
	if _, err := checks.Registries(""); err != nil {
		log.Fatal(err)
	}
	if _, err := knowledge.Remotes(""); err != nil {
		log.Fatal(err)
	}
	if err := report.Load(os.Getenv("TEMPLATE_DIR")); err != nil {
		log.Fatal(err)
	}
	if len(os.Args) > 1 && os.Args[1] == "login" {
		if err := login(); err != nil {
			log.Fatal(err)
		}
		return
	}
	if len(os.Args) > 1 && os.Args[1] == "dry" {
		agent.NoFallback = true // the configured model only: a usage limit stops it
		if err := dry(); err != nil {
			log.Fatal(err)
		}
		return
	}
	if len(os.Args) > 1 && os.Args[1] == "ci" {
		os.Exit(ci(cfg.GitLab, cfg.Forgejo))
	}
	if err := job.MoveReports(); err != nil {
		log.Println("moving the reports to S3:", err) // the next start tries again; DeleteReports deletes them on disk too
	}
	server.Serve(cfg)
}
