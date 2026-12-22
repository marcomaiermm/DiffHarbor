package main

// The CLI for the dev loop: review local changes on a DiffHarbor server, update the binary, install the agent skill.

import (
	"bufio"
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"diffharbor/internal/review"
	_ "embed"
	"encoding/hex"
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
	"runtime"
	"slices"
	"strings"
	"syscall"
	"time"
)

//go:embed skill.md
var skill string

const usage = `diffharbor connect <url> [--token <token>]
      use the DiffHarbor server at url; the token is in its DATA_DIR/cli-token
diffharbor review [--uncommitted | --base <ref>] [--json | --agent]
      review the branch since its merge-base with the default branch, uncommitted and untracked files too
diffharbor skill [install]   print the coding agents' skill, or install it
diffharbor update            install the latest release
diffharbor version
diffharbor                   serve the webhooks (the image's command)

DIFFHARBOR_URL and DIFFHARBOR_TOKEN stand in for connect's.
`

// cli runs the CLI's commands and reports whether cmd is one. The server's (serve, stats, login, dry, ci) are main's.
func cli(cmd string, args []string) bool {
	var err error
	switch cmd {
	case "connect":
		err = connectCmd(args)
	case "review":
		err = reviewCmd(args)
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
	default:
		return false
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "diffharbor:", err)
		os.Exit(1)
	}
	return true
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
		return nil, err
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
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	resp, err := s.do(ctx, http.MethodGet, "/cli", nil)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	var info struct{ API int }
	if err := json.NewDecoder(resp.Body).Decode(&info); err != nil || info.API != 1 {
		return fmt.Errorf("%s: no DiffHarbor server of this CLI's API (1): diffharbor update, or update the server", s.URL)
	}
	return nil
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
		return err
	}
	if rest = append(rest, fs.Args()...); len(rest) != 1 {
		return errors.New("usage: diffharbor connect <url> [--token <token>]")
	}
	u, err := url.Parse(rest[0])
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return fmt.Errorf("%q: want http(s)://host[:port]", rest[0])
	}
	if u.Scheme == "http" && !loopback(u.Hostname()) {
		fmt.Fprintln(os.Stderr, "warning: http to another machine sends your code and the token unencrypted, use https")
	}
	s := target{URL: strings.TrimSuffix(u.String(), "/"), Token: strings.TrimSpace(*token)}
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
	f, err := serverFile()
	if err != nil {
		return err
	}
	b, _ := json.Marshal(s)
	if err := os.MkdirAll(filepath.Dir(f), 0o700); err != nil {
		return err
	}
	if err := os.WriteFile(f, b, 0o600); err != nil {
		return err
	}
	fmt.Println("connected to", s.URL, "("+f+")")
	return nil
}

func loopback(host string) bool {
	ip := net.ParseIP(host)
	return host == "localhost" || ip != nil && ip.IsLoopback()
}

// reviewOpts are review's flags.
type reviewOpts struct {
	uncommitted  bool
	base, format string // format: text, json or agent
}

func parseReview(args []string) (reviewOpts, error) {
	var o reviewOpts
	fs := flag.NewFlagSet("review", flag.ContinueOnError)
	fs.BoolVar(&o.uncommitted, "uncommitted", false, "review only what isn't committed")
	fs.StringVar(&o.base, "base", "", "review the branch since its merge-base with `ref` (default: origin's default branch)")
	asJSON := fs.Bool("json", false, "print the review as JSON")
	asAgent := fs.Bool("agent", false, "print a JSON object per finding and a summary line, for coding agents")
	if err := fs.Parse(args); err != nil {
		return o, err
	}
	switch {
	case fs.NArg() > 0:
		return o, fmt.Errorf("review takes no arguments: %q", fs.Args())
	case o.uncommitted && o.base != "":
		return o, errors.New("--uncommitted or --base, not both")
	case *asJSON && *asAgent:
		return o, errors.New("--json or --agent, not both")
	}
	o.format = map[bool]string{true: "json"}[*asJSON] + map[bool]string{true: "agent"}[*asAgent]
	o.format = cmp.Or(o.format, "text")
	return o, nil
}

