package main

// The CLI for the dev loop: review local changes on a DiffHarbor server, update the binary, install the agent skill.

import (
	"bufio"
	"bytes"
	"cmp"
	"context"
	"diffharbor/cmd/diffharbor/tui"
	"diffharbor/internal/proc"
	"diffharbor/internal/review"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"
)

const usage = `diffharbor init              set up a server, a model and the coding agents' skill, step by step
diffharbor                   the start page, in a terminal: reviews, findings, server
diffharbor review [--uncommitted | --base <ref>] [--full] [--plain | --json | --agent]
      review the branch since its merge-base with the default branch, uncommitted and untracked files too;
      again, it reads only what changed since, --full everything; opens in a terminal, --plain prints it
diffharbor show [--plain | --json | --agent]
      the last review of this branch again
diffharbor connect <url> [--token <token>]
      use the DiffHarbor server at url; the token is in its DATA_DIR/cli-token
diffharbor server install | status | logs | uninstall
      a server on this machine, in a container: diffharbor server -h
diffharbor skill             print the coding agents' guide
diffharbor skill install [--force] | status | remove
      send the coding agents found here to that guide; --force replaces another skill named diffharbor
diffharbor update            install the latest release
diffharbor version
diffharbor serve             serve the webhooks (the image's command)

DIFFHARBOR_URL and DIFFHARBOR_TOKEN stand in for connect's.
Exit codes: 0 done, 1 failed, 2 wrong usage, 4 server not reachable, 130 interrupted.
`

// startPage reports whether a bare diffharbor is a person at a terminal. A start command without serve, from before
// there was one, still starts the server: without a terminal, or with DATA_DIR, which the image sets.
func startPage() bool {
	return os.Getenv("DATA_DIR") == "" && isTerminal(os.Stdin) && isTerminal(os.Stdout)
}

// cli runs the CLI's commands and reports whether cmd is one. The server's are main's.
func cli(cmd string, args []string) bool {
	var err error
	switch cmd {
	case "serve", "stats", "login", "dry", "ci":
		return false
	case "":
		if !startPage() {
			return false
		}
		err = openTUI(tui.Start{})
	case "init":
		err = initCmd(args)
	case "connect":
		err = connectCmd(args)
	case "review":
		err = reviewCmd(args)
	case "show":
		err = showCmd(args)
	case "server":
		err = serverCmd(args)
	case "skill":
		err = skillCmd(args)
	case "update":
		var exe string
		if exe, err = os.Executable(); err == nil {
			if exe, err = filepath.EvalSymlinks(exe); err == nil {
				err = update(exe)
			}
		}
	case "version", "--version":
		fmt.Println(version)
	case "help", "--help", "-h":
		fmt.Print(usage)
	default: // a typo must not start a server
		err = fmt.Errorf("%w: no command %q, see diffharbor help", errUsage, cmd)
	}
	if errors.Is(err, flag.ErrHelp) { // flag printed it
		return true
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "diffharbor:", err)
		os.Exit(exitCode(err))
	}
	return true
}

// The errors a script or an agent can act on have an exit code of their own; the docs list them.
var (
	errUsage       = errors.New("usage")
	errUnreachable = errors.New("can't reach the server")
	errInterrupted = errors.New("interrupted")
)

// usageErr is a flag set's parse error, -h's as it is.
func usageErr(err error) error {
	if errors.Is(err, flag.ErrHelp) {
		return err
	}
	return fmt.Errorf("%w: %w", errUsage, err)
}

func exitCode(err error) int {
	switch {
	case errors.Is(err, errUsage):
		return 2
	case errors.Is(err, errUnreachable):
		return 4
	case errors.Is(err, errInterrupted):
		return 130
	}
	return 1
}

// target is the DiffHarbor server the CLI reviews on.
type target struct {
	URL   string `json:"url"`
	Token string `json:"token"`
}

func serverFile() (string, error) {
	d, err := os.UserConfigDir()
	return filepath.Join(d, "diffharbor", "server.json"), err
}

// connected is the server connect saved, DIFFHARBOR_URL and DIFFHARBOR_TOKEN over it.
func connected() (target, error) {
	var s target
	if f, err := serverFile(); err == nil {
		if b, err := os.ReadFile(f); err == nil { //nolint:gosec // the user's config
			if err := json.Unmarshal(b, &s); err != nil {
				return s, fmt.Errorf("%s: %w", f, err)
			}
		}
	}
	s.URL, s.Token = cmp.Or(os.Getenv("DIFFHARBOR_URL"), s.URL), cmp.Or(os.Getenv("DIFFHARBOR_TOKEN"), s.Token)
	if s.URL == "" || s.Token == "" {
		return s, errors.New("no server: diffharbor connect <url>, or set DIFFHARBOR_URL and DIFFHARBOR_TOKEN")
	}
	return s, nil
}

// do sends a request to s with its token.
func (s target) do(ctx context.Context, method, path string, body io.Reader) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, method, strings.TrimSuffix(s.URL, "/")+path, body)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+s.Token)
	resp, err := http.DefaultTransport.RoundTrip(req) // no redirect: it would drop the token, or send it elsewhere
	if err != nil {
		return nil, fmt.Errorf("%w: %w", errUnreachable, err)
	}
	if resp.StatusCode/100 != 2 {
		defer resp.Body.Close()
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<10))
		return nil, fmt.Errorf("%s: %s %s", s.URL, resp.Status, strings.TrimSpace(string(b)))
	}
	return resp, nil
}

// check asks s for its API and so its token.
func (s target) check(ctx context.Context) error {
	_, err := s.info(ctx)
	return err
}

// info is check, and whether s takes the last review along with the next one.
func (s target) info(ctx context.Context) (earlier bool, err error) {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	resp, err := s.do(ctx, http.MethodGet, "/cli", nil)
	if err != nil {
		return false, err
	}
	defer resp.Body.Close()
	var info struct{ API, Earlier int }
	if err := json.NewDecoder(resp.Body).Decode(&info); err != nil || info.API != 1 {
		return false, fmt.Errorf("%s: no DiffHarbor server of this CLI's API (1): diffharbor update, or update the server", s.URL)
	}
	return info.Earlier > 0, nil
}

// connectCmd checks the server and saves it for review.
func connectCmd(args []string) error {
	fs := flag.NewFlagSet("connect", flag.ContinueOnError)
	token := fs.String("token", os.Getenv("DIFFHARBOR_TOKEN"), "the server's CLI token (its DATA_DIR/cli-token); asked for when not given")
	var rest []string // the url before the flags too: flag stops at the first argument
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		rest, args = args[:1], args[1:]
	}
	if err := fs.Parse(args); err != nil {
		return usageErr(err)
	}
	if rest = append(rest, fs.Args()...); len(rest) != 1 {
		return fmt.Errorf("%w: diffharbor connect <url> [--token <token>]", errUsage)
	}
	u, err := serverURL(rest[0])
	if err != nil {
		return usageErr(err)
	}
	s := target{URL: u, Token: strings.TrimSpace(*token)}
	s.warnPlain()
	if s.Token == "" {
		fmt.Fprint(os.Stderr, "Token (the server's DATA_DIR/cli-token): ")
		l, err := bufio.NewReader(os.Stdin).ReadString('\n')
		if err != nil && l == "" {
			return err
		}
		s.Token = strings.TrimSpace(l)
	}
	if err := s.check(context.Background()); err != nil {
		return err
	}
	f, err := s.save()
	if err != nil {
		return err
	}
	fmt.Println("connected to", s.URL, "("+f+")")
	return nil
}

// save makes s the server review uses and returns the file that holds it.
func (s target) save() (string, error) {
	f, err := serverFile()
	if err != nil {
		return "", err
	}
	b, _ := json.Marshal(s)
	return f, proc.WriteAtomic(f, b)
}

// warnPlain warns when s is reached unencrypted over the network.
func (s target) warnPlain() {
	if u, err := url.Parse(s.URL); err == nil && u.Scheme == "http" && !loopback(u.Hostname()) {
		fmt.Fprintln(os.Stderr, "warning: http to another machine sends your code and the token unencrypted, use https")
	}
}

func loopback(host string) bool {
	ip := net.ParseIP(host)
	return host == "localhost" || ip != nil && ip.IsLoopback()
}

// reviewOpts are review's flags.
type reviewOpts struct {
	uncommitted  bool
	base, format string // format: text, json or agent
	full         bool   // read everything again
	plain        bool   // print it, also in a terminal
}

// scope names what o reviews, for the review kept of it.
func (o reviewOpts) scope() string {
	switch {
	case o.uncommitted:
		return "uncommitted"
	case o.base != "":
		return "base:" + o.base
	}
	return "branch"
}