func reviewCmd(args []string) error {
	o, err := parseReview(args)
	if err != nil {
		return err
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
	if err := s.check(ctx); err != nil {
		return err
	}
	cwd, err := os.Getwd()
	if err != nil {
		return err
	}
	g, err := openRepo(ctx, cwd)
	if err != nil {
		return err
	}
	defer os.RemoveAll(g.tmp)
	base, name, err := g.base(ctx, o.base, o.uncommitted)
	if err != nil {
		return err
	}
	snap, files, err := g.snapshot(ctx, base)
	if err != nil {
		return err
	}
	if files == 0 {
		log.Printf("no changes against %s", name)
		return show(os.Stdout, review.Result{Comments: []review.Comment{}}, o.format, false)
	}
	log.Printf("%d file(s) against %s (%.12s) on %s: checks, then review and verify passes, 3–4 min", files, name, base, s.URL)
	r, stats, err := g.send(ctx, s, base, snap, false)
	if errors.Is(err, errNeedHistory) { // the server's first review of the repo, or it lost its copy
		log.Print("the server doesn't have the base yet: sending the history")
		r, stats, err = g.send(ctx, s, base, snap, true)
	}
	if err != nil {
		return err
	}
	if o.format != "agent" && stats != "" {
		log.Print(stats)
	}
	return show(os.Stdout, r, o.format, terminal(os.Stdout))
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
	top, err := r.git(ctx, nil, "rev-parse", "--show-toplevel")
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
// returns that commit and how many files differ from base.
func (r repo) snapshot(ctx context.Context, base string) (string, int, error) {
	head, err := r.git(ctx, nil, "rev-parse", "--verify", "HEAD^{commit}")
	if err != nil {
		return "", 0, err
	}
	gd := filepath.Join(r.tmp, "git")
	if _, err := r.git(ctx, nil, "init", "-q", "--bare", gd); err != nil {
		return "", 0, err
	}
	exclude := copyFile(filepath.Join(r.common, "info", "exclude"), filepath.Join(gd, "info", "exclude"))
	if errors.Is(exclude, os.ErrNotExist) {
		exclude = nil
	}
	err = errors.Join(exclude,
		os.WriteFile(filepath.Join(gd, "objects", "info", "alternates"), []byte(filepath.Join(r.common, "objects")+"\n"), 0o600))
	if err != nil {
		return "", 0, err
	}
	// The checkout's own core.excludesFile, which r's git dir doesn't read (the global one it does). -z keeps a
	// path that ends in a newline. Only exit 1, unset, may pass: any other config error stops the snapshot.
	ex, err := r.git(ctx, nil, "config", "-z", "--path", "core.excludesFile")
	var unset *exec.ExitError
	if err != nil && (!errors.As(err, &unset) || unset.ExitCode() != 1) {
		return "", 0, err
	}
	if ex = strings.TrimSuffix(ex, "\x00"); ex != "" {
		if _, err := r.git(ctx, r.env(), "config", "core.excludesFile", ex); err != nil {
			return "", 0, err
		}
	}
	// The checkout's index for its stat data: add hashes only what changed. Else, or when git can't use it, HEAD's.
	idx, _ := r.git(ctx, nil, "rev-parse", "--path-format=absolute", "--git-path", "index")
	tree, err := "", copyFile(idx, filepath.Join(r.tmp, "index"))
	if err == nil {
		tree, err = r.writeTree(ctx, false, head)
	}
	if err != nil {
		if tree, err = r.writeTree(ctx, true, head); err != nil {
			return "", 0, err
		}
	}
	who := []string{"GIT_AUTHOR_NAME=diffharbor", "GIT_AUTHOR_EMAIL=cli@diffharbor", "GIT_COMMITTER_NAME=diffharbor", "GIT_COMMITTER_EMAIL=cli@diffharbor"}
	snap, err := r.git(ctx, append(r.env(), who...), "commit-tree", tree, "-p", head, "-m", "Uncommitted changes")
	if err != nil {
		return "", 0, err
	}
	if _, err := r.git(ctx, r.env(), "update-ref", snapRef, snap); err != nil {
		return "", 0, err
	}
	names, err := r.git(ctx, r.env(), "diff", "--name-only", "--no-renames", base, snap)
	if err != nil {
		return "", 0, err
	}
	return snap, len(strings.Fields(names)), nil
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

// send uploads snap with the history since base, all of it with full, to s's review and waits for its result,
// logging its steps.
func (r repo) send(ctx context.Context, s target, base, snap string, full bool) (review.Result, string, error) {
	f := filepath.Join(r.tmp, "review.bundle")
	args := []string{"bundle", "create", "-q", f, snapRef}
	if !full {
		args = append(args, "^"+base)
	}
	if _, err := r.git(ctx, r.env(), args...); err != nil {
		return review.Result{}, "", err
	}
	b, err := os.Open(f) //nolint:gosec // ours
	if err != nil {
		return review.Result{}, "", err
	}
	defer b.Close()
	q := url.Values{"repo": {r.name()}, "base": {base}, "head": {snap}}
	resp, err := s.do(ctx, http.MethodPost, "/cli/review?"+q.Encode(), b)
	if err != nil {
		return review.Result{}, "", err
	}
	defer resp.Body.Close()
	return readEvents(resp.Body)
}

// readEvents reads POST /cli/review's answer: a JSON object per line, the last the result or an error.
func readEvents(body io.Reader) (review.Result, string, error) {
	dec := json.NewDecoder(body)
	for {
		var ev struct {
			Type, Status, Stats, Error, Need string
			Result                           *review.Result
			Failed                           []string
		}
		if err := dec.Decode(&ev); err != nil {
			if errors.Is(err, io.EOF) {
				err = errors.New("the server ended the review without a result: see its log")
			}
			return review.Result{}, "", err
		}
		switch ev.Type {
		case "status":
			log.Print(ev.Status)
		case "result":
			if ev.Result == nil {
				return review.Result{}, "", errors.New("the server's result is empty")
			}
			ev.Result.Failed = ev.Failed // review.Result doesn't carry it in JSON
			return *ev.Result, ev.Stats, nil
		case "error":
			if ev.Need == "history" {
				return review.Result{}, "", errNeedHistory
			}
			return review.Result{}, "", errors.New("the server: " + ev.Error)
		}
	}
}

// terminal reports whether f is a terminal, for colors: none with NO_COLOR.
func terminal(f *os.File) bool {
	fi, err := f.Stat()
	return err == nil && fi.Mode()&os.ModeCharDevice != 0 && os.Getenv("NO_COLOR") == ""
}

// finding is a line of --agent's output; the last line is a summary.
type finding struct {
	Type       string `json:"type"`
	Path       string `json:"path"`
	Line       int    `json:"line"`
	Severity   string `json:"severity"`
	Title      string `json:"title"`
	Body       string `json:"body"`
	Suggestion string `json:"suggestion,omitempty"`
}

type summary struct {
	Type        string   `json:"type"`
	Findings    int      `json:"findings"`
	Critical    int      `json:"critical"`
	Major       int      `json:"major"`
	Minor       int      `json:"minor"`
	Nit         int      `json:"nit"`
	NotReviewed []string `json:"not_reviewed,omitempty"` // files of parts whose review failed
}

var colors = map[string]string{"critical": "\x1b[1;31m", "major": "\x1b[1;33m", "minor": "\x1b[36m", "nit": "\x1b[2m", "path": "\x1b[1m"}

// show prints r as text (by file, the file with the worst finding first, then by severity), json (the Result) or
// agent (a finding per line, the most severe first, then a summary line).
func show(w io.Writer, r review.Result, format string, color bool) error {
	paint := func(k, s string) string {
		if !color {
			return s
		}
		return colors[k] + s + "\x1b[0m"
	}
	cs := slices.Clone(r.Comments)
	switch format {
	case "json":
		enc := json.NewEncoder(w)
		enc.SetEscapeHTML(false)
		enc.SetIndent("", "  ")
		return enc.Encode(r)
	case "agent":
		slices.SortStableFunc(cs, func(a, b review.Comment) int {
			return cmp.Or(review.Rank(b.Severity)-review.Rank(a.Severity), cmp.Compare(a.Path, b.Path), a.Line-b.Line)
		})
		enc := json.NewEncoder(w)
		enc.SetEscapeHTML(false) // code in bodies: < > & as they are
		n := map[string]int{}
		for _, c := range cs {
			n[c.Severity]++
			if err := enc.Encode(finding{"finding", c.Path, c.Line, c.Severity, c.Title, c.Body, c.Fix}); err != nil {
				return err
			}
		}
		return enc.Encode(summary{"summary", len(cs), n["critical"], n["major"], n["minor"], n["nit"], r.Failed})
	}
	worst := map[string]int{}
	for _, c := range cs {
		worst[c.Path] = max(worst[c.Path], review.Rank(c.Severity))
	}
	slices.SortStableFunc(cs, func(a, b review.Comment) int {
		return cmp.Or(worst[b.Path]-worst[a.Path], cmp.Compare(a.Path, b.Path), review.Rank(b.Severity)-review.Rank(a.Severity), a.Line-b.Line)
	})
	var b strings.Builder
	if r.Summary != "" {
		b.WriteString(r.Summary + "\n")
	}
	n := map[string]int{}
	for i, c := range cs {
		n[c.Severity]++
		if i == 0 || c.Path != cs[i-1].Path {
			b.WriteString("\n" + paint("path", c.Path) + "\n")
		}
		fmt.Fprintf(&b, "  %s :%d  %s\n", paint(c.Severity, fmt.Sprintf("%-8s", c.Severity)), c.Line, c.Title)
		b.WriteString(indent(c.Body, "    "))
		if c.Fix != "" {
			b.WriteString("    fix:\n" + indent(c.Fix, "      "))
		}
	}
	var counts []string
	for _, s := range slices.Backward(review.Severities) {
		if n[s] > 0 {
			counts = append(counts, fmt.Sprintf("%d %s", n[s], s))
		}
	}
	if len(cs) == 0 {
		b.WriteString("\nNo findings.\n")
	} else {
		fmt.Fprintf(&b, "\n%d finding(s): %s\n", len(cs), strings.Join(counts, ", "))
	}
	if len(r.FollowUps) > 0 {
		b.WriteString("\nOut of scope, for an issue of its own:\n")
	}
	for _, c := range r.FollowUps {
		fmt.Fprintf(&b, "  %s :%d  %s\n%s", paint("path", c.Path), c.Line, c.Title, indent(c.Body, "    "))
	}
	if len(r.Failed) > 0 {
		fmt.Fprintf(&b, "Not reviewed, the review of their part failed: %s\n", strings.Join(r.Failed, ", "))
	}
	_, err := io.WriteString(w, b.String())
	return err
}

// indent puts p before each line of s, which ends with a newline.
func indent(s, p string) string {
	s = strings.TrimRight(s, "\n")
	if s == "" {
		return ""
	}
	return p + strings.ReplaceAll(s, "\n", "\n"+p) + "\n"
}

// skillCmd prints the coding agents' skill, or installs it for Claude Code and, where it exists, in the dir other
// agents share.
func skillCmd(args []string) error {
	switch {
	case len(args) == 0:
		fmt.Print(skill)
		return nil
	case len(args) > 1 || args[0] != "install":
		return errors.New("usage: diffharbor skill [install]")
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	dirs := []string{filepath.Join(home, ".claude", "skills")}
	if fi, err := os.Stat(filepath.Join(home, ".agents", "skills")); err == nil && fi.IsDir() {
		dirs = append(dirs, filepath.Join(home, ".agents", "skills"))
	}
	for _, d := range dirs {
		f := filepath.Join(d, "diffharbor", "SKILL.md")
		if err := os.MkdirAll(filepath.Dir(f), 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(f, []byte(skill), 0o644); err != nil {
			return err
		}
		fmt.Println("installed", f)
	}
	return nil
}

// releases is where install.sh and update download the binaries; DIFFHARBOR_DOWNLOAD replaces it (a mirror, a test).
func releases() string {
	return cmp.Or(os.Getenv("DIFFHARBOR_DOWNLOAD"), "https://github.com/marcomaiermm/DiffHarbor/releases/latest/download")
}

// update replaces the binary exe with the latest release's, as install.sh does: checked against checksums.txt.
func update(exe string) error {
	asset := "diffharbor-" + runtime.GOOS + "-" + runtime.GOARCH
	sums, err := download(releases() + "/checksums.txt")
	if err != nil {
		return err
	}
	want := ""
	for l := range strings.SplitSeq(string(sums), "\n") {
		if f := strings.Fields(l); len(f) == 2 && strings.TrimPrefix(f[1], "*") == asset {
			want = f[0]
		}
	}
	if want == "" {
		return fmt.Errorf("checksums.txt has no %s", asset)
	}
	if b, err := os.ReadFile(exe); err == nil && sum(b) == want { //nolint:gosec // our own binary
		fmt.Println("diffharbor", version, "is the latest")
		return nil
	}
	bin, err := download(releases() + "/" + asset)
	if err != nil {
		return err
	}
	if sum(bin) != want {
		return fmt.Errorf("%s: checksum mismatch, not installed", asset)
	}
	tmp := exe + ".new" // beside it: the rename stays on one file system
	if err := os.WriteFile(tmp, bin, 0o755); err != nil {
		return err
	}
	if err := os.Rename(tmp, exe); err != nil {
		os.Remove(tmp)
		return err
	}
	fmt.Println("updated", exe)
	return nil
}

func sum(b []byte) string { h := sha256.Sum256(b); return hex.EncodeToString(h[:]) }

// download is url's body: a release asset, after GitHub's redirect.
func download(url string) ([]byte, error) {
	c := http.Client{Timeout: 5 * time.Minute}
	resp, err := c.Get(url)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("%s: %s", url, resp.Status)
	}
	return io.ReadAll(resp.Body)
}