func parseReview(args []string) (reviewOpts, error) {
	var o reviewOpts
	fs := flag.NewFlagSet("review", flag.ContinueOnError)
	fs.BoolVar(&o.uncommitted, "uncommitted", false, "review only what isn't committed")
	fs.StringVar(&o.base, "base", "", "review the branch since its merge-base with `ref` (default: origin's default branch)")
	fs.BoolVar(&o.full, "full", false, "read the whole change again, not only what changed since the last review")
	fs.BoolVar(&o.plain, "plain", false, "print the review in a terminal too, instead of opening it")
	asJSON := fs.Bool("json", false, "print the review as JSON")
	asAgent := fs.Bool("agent", false, "print a JSON object per finding and a summary line, for coding agents")
	if err := fs.Parse(args); err != nil {
		return o, usageErr(err)
	}
	switch {
	case fs.NArg() > 0:
		return o, fmt.Errorf("%w: review takes no arguments: %q", errUsage, fs.Args())
	case o.uncommitted && o.base != "":
		return o, fmt.Errorf("%w: --uncommitted or --base, not both", errUsage)
	}
	return o, o.setFormat(*asJSON, *asAgent)
}

// setFormat takes the flags for how a review is printed.
func (o *reviewOpts) setFormat(asJSON, asAgent bool) error {
	switch {
	case asJSON && asAgent || o.plain && (asJSON || asAgent):
		return fmt.Errorf("%w: only one of --plain, --json and --agent", errUsage)
	case asJSON:
		o.format = "json"
	case asAgent:
		o.format = "agent"
	default:
		o.format = "text"
	}
	return nil
}

// screen reports whether the review opens in the terminal rather than being printed.
func (o reviewOpts) screen() bool {
	return o.format == "text" && !o.plain && isTerminal(os.Stdin) && isTerminal(os.Stdout)
}

func reviewCmd(args []string) error {
	o, err := parseReview(args)
	if err != nil {
		return err
	}
	if o.screen() {
		return openTUI(tui.Start{Review: o.scope(), Full: o.full})
	}
	s, err := connected()
	if err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM) // hangs up: the server stops the review
	defer stop()
	log.SetFlags(log.Ltime) // progress, on stderr
	if o.format == "agent" {
		log.SetOutput(io.Discard) // an agent reads stdout and stderr: its tokens
	}
	var done reviewed
	err = live(ctx, title("review on "+s.URL), func() (err error) {
		done, err = reviewOn(ctx, s, o, nil)
		return err
	})
	if ctx.Err() != nil {
		return errInterrupted
	}
	if err != nil {
		return err
	}
	if o.format != "agent" && done.last != nil && done.last.Stats != "" && !done.same {
		log.Print(done.last.Stats)
	}
	if ts, err := skillTargets(); err == nil && slices.ContainsFunc(ts, func(t skillTarget) bool { return t.state() == "outdated" }) {
		log.Print("your coding agents have an older skill: diffharbor skill install")
	}
	return done.print(o.format)
}

// showCmd opens the last review of the branch again, or prints its open findings.
func showCmd(args []string) error {
	var o reviewOpts
	fs := flag.NewFlagSet("show", flag.ContinueOnError)
	fs.BoolVar(&o.plain, "plain", false, "print the review in a terminal too, instead of opening it")
	asJSON := fs.Bool("json", false, "print the review as JSON")
	asAgent := fs.Bool("agent", false, "print a JSON object per finding and a summary line, for coding agents")
	if err := fs.Parse(args); err != nil {
		return usageErr(err)
	}
	if fs.NArg() > 0 {
		return fmt.Errorf("%w: show takes no arguments: %q", errUsage, fs.Args())
	}
	if err := o.setFormat(*asJSON, *asAgent); err != nil {
		return err
	}
	if o.screen() {
		return openTUI(tui.Start{Show: true})
	}
	ctx := context.Background()
	cwd, err := os.Getwd()
	if err != nil {
		return err
	}
	g, err := openRepo(ctx, cwd)
	if err != nil {
		return err
	}
	defer os.RemoveAll(g.tmp)
	last, err := lastReview(g.common, g.branch(ctx))
	if err != nil {
		return err
	}
	if last == nil {
		return fmt.Errorf("no review of %s yet: diffharbor review", g.branch(ctx))
	}
	return reviewed{last: last}.print(o.format) // whether the work tree changed since, only review looks
}

// reviewed is what a review came to.
type reviewed struct {
	last *tui.Review // as kept, with the earlier findings; nil: nothing changed against the base
	same bool        // nothing changed since the last review: this is that one
}

// print shows the open findings, of the last review and earlier ones.
func (d reviewed) print(format string) error {
	r, settled := review.Result{Comments: []review.Comment{}}, 0
	if d.last != nil {
		r = d.last.Result
		r.Summary, r.Failed = d.last.Summary, d.last.Failed
		r.Comments, r.FollowUps = d.last.Open()
		settled = d.last.Settled()
	}
	if format == "text" && colored(os.Stdout) {
		return showPretty(os.Stdout, r, settled, width(os.Stdout))
	}
	return show(os.Stdout, r, settled, d.same, format)
}

// reviewOn has s review cwd's changes, only what changed since the last review where there is one, and logs the
// steps. files, if not nil, gets the changed files first.
func reviewOn(ctx context.Context, s target, o reviewOpts, files func([]tui.File)) (reviewed, error) {
	began := time.Now()
	takesEarlier, err := s.info(ctx)
	if err != nil {
		return reviewed{}, err
	}
	cwd, err := os.Getwd()
	if err != nil {
		return reviewed{}, err
	}
	g, err := openRepo(ctx, cwd)
	if err != nil {
		return reviewed{}, err
	}
	defer os.RemoveAll(g.tmp)
	base, name, err := g.base(ctx, o.base, o.uncommitted)
	if err != nil {
		return reviewed{}, err
	}
	snap, changed, err := g.snapshot(ctx, base)
	if err != nil {
		return reviewed{}, err
	}
	if files != nil && len(changed) > 0 {
		files(changed)
	}
	tree, err := g.git(ctx, g.env(), "rev-parse", snap+"^{tree}")
	if err != nil {
		return reviewed{}, err
	}
	now := &tui.Review{Repo: g.common, Branch: g.branch(ctx), Scope: o.scope(), Against: name, Server: s.URL, Base: base, Head: snap, Tree: tree, Files: len(changed)}
	f, err := reviewFile(now.Repo, now.Branch, now.Scope)
	if err != nil {
		return reviewed{}, err
	}
	last, err := readReview(f)
	if err != nil { // a review without it costs more, one that refuses to run helps nobody
		log.Printf("the last review can't be read, reviewing everything: %v", err)
	}
	if len(changed) == 0 {
		log.Printf("no changes against %s", name)
		if last != nil { // reverted or merged: nothing is open here, what the person decided stays for the next change
			last.Findings = slices.DeleteFunc(last.Findings, func(f tui.Finding) bool { return f.State == tui.Open })
			now.Time, now.Server = time.Now(), last.Server // no server was asked
			now.Follow(last, review.Carry{})
			if err := saveReview(now, false); err != nil {
				log.Printf("the last review stays as it was: %v", err)
			}
		}
		return reviewed{}, nil
	}
	// Committed since, not fixed: this is another change. And another server gets neither the old one's findings nor its word.
	if last != nil && (o.uncommitted && last.Base != base || last.Server != s.URL) {
		last = nil
	}
	if last != nil && last.Base == base && last.Tree == tree && len(last.Failed) == 0 && !o.full {
		log.Printf("nothing changed since the last review, %s ago: --full reviews it again", ago(last.Time))
		return reviewed{last: last, same: true}, nil
	}
	var e *review.Earlier
	if last != nil && takesEarlier {
		e = new(last.Earlier())
		e.Full = o.full
	}
	log.Printf("%d file(s) against %s (%.12s)", len(changed), name, base)
	res, err := g.send(ctx, s, base, snap, e, false)
	if errors.Is(err, errNeedHistory) { // the server's first review of the repo, or it lost its copy
		log.Print("the server doesn't have the base yet: sending the history")
		res, err = g.send(ctx, s, base, snap, e, true)
	}
	if err != nil {
		return reviewed{}, err
	}
	now.Time, now.Took = time.Now(), time.Since(began)
	now.Summary, now.Stats, now.Failed = res.result.Summary, res.stats, res.result.Failed
	now.Result = res.result
	now.Result.Comments, now.Result.FollowUps = nil, nil
	for _, c := range byFile(res.result.Comments) {
		now.Findings = append(now.Findings, tui.Finding{Comment: c, State: tui.Open})
	}
	for _, c := range res.result.FollowUps {
		now.Findings = append(now.Findings, tui.Finding{Comment: c, State: tui.Open, FollowUp: true})
	}
	if res.carry != nil {
		now.Patches, now.Unread, now.Incremental, now.Read = res.carry.Patches, res.carry.Unread, res.carry.Incremental, res.carry.Files
		if e != nil {
			if cur, err := readReview(f); err == nil && cur != nil && cur.Time.Equal(last.Time) { // what the person decided meanwhile
				for i, c := range cur.Findings { // applied since it was sent: where to is known, the server only knows about the finding
					if c.State == tui.Applied && last.Findings[i].State != tui.Applied {
						delete(res.carry.Moved, i)
					}
				}
				last = cur
			}
			now.Follow(last, *res.carry)
		}
	}
	if err := saveReview(now, false); err != nil {
		log.Printf("the review can't be kept, the next one reads everything again: %v", err)
	}
	return reviewed{last: now}, nil
}

// ago is the time since t in the unit that fits.
func ago(t time.Time) string {
	d := time.Since(t)
	switch {
	case d < time.Minute:
		return "less than a minute"
	case d < time.Hour:
		return fmt.Sprintf("%d min", int(d.Minutes()))
	case d < 48*time.Hour:
		return fmt.Sprintf("%d h", int(d.Hours()))
	}
	return fmt.Sprintf("%d days", int(d.Hours()/24))
}

// repo is the checkout the CLI reviews, read only: the snapshot goes into a git dir of its own (tmp) that borrows
// the checkout's objects.
type repo struct {
	top, common, tmp, origin string
}

// git runs git in r's checkout with env, its stdout less the last newline (paths may end in spaces); nothing it does writes there (no index refresh).
func (r repo) git(ctx context.Context, env []string, args ...string) (string, error) {
	c := exec.CommandContext(ctx, "git", args...)
	c.Dir = r.top
	c.Env = append(os.Environ(), append([]string{"GIT_OPTIONAL_LOCKS=0"}, env...)...)
	c.WaitDelay = 5 * time.Second // a filter git started can hold the pipes after ctx kills git
	var out, stderr bytes.Buffer
	c.Stdout, c.Stderr = &out, &stderr
	if err := c.Run(); err != nil {
		return "", fmt.Errorf("git %s: %w: %s", args[0], err, strings.TrimSpace(stderr.String()))
	}
	return strings.TrimSuffix(out.String(), "\n"), nil
}

func openRepo(ctx context.Context, dir string) (repo, error) {
	r := repo{top: dir}
	top, err := r.git(ctx, []string{"LC_ALL=C"}, "rev-parse", "--show-toplevel") // git's own words, not a translation
	if err != nil && strings.Contains(err.Error(), "not a git repository") {
		return r, fmt.Errorf("%w: %s is not in a git repository, run it in the one to review", errUsage, dir)
	}
	if err != nil {
		return r, err
	}
	r.top = top
	if r.common, err = r.git(ctx, nil, "rev-parse", "--path-format=absolute", "--git-common-dir"); err != nil {
		return r, err
	}
	origin, _ := r.git(ctx, nil, "remote", "get-url", "origin")
	r.origin = strings.TrimSpace(origin) // a name for the server, not a path: trimmed as before
	r.tmp, err = os.MkdirTemp("", "diffharbor-")
	return r, err
}

// base is the commit the review diffs against, and its name: HEAD with uncommitted; else the merge-base of HEAD and
// ref, by default origin's default branch (origin/HEAD), else main or master.
func (r repo) base(ctx context.Context, ref string, uncommitted bool) (string, string, error) {
	head, err := r.git(ctx, nil, "rev-parse", "--verify", "HEAD^{commit}") // no commit yet: git says so
	if err != nil || uncommitted {
		return head, "HEAD", err
	}
	if ref == "" {
		ref, _ = r.git(ctx, nil, "symbolic-ref", "-q", "--short", "refs/remotes/origin/HEAD")
	}
	for _, c := range []string{"origin/main", "origin/master", "main", "master"} {
		if ref != "" {
			break
		}
		if _, err := r.git(ctx, nil, "rev-parse", "--verify", "-q", c+"^{commit}"); err == nil {
			ref = c
		}
	}
	if ref == "" {
		return "", "", errors.New("no default branch (origin/HEAD, main or master): name the base with --base, or review --uncommitted")
	}
	sha, err := r.git(ctx, nil, "merge-base", "HEAD", ref)
	if err != nil {
		return "", "", fmt.Errorf("no merge-base of HEAD and %s: %w", ref, err)
	}
	return sha, ref, nil
}

// snapRef is review.Unbundle's ref: the bundle's snapshot commit.
const snapRef = "refs/heads/diffharbor"

// env is git's env for r's own git dir: the checkout's work tree, objects borrowed from it, an index of its own.
func (r repo) env() []string {
	return []string{"GIT_DIR=" + filepath.Join(r.tmp, "git"), "GIT_WORK_TREE=" + r.top, "GIT_INDEX_FILE=" + filepath.Join(r.tmp, "index")}
}

// snapshot commits the work tree as it is, untracked files that aren't ignored too, on HEAD in r's git dir, and
// returns that commit and the files that differ from base.
func (r repo) snapshot(ctx context.Context, base string) (string, []tui.File, error) {
	head, err := r.git(ctx, nil, "rev-parse", "--verify", "HEAD^{commit}")
	if err != nil {
		return "", nil, err
	}
	gd := filepath.Join(r.tmp, "git")
	if _, err := r.git(ctx, nil, "init", "-q", "--bare", gd); err != nil {
		return "", nil, err
	}
	exclude := copyFile(filepath.Join(r.common, "info", "exclude"), filepath.Join(gd, "info", "exclude"))
	if errors.Is(exclude, os.ErrNotExist) {
		exclude = nil
	}
	err = errors.Join(exclude,
		os.WriteFile(filepath.Join(gd, "objects", "info", "alternates"), []byte(filepath.Join(r.common, "objects")+"\n"), 0o600))
	if err != nil {
		return "", nil, err
	}
	// The checkout's own core.excludesFile, which r's git dir doesn't read (the global one it does). -z keeps a
	// path that ends in a newline. Only exit 1, unset, may pass: any other config error stops the snapshot.
	ex, err := r.git(ctx, nil, "config", "-z", "--path", "core.excludesFile")
	var unset *exec.ExitError
	if err != nil && (!errors.As(err, &unset) || unset.ExitCode() != 1) {
		return "", nil, err
	}
	if ex = strings.TrimSuffix(ex, "\x00"); ex != "" {
		if _, err := r.git(ctx, r.env(), "config", "core.excludesFile", ex); err != nil {
			return "", nil, err
		}
	}
	// The checkout's index for its stat data: add hashes only what changed. Else, or when git can't use it, HEAD's.
	idx, _ := r.git(ctx, nil, "rev-parse", "--path-format=absolute", "--git-path", "index")
	tree, err := "", copyFile(idx, filepath.Join(r.tmp, "index"))
	if err == nil { // by the index's time git knows which files may have changed right after it: a newer copy hides them
		var fi os.FileInfo
		if fi, err = os.Stat(idx); err == nil {
			err = os.Chtimes(filepath.Join(r.tmp, "index"), fi.ModTime(), fi.ModTime())
		}
	}
	if err == nil {
		tree, err = r.writeTree(ctx, false, head)
	}
	if err != nil {
		if tree, err = r.writeTree(ctx, true, head); err != nil {
			return "", nil, err
		}
	}
	who := []string{"GIT_AUTHOR_NAME=diffharbor", "GIT_AUTHOR_EMAIL=cli@diffharbor", "GIT_COMMITTER_NAME=diffharbor", "GIT_COMMITTER_EMAIL=cli@diffharbor"}
	snap, err := r.git(ctx, append(r.env(), who...), "commit-tree", tree, "-p", head, "-m", "Uncommitted changes")
	if err != nil {
		return "", nil, err
	}
	if _, err := r.git(ctx, r.env(), "update-ref", snapRef, snap); err != nil {
		return "", nil, err
	}
	stat, err := r.git(ctx, r.env(), "diff", "--numstat", "-z", "--no-renames", base, snap)
	if err != nil {
		return "", nil, err
	}
	var files []tui.File
	for l := range strings.SplitSeq(stat, "\x00") {
		if p := strings.SplitN(l, "\t", 3); len(p) == 3 { // "-" for a binary file's lines: 0
			add, _ := strconv.Atoi(p[0])
			del, _ := strconv.Atoi(p[1])
			files = append(files, tui.File{Path: p[2], Add: add, Del: del})
		}
	}
	return snap, files, nil
}

// writeTree adds the work tree to r's index, fresh from head when reset, and writes it as a tree.
func (r repo) writeTree(ctx context.Context, reset bool, head string) (string, error) {
	if reset {
		if _, err := r.git(ctx, r.env(), "read-tree", head); err != nil {
			return "", err
		}
	}
	if _, err := r.git(ctx, r.env(), "add", "-A"); err != nil {
		return "", err
	}
	return r.git(ctx, r.env(), "write-tree")
}

func copyFile(from, to string) error {
	b, err := os.ReadFile(from) //nolint:gosec // the checkout's
	if err != nil {
		return err
	}
	return os.WriteFile(to, b, 0o600) //nolint:gosec // into our temp dir
}

// scpLike is an origin as user@host:path.
var scpLike = regexp.MustCompile(`^(?:[^@/]+@)?([^:/]+):(.+)$`)

// notName is what a dir's name can't keep in local/<dir>.
var notName = regexp.MustCompile(`[^A-Za-z0-9._-]`)

// name is the repo as the server names it: origin's host/path, without user or .git, a port kept; else local/<dir>.

func (r repo) name() string {
	o := r.origin
	host, p := "", ""
	if u, err := url.Parse(o); err == nil && u.Host != "" {
		host, p = u.Host, u.Path
	} else if m := scpLike.FindStringSubmatch(o); m != nil {
		host, p = m[1], m[2]
	}
	p = strings.Trim(strings.TrimSuffix(strings.Trim(p, "/"), ".git"), "/")
	if host == "" || p == "" {
		return "local/" + notName.ReplaceAllString(filepath.Base(r.top), "-")
	}
	return host + "/" + p
}

var errNeedHistory = errors.New("the server needs the history")

// answer is a review as the server sends it.
type answer struct {
	result review.Result
	stats  string
	carry  *review.Carry // nil from a server that doesn't know it
}

// send uploads snap with the history since base, all of it with full, to s's review and waits for its answer,
// logging its steps. e, if not nil, is what the last review left.
func (r repo) send(ctx context.Context, s target, base, snap string, e *review.Earlier, full bool) (answer, error) {
	f := filepath.Join(r.tmp, "review.bundle")
	args := []string{"bundle", "create", "-q", f, snapRef}
	if !full {
		args = append(args, "^"+base)
	}
	if _, err := r.git(ctx, r.env(), args...); err != nil {
		return answer{}, err
	}
	b, err := os.Open(f) //nolint:gosec // ours
	if err != nil {
		return answer{}, err
	}
	defer b.Close()
	q := url.Values{"repo": {r.name()}, "base": {base}, "head": {snap}}
	var body io.Reader = b
	if e != nil {
		j, err := json.Marshal(e)
		if err != nil {
			return answer{}, err
		}
		q.Set("earlier", strconv.Itoa(len(j)))
		body = io.MultiReader(bytes.NewReader(j), b)
	}
	resp, err := s.do(ctx, http.MethodPost, "/cli/review?"+q.Encode(), body)
	if err != nil {
		return answer{}, err
	}
	defer resp.Body.Close()
	return readEvents(resp.Body)
}

// readEvents reads POST /cli/review's answer: a JSON object per line, the last the result or an error.
func readEvents(body io.Reader) (answer, error) {
	dec := json.NewDecoder(body)
	for {
		var ev struct {
			Type, Status, Stats, Error, Need string
			Result                           *review.Result
			Failed                           []string
			Carry                            *review.Carry
		}
		if err := dec.Decode(&ev); err != nil {
			if errors.Is(err, io.EOF) {
				err = errors.New("the server ended the review without a result: see its log")
			}
			return answer{}, err
		}
		switch ev.Type {
		case "status":
			log.Print(ev.Status)
		case "result":
			if ev.Result == nil {
				return answer{}, errors.New("the server's result is empty")
			}
			ev.Result.Failed = ev.Failed // review.Result doesn't carry it in JSON
			return answer{*ev.Result, ev.Stats, ev.Carry}, nil
		case "error":
			if ev.Need == "history" {
				return answer{}, errNeedHistory
			}
			return answer{}, errors.New("the server: " + ev.Error)
		}
	}
}
