package review

import (
	"cmp"
	"context"
	"diffharbor/internal/agent"
	"diffharbor/internal/checks"
	"diffharbor/internal/diff"
	"diffharbor/internal/proc"
	"diffharbor/internal/text"
	"diffharbor/internal/vault"
	"encoding/base64"
	"errors"
	"fmt"
	"log"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"
)

// Tree reviews `git diff HEAD` of the checkout cwd like a PR titled title, in sb, with closed as the threads resolved
// before; large: in parts, as if the walkthrough's box was ticked.
func Tree(ctx context.Context, sb *proc.Sandbox, cwd, title string, closed []Comment, large bool) (Result, string, error) {
	if err := errors.Join(os.Symlink(cwd, sb.Repo()), sb.Pin()); err != nil {
		return Result{}, "", err
	}
	out, err := proc.Run(sb.Command(ctx, cwd, nil, "git", "diff", "HEAD"))
	if err != nil {
		return Result{}, "", err
	}
	read := func(n string) ([]byte, error) { return os.ReadFile(filepath.Join(cwd, n)) } //nolint:gosec // the local run reads your own tree
	r, _, stats, err := local(ctx, Input{Sandbox: sb, Title: title, Closed: closed}, cwd, diff.Unquote(string(out)), read, large, nil, Earlier{}, nil)
	return r, stats, err
}

// Earlier is what the last review of a CLI's branch left, sent along by the CLI: this server keeps none of it. With
// Patches only the files that changed since are reviewed, as after a push to a PR.
type Earlier struct {
	Head     string            `json:"head,omitempty"`    // the snapshot it reviewed
	Patches  map[string]string `json:"patches,omitempty"` // its Carry.Patches; none: review everything
	Unread   []string          `json:"unread,omitempty"`  // its Carry.Unread
	Findings []Past            `json:"findings,omitempty"`
	Full     bool              `json:"full,omitempty"` // review everything all the same
}

// Past is a finding of an earlier review and what became of it.
type Past struct {
	Comment Comment `json:"comment"`
	State   string  `json:"state"` // open, fixed, declined; followup: it was out of scope
}

// Carry is what a review leaves for the next one, and what became of Earlier.Findings, by their index.
type Carry struct {
	Patches     map[string]string `json:"patches"`               // of the files reviewed so far
	Unread      []string          `json:"unread,omitempty"`      // files whose change no review has read yet: too large, a failed part; deleted ones too
	Incremental bool              `json:"incremental,omitempty"` // only what changed was reviewed
	Files       int               `json:"files"`                 // how many files this review read
	Fixed       []int             `json:"fixed,omitempty"`       // open ones the code settles now, or whose file left the diff
	Back        []int             `json:"back,omitempty"`        // fixed ones the change brings back: among the findings anew
	Moved       map[int]Place     `json:"moved,omitempty"`       // those on another line now
}

// Place is a line of a file.
type Place struct {
	Path string `json:"path"`
	Line int    `json:"line"`
}

// maxEarlier is how many earlier findings go into the prompts: as many as a PR's threads.
const maxEarlier = 100

// leftOut is the findings past maxEarlier, by index: the oldest settled ones, open ones only when those are not enough.
func (e Earlier) leftOut() map[int]bool {
	out, n := map[int]bool{}, len(e.Findings)-maxEarlier
	for _, open := range []bool{false, true} {
		for i, p := range e.Findings {
			if len(out) < n && (p.State == "open") == open {
				out[i] = true
			}
		}
	}
	return out
}

// earlier puts e's findings into in, their places as of now by moved, and returns for Prior and Addressed the index
// of each in e.Findings. Open ones whose file is no longer part of the change go into c.Fixed, unless moved knows
// nothing (no snapshot to compare with): the file may only have a new name.
func (e Earlier) earlier(in *Input, now map[string]string, moved func(string, int) (string, int), known bool, c *Carry) (prior, addressed []int) {
	out := e.leftOut()
	for i, p := range e.Findings {
		path, line := moved(p.Comment.Path, p.Comment.Line)
		f := Comment{Path: path, Line: line, Severity: p.Comment.Severity, Title: p.Comment.Title, Body: text.Truncate(p.Comment.Body, 600)}
		_, was := e.Patches[p.Comment.Path]
		if _, is := now[path]; p.State == "open" && known && was && !is {
			c.Fixed = append(c.Fixed, i)
			continue
		}
		if path != p.Comment.Path || line != p.Comment.Line {
			if c.Moved == nil {
				c.Moved = map[int]Place{}
			}
			c.Moved[i] = Place{path, line}
		}
		if out[i] {
			continue
		}
		switch p.State {
		case "open":
			in.Prior, prior = append(in.Prior, f), append(prior, i)
		case "fixed":
			in.Addressed, addressed = append(in.Addressed, f), append(addressed, i)
		case "declined":
			in.Closed = append(in.Closed, f)
		case "followup":
			in.Noted = append(in.Noted, f)
		}
	}
	return prior, addressed
}

// reviewed sets c's Patches and Unread after a review of files that couldn't read failed; now is the patch IDs of the
// change. A failed file is unread also when an earlier review read it: a full one was to read it again.
func (c *Carry) reviewed(e Earlier, now map[string]string, files, failed []string) {
	c.Patches, c.Unread = diff.Reviewed(e.Patches, now, files), nil
	for _, f := range failed {
		c.Patches[f] = ""
	}
	for _, f := range slices.Sorted(maps.Keys(now)) {
		if c.Patches[f] != now[f] {
			c.Unread = append(c.Unread, f)
		}
	}
}

// near is the lines a review of the files only reports minor findings on: those since touched, and all of a file no
// review has read yet: since shows only its last change.
func (e Earlier) near(since, raw string, only map[string]bool) map[string]bool {
	near, moved, unread := diff.RightLines(since, true), diff.Moved(since), map[string]bool{}
	for _, f := range e.Unread {
		now, _ := moved(f, 1)
		unread[now] = true
	}
	for at := range diff.RightLines(raw, true) {
		if f := at[:strings.LastIndexByte(at, ':')]; only[f] && unread[f] {
			near[at] = true
		}
	}
	return near
}

// sinceNote tells the reviewers what Earlier.unread left out.
const sinceNote = "\n\nReviewed before: of files read then, the diff shows only what changed since. `git diff refs/base -- <file>` shows a file's whole change where you need it."

// unread is raw with only what changed since the last review of each file it read, and sinceNote if that is less. A
// file no review read stays whole, and all do when the base moved. A merge of another branch is part of what changed.
func (e Earlier) unread(ctx context.Context, sb *proc.Sandbox, dir, since, raw string) (toRead, note string) {
	if !e.onBase(ctx, sb, dir) {
		return raw, ""
	}
	anew := map[string]string{}
	diff.EachFile(since, func(p, f string) {
		if e.Patches[p] != "" && !slices.Contains(e.Unread, p) {
			anew[p] = f
		}
	})
	var out strings.Builder
	diff.EachFile(raw, func(p, f string) {
		if s := anew[p]; s != "" && len(s) < len(f) {
			f, note = s, sinceNote
		}
		out.WriteString(f)
	})
	diff.EachDeleted(raw, func(_, f string) { out.WriteString(f) })
	return out.String(), note
}

// since is the diff from the last review's snapshot, "" without a last review. An error when the snapshot is gone, as
// after the cache was emptied: nothing says then where the earlier findings are now.
func (e Earlier) since(ctx context.Context, sb *proc.Sandbox, dir string) (string, error) {
	if e.Head == "" {
		return "", nil
	}
	if !commitID.MatchString(e.Head) {
		return "", fmt.Errorf("not a commit id: %q", e.Head)
	}
	if _, err := gitIn(ctx, sb, dir, nil, "cat-file", "-e", e.Head+"^{commit}"); err != nil {
		return "", err
	}
	return Since(ctx, sb, e.Head, "")
}

// onBase reports whether the last review's snapshot has the base of this one: what changed since is the branch's own
// then. After a rebase, or a merge of the base, it is the base's too.
func (e Earlier) onBase(ctx context.Context, sb *proc.Sandbox, dir string) bool {
	if e.Head == "" {
		return false
	}
	_, err := gitIn(ctx, sb, dir, nil, "merge-base", "--is-ancestor", "refs/base", e.Head)
	return err == nil
}

// The step that says how much a review reads. The CLI tells by it whether the review is incremental.
const (
	StepChanged = "running the checks, then reading %d changed file(s) of %d"
	StepAll     = "running the checks, then reading every file"
)

// Local reviews d, the diff Unbundle made in sb, like a PR of its commits. learnings gives the learnings and decline
// lines of the repo for review.yaml's settings: the server's, as for its PRs. e is what the last review left; step, if
// not nil, gets each step as it starts.
func Local(ctx context.Context, sb *proc.Sandbox, d string, learnings func(Learnings) (string, string), e Earlier, step func(string)) (Result, Carry, string, error) {
	if err := sb.Pin(); err != nil {
		return Result{}, Carry{}, "", err
	}
	root, err := sb.Pinned() // as root, in the clone: its symlinks don't reach out of it
	if err != nil {
		return Result{}, Carry{}, "", err
	}
	defer root.Close()
	return local(ctx, Input{Sandbox: sb, Commits: Messages(ctx, sb)}, sb.Repo(), d, root.ReadFile, false, learnings, e, step)
}

// local reviews raw, the diff of the checkout dir, with in's Sandbox, Title, Commits and Closed and the review.yaml,
// rules, skills and check scripts of dir; read reads its files. learnings, if not nil, gives the learnings and decline
// lines to follow. e and step are Local's, the zero ones for a review on its own.
func local(ctx context.Context, in Input, dir, raw string, read func(string) ([]byte, error), large bool, learnings func(Learnings) (string, string), e Earlier, step func(string)) (Result, Carry, string, error) {
	var c Carry
	sb := in.Sandbox
	first := func(names ...string) string {
		for _, n := range names {
			if b, err := read(n); err == nil {
				return string(b)
			}
		}
		return ""
	}
	cfg, src, err := ReadSettings(func(names ...string) string {
		for _, n := range names {
			if b, err := read(n); err == nil {
				return cmp.Or(string(b), EmptyFile)
			}
		}
		return ""
	})
	if err != nil {
		return Result{}, c, "", fmt.Errorf("%s: %w", src.Name, err)
	}
	if n := src.Note(); n != "" {
		log.Println("review:", n)
	}
	rules := cfg.ReadRules(first)
	for _, d := range cfg.SkillPaths() {
		if rd := filepath.Join(dir, d); proc.Exists(rd) { // -L: symlinked dev skills become real copies, as from the API
			skills := filepath.Join(sb.Dir, "skills") // the job's user's, as is the copy
			if _, err := proc.Run(sb.Command(ctx, dir, nil, "mkdir", "-p", skills)); err != nil {
				return Result{}, c, "", err
			}
			if _, err := proc.Run(sb.Command(ctx, dir, nil, "cp", "-rL", rd, filepath.Join(skills, "repo"))); err != nil {
				return Result{}, c, "", err
			}
			break
		}
	}
	for _, p := range cfg.CheckPaths() {
		if f := filepath.Join(dir, p); proc.Exists(f) {
			in.Checks = append(in.Checks, checks.Script{Name: p, File: f})
		}
	}
	in.Risk = diff.Classify(raw) // the whole diff, before review.yaml's ignore
	log.Printf("review: risk %s", in.Risk)
	patches := diff.PatchIDs(raw)
	var only map[string]bool
	// The deleted files to look for uses of. They have no patch ID: an incremental review takes those deleted since,
	// and those whose part failed.
	gone := slices.DeleteFunc(diff.Deleted(raw), func(f string) bool { return cfg.Ignored(f) || diff.Skip(f) })
	since, err := e.since(ctx, sb, dir)
	if ctx.Err() != nil {
		return Result{}, c, "", ctx.Err()
	}
	if err != nil {
		log.Println("review: the last one's snapshot is unavailable, reading everything:", err)
	} else if e.Patches != nil && !e.Full {
		only = diff.Pushed(e.Patches, patches)
	}
	if only != nil {
		anew := slices.Concat(diff.Deleted(since), e.Unread)
		gone = slices.DeleteFunc(gone, func(f string) bool { return !slices.Contains(anew, f) })
		for _, f := range gone {
			only[f] = true
		}
	}
	skip, note := diff.Analyze(raw).Unread(dir, func(p string) bool { return (only == nil || only[p]) && !cfg.Ignored(p) })
	toRead, short := raw, ""
	if only != nil {
		toRead, short = e.unread(ctx, sb, dir, since, raw)
	}
	parts, omitted := diff.Filter(toRead, dir, only, func(p string) bool { return skip[p] || cfg.Ignored(p) }, cfg.Parts(large))
	if len(parts) > 0 {
		parts[len(parts)-1] += note
	}
	var learned, declined string
	if learnings != nil {
		learned, declined = learnings(cfg.Learnings)
	}
	in.Since = since
	in.Body += short
	prior, addressed := e.earlier(&in, patches, diff.Moved(since), err == nil, &c)
	c.Incremental = only != nil
	if only != nil && since != "" {
		in.Near = e.near(since, raw, only)
	}
	files := diff.Paths(strings.Join(parts, ""))
	c.Files = len(files) + len(gone)
	c.reviewed(e, patches, nil, nil)
	if only != nil && len(parts) == 0 { // a rebase, or only files a review leaves out
		return Result{Comments: []Comment{}}, c, "", nil
	}
	in.Unread = Unread(raw, cfg.Ignored, skip, omitted)
	if cfg, err = cfg.Routed(NewFacts(strings.Join(parts, ""), in.Unread, in.Risk, in.PR)); err != nil {
		return Result{}, c, "", err
	}
	in.Step = step
	if c.Incremental {
		in.step(StepChanged, c.Files, strings.Count("\n"+raw, "\ndiff --git ")) // deletions count too
	} else {
		in.step(StepAll)
	}
	if in.Agent == nil { // else a test's
		in.Agent = agent.Pi{}
	}
	in.Parts, in.Trusted, in.Settings = parts, TrustedContext(rules, learned, declined), cfg
	r, stats, err := Analyze(ctx, in)
	if err != nil {
		return r, c, stats, err
	}
	if in.Near != nil { // again after verify: it lowers severities and moves findings
		r.Comments = Fresh(r.Comments, in.Near)
	}
	var open []Comment
	for i, o := range in.Prior {
		if slices.Contains(r.Fixed, i) {
			c.Fixed = append(c.Fixed, prior[i])
		} else {
			open = append(open, o)
		}
	}
	r.Fixed = nil
	r.Comments = slices.DeleteFunc(r.Comments, func(n Comment) bool { // an open one here in the same words: it stays as it is
		return slices.ContainsFunc(open, func(o Comment) bool {
			return n.Path == o.Path && strings.EqualFold(n.Title, o.Title) && max(n.Line-o.Line, o.Line-n.Line) <= 3
		})
	})
	for i := range r.Comments {
		if a := r.Comments[i].Again; a != nil {
			c.Back, r.Comments[i].Again = append(c.Back, addressed[*a]), nil
		}
	}
	failed := len(r.Failed) > 0
	r.Failed = append(r.Failed, omitted...) // a file with a piece left out is one of files too
	c.reviewed(e, patches, files, r.Failed)
	if failed { // perhaps the part that was to look for them
		c.Unread = append(c.Unread, gone...)
	}
	return r, c, stats, nil
}

// gitEnv lets git read a repo of another owner and keeps it from starting what the repo's config names (fsmonitor)
// and from refreshing an index it only reads.
var gitEnv = []string{
	"GIT_OPTIONAL_LOCKS=0", "GIT_CONFIG_COUNT=2", "GIT_CONFIG_KEY_0=safe.directory", "GIT_CONFIG_VALUE_0=*",
	"GIT_CONFIG_KEY_1=core.fsmonitor", "GIT_CONFIG_VALUE_1=false",
}

// gitIn is git's trimmed stdout in dir, as sb's user, with gitEnv and env.
func gitIn(ctx context.Context, sb *proc.Sandbox, dir string, env []string, args ...string) (string, error) {
	out, err := proc.Run(sb.Command(ctx, dir, append(slices.Clone(gitEnv), env...), "git", args...))
	if err != nil {
		return "", fmt.Errorf("git %s: %w", args[0], err)
	}
	return strings.TrimSpace(string(out)), nil
}

// ErrNeedHistory is a bundle whose base the cache lacks: the CLI sends the whole history then.
var ErrNeedHistory = errors.New("the server lacks the base commit: send the history")

// cliRef is the ref a CLI's bundle holds its snapshot commit in.
const cliRef = "refs/heads/diffharbor"

// Unbundle fetches bundle, the CLI's git bundle of its snapshot commit head (cliRef) with the history since base or
// all of it, into cache, a bare repo of sb's user that it makes if missing and that keeps what came for the next
// review. It makes sb's Repo a checkout of head that shares cache's objects and returns the diff from base.
// ErrNeedHistory when cache lacks base or a commit the bundle builds on.
func Unbundle(ctx context.Context, sb *proc.Sandbox, cache, bundle, base, head string) (string, error) {
	git := func(dir string, args ...string) (string, error) { return gitIn(ctx, sb, dir, nil, args...) }
	if !proc.Exists(filepath.Join(cache, "HEAD")) {
		if _, err := git(sb.Dir, "init", "-q", "--bare", cache); err != nil {
			return "", err
		}
	}
	if _, err := git(cache, "bundle", "verify", bundle); err != nil { // -q would leave out why
		if strings.Contains(err.Error(), "prerequisite") {
			return "", ErrNeedHistory
		}
		return "", err
	}
	if _, err := git(cache, "fetch", "-q", "--no-tags", bundle, "+"+cliRef+":"+cliRef); err != nil {
		return "", err
	}
	if got, err := git(cache, "rev-parse", "--verify", cliRef+"^{commit}"); err != nil || got != head {
		return "", fmt.Errorf("the bundle holds %q, not the commit %s", got, head)
	}
	if _, err := git(cache, "cat-file", "-e", base+"^{commit}"); err != nil {
		return "", ErrNeedHistory
	}
	repo := sb.Repo()
	if _, err := git(sb.Dir, "clone", "-q", "--shared", "--no-checkout", cache, repo); err != nil {
		return "", err
	}
	for _, args := range [][]string{{"checkout", "-q", "--detach", head}, {"update-ref", "refs/base", base}} {
		if _, err := git(repo, args...); err != nil {
			return "", err
		}
	}
	out, err := proc.Run(sb.Command(ctx, repo, gitEnv, "git", "diff", "-M", "--no-color", "--no-ext-diff", "--no-textconv",
		"--no-relative", "--src-prefix=a/", "--dst-prefix=b/", base, head))
	if err != nil {
		return "", fmt.Errorf("git diff: %w", err)
	}
	return diff.Unquote(string(out)), nil
}

// Checkout fetches the PR head and base into sb's Repo with history but without old file contents (blob:none) for
// co-change hints, checks out head (a commit) and returns the PR's diff as GitHub shows it:
// merge-base(base, head)..head, base a ref or commit of the remote. token reads the repo. As root git runs as the repo's user,
// like the PR's code: it fetches through the vault with a stand-in for token that works until ctx is done (blob:none
// fetches the blobs later commands need). Else token goes in the env. Never in argv: /proc/<pid>/cmdline is
// world-readable, also to another repo's job running at the same time.
func Checkout(ctx context.Context, sb *proc.Sandbox, cloneURL, head, base, token string) (string, error) {
	repo := sb.Repo()
	remote, auth := cloneURL, gitAuth(token)
	if _, err := proc.Run(sb.Command(ctx, sb.Dir, nil, "git", "init", "-q", repo)); err != nil { // as the repo's user, when we're root
		return "", err
	}
	if err := sb.Pin(); err != nil { // before the PR's code: a check could swap repo for a symlink
		return "", err
	}
	if vault.URL() != "" {
		r, tok, err := vault.Git(ctx, cloneURL, token)
		if err != nil {
			return "", err
		}
		// Every git in the checkout sends the token, the fetches Pi or the PR's code start too: from a file the repo's
		// config includes, written through stdin. Only its path is in argv.
		f := filepath.Join(sb.Dir, "git-auth")
		if err := sb.WriteFile(ctx, f, []byte(fmt.Sprintf("[http %q]\n\textraHeader = Authorization: Bearer %s\n", r, tok))); err != nil {
			return "", err
		}
		if _, err := proc.Run(sb.Command(ctx, repo, nil, "git", "config", "include.path", f)); err != nil {
			return "", err
		}
		remote = r
	}
	git := func(args ...string) (string, error) {
		ctx, cancel := context.WithTimeout(ctx, 3*time.Minute)
		defer cancel()
		out, err := proc.Run(sb.Command(ctx, sb.Dir, auth, "git", append([]string{"-C", repo}, args...)...))
		if err != nil {
			return "", fmt.Errorf("git %s: %w", args[0], err)
		}
		return string(out), nil
	}
	for _, args := range [][]string{
		{"remote", "add", "origin", remote},
		{"fetch", "-q", "--filter=blob:none", "--depth=" + historyDepth, "origin", head, base + ":refs/base"},
		{"checkout", "-q", "--detach", head},
	} {
		if _, err := git(args...); err != nil {
			return "", err
		}
	}
	mb, err := git("merge-base", "refs/base", head)
	if err != nil { // the fork point is older than historyDepth on one side
		if _, err := git("fetch", "-q", "--filter=blob:none", "--unshallow", "origin", head, base+":refs/base"); err != nil {
			return "", err
		}
		if mb, err = git("merge-base", "refs/base", head); err != nil {
			return "", err
		}
	}
	d, err := git("diff", "-M", strings.TrimSpace(mb), head)
	return diff.Unquote(d), err
}

// gitAuth is the env that lets git read the repo with token; none through the vault: the checkout's config sends its
// stand-in (Checkout).
func gitAuth(token string) []string {
	if vault.URL() != "" {
		return nil
	}
	return []string{
		"GIT_CONFIG_COUNT=1", "GIT_CONFIG_KEY_0=http.extraHeader",
		"GIT_CONFIG_VALUE_0=Authorization: Basic " + base64.StdEncoding.EncodeToString([]byte("x-access-token:"+token)),
	}
}

// Since is the diff from an earlier head from to the head Checkout put in sb's Repo, with the same ctx and token: what
// a push changed. "" when from can't be fetched, e.g. gone in a force push; an error when it was and git still failed.
func Since(ctx context.Context, sb *proc.Sandbox, from, token string) (string, error) {
	git := func(args ...string) (string, error) {
		ctx, cancel := context.WithTimeout(ctx, 3*time.Minute)
		defer cancel()
		out, err := proc.Run(sb.Command(ctx, sb.Dir, gitAuth(token), "git", append([]string{"-C", sb.Repo()}, args...)...))
		return string(out), err
	}
	if _, err := git("cat-file", "-e", from+"^{commit}"); err != nil { // older than the fetched history
		if _, err := git("fetch", "-q", "--filter=blob:none", "--depth=1", "origin", from); err != nil {
			return "", nil
		}
	}
	out, err := git("diff", "-M", from, "HEAD")
	if err != nil {
		return "", fmt.Errorf("git diff since %s: %w", from, err)
	}
	return diff.Unquote(out), nil
}

// Entry is a tree entry of a commit: its mode (100644, 120000 a symlink, 040000 a dir …) and object id.
type Entry struct{ Mode, ID string }

// commitID is a full commit id: Entries puts rev before its "--".
var commitID = regexp.MustCompile(`^[0-9a-f]{40}([0-9a-f]{24})?$`)

// Entries lists the tree entries at paths of commit rev from a Checkout's objects, by path; a path ending in "/"
// lists the dir's. blob:none left the trees in: no fetch. An error when the commit isn't there or git fails.
func Entries(ctx context.Context, sb *proc.Sandbox, rev string, paths ...string) (map[string]Entry, error) {
	es := map[string]Entry{}
	if !commitID.MatchString(rev) {
		return nil, fmt.Errorf("not a commit id: %q", rev)
	}
	if len(paths) == 0 { // ls-tree would list the root
		return es, nil
	}
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	out, err := proc.Run(sb.Command(ctx, sb.Repo(), []string{"GIT_NO_LAZY_FETCH=1", "GIT_LITERAL_PATHSPECS=1"}, "git",
		append([]string{"ls-tree", "-z", "--full-tree", rev + "^{commit}", "--"}, paths...)...))
	if err != nil {
		return nil, err
	}
	for r := range strings.SplitSeq(string(out), "\x00") {
		head, p, ok := strings.Cut(r, "\t") // "<mode> <type> <id>\t<path>"
		if f := strings.Fields(head); ok && len(f) == 3 {
			es[p] = Entry{Mode: f[0], ID: f[2]}
		}
	}
	return es, nil
}

// Blob is the content of blob id from a Checkout, with the same token: a blob blob:none left out is fetched.
func Blob(ctx context.Context, sb *proc.Sandbox, id, token string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	out, err := proc.Run(sb.Command(ctx, sb.Repo(), gitAuth(token), "git", "cat-file", "blob", id))
	return string(out), err
}

// Commit is one commit of the PR: its subject and size.
type Commit struct {
	SHA, Subject    string
	Author          string // its author's name
	Files, Add, Del int
	Lines           []string // "+" or "-" and the trimmed line, for each it adds or removes: which commit brought a declaration
	Paths           []string // Behind's and Changes': the files it changes
}

// maxCommits is the commits a report lists.
const maxCommits = 200

// Commits lists the PR's commits oldest first, from a Checkout: what head has and the base hasn't. Merges of the
// base into the branch say nothing about the change and stay out. token is Checkout's: the commits' blobs are fetched.
// nil when git fails: the report goes without.
func Commits(ctx context.Context, sb *proc.Sandbox, token string) []Commit {
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	prefetch(ctx, sb, token, "refs/base..HEAD")
	out, err := proc.Run(sb.Command(ctx, sb.Repo(), gitAuth(token), "git", "log", "--reverse", "--no-merges", "--no-renames",
		"--format=%x00%H%x09%an%x09%s", "-p", "-U0", "refs/base..HEAD"))
	if err != nil {
		return nil
	}
	return parseCommits(string(out))
}

// prefetch fetches the blobs the commits of rng change and the Checkout lacks, both sides, in one fetch: git log -p
// would fetch them commit by commit, a round trip to the forge each. As git's own lazy fetch, with Checkout's token;
// a failure leaves them to git log.
func prefetch(ctx context.Context, sb *proc.Sandbox, token, rng string) {
	raw, err := proc.Run(sb.Command(ctx, sb.Repo(), nil, "git", "log", "--format=", "--raw", "--no-abbrev", "--no-renames", "--no-merges", rng))
	if err != nil {
		return
	}
	var want strings.Builder
	for l := range strings.SplitSeq(string(raw), "\n") {
		f := strings.Fields(l) // ":<old mode> <new mode> <old id> <new id> <status>\t<path>"
		if len(f) < 5 {
			continue
		}
		for _, side := range [][2]string{{strings.TrimPrefix(f[0], ":"), f[2]}, {f[1], f[3]}} {
			if side[0] != "000000" && side[0] != "160000" { // none on that side, or a submodule's commit
				want.WriteString(side[1] + "\n")
			}
		}
	}
	if want.Len() == 0 {
		return
	}
	check := sb.Command(ctx, sb.Repo(), []string{"GIT_NO_LAZY_FETCH=1"}, "git", "cat-file", "--batch-check=%(objectname)")
	check.Stdin = strings.NewReader(want.String())
	out, err := proc.Run(check)
	if err != nil {
		return
	}
	var missing strings.Builder
	for l := range strings.SplitSeq(string(out), "\n") {
		if id, ok := strings.CutSuffix(l, " missing"); ok {
			missing.WriteString(id + "\n")
		}
	}
	if missing.Len() == 0 {
		return
	}
	fetch := sb.Command(ctx, sb.Repo(), gitAuth(token), "git", "-c", "fetch.negotiationAlgorithm=noop", "fetch", "-q", "--no-tags",
		"--no-write-fetch-head", "--recurse-submodules=no", "--filter=blob:none", "--stdin", "origin")
	fetch.Stdin = strings.NewReader(missing.String())
	if _, err := proc.Run(fetch); err != nil {
		log.Println("commits: prefetch:", err)
	}
}

// Messages is the PR's commit messages oldest first, from a Checkout, merges aside. "" when git fails.
func Messages(ctx context.Context, sb *proc.Sandbox) string {
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	out, err := proc.Run(sb.Command(ctx, sb.Repo(), nil, "git", "log", "--reverse", "--no-merges", "--format=- %B", "refs/base..HEAD"))
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

// aiAuthors match a commit (author line, then message) to the provider of the AI that wrote it. Only clear signals:
// Cursor and Copilot pick varying models. The commit is untrusted, it only picks a model.
var aiAuthors = []struct {
	provider string
	re       *regexp.Regexp
}{
	{"anthropic", regexp.MustCompile(`(?im)^co-authored-by:\s*claude\b|generated with \[?claude code\b`)},
	{"openai", regexp.MustCompile(`(?im)^co-authored-by:\s*codex\b|\A[^\n]*codex[^\n]*\[bot\]`)},
	{"google", regexp.MustCompile(`(?im)^co-authored-by:\s*gemini\b|\A[^\n]*gemini-code-assist`)},
}

// Authors is the provider of the AI behind each of the PR's commits an AI wrote, from a Checkout: a commit of two AIs
// names both. nil when git fails, which the log says: no model inversion then.
func Authors(ctx context.Context, sb *proc.Sandbox) []string {
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	out, err := proc.Run(sb.Command(ctx, sb.Repo(), nil, "git", "log", "--no-merges", "--format=%an%n%B%x00", "refs/base..HEAD"))
	if err != nil {
		log.Println("authors:", err)
		return nil
	}
	return authorsOf(string(out))
}

func authorsOf(log string) (ps []string) {
	for c := range strings.SplitSeq(log, "\x00") {
		for _, a := range aiAuthors {
			if a.re.MatchString(strings.TrimPrefix(c, "\n")) {
				ps = append(ps, a.provider)
			}
		}
	}
	return ps
}

// Behind lists the base's commits the PR doesn't have yet, newest first, from a Checkout: what moved on under it.
// nil when git fails.
func Behind(ctx context.Context, sb *proc.Sandbox) []Commit {
	return named(ctx, sb, "HEAD..refs/base")
}

// Changes lists the PR's commits newest first, merges aside, with the files each changes: its tickets' share of the
// PR. Unlike Commits it reads no patch and keeps every commit. nil when git fails.
func Changes(ctx context.Context, sb *proc.Sandbox) []Commit {
	return named(ctx, sb, "refs/base..HEAD")
}

// named is the commits of rng with their subjects and the files they change.
func named(ctx context.Context, sb *proc.Sandbox, rng string) []Commit {
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	// -z: the names as they are, none quoted; each commit starts with an empty record, as no name is empty
	out, err := proc.Run(sb.Command(ctx, sb.Repo(), nil, "git", "log", "-z", "--no-merges", "--no-renames",
		"--format=%x00%H%x09%s", "--name-only", rng))
	if err != nil {
		return nil
	}
	var cs []Commit
	head := false
	for r := range strings.SplitSeq(string(out), "\x00") {
		switch {
		case r == "":
			head = true
		case head:
			head = false
			if sha, subject, ok := strings.Cut(r, "\t"); ok {
				cs = append(cs, Commit{SHA: sha, Subject: subject})
			}
		case len(cs) > 0:
			c := &cs[len(cs)-1]
			if len(c.Paths) == 0 {
				r = strings.TrimPrefix(r, "\n") // the line between the subject and the names
			}
			c.Paths = append(c.Paths, r)
		}
	}
	return cs
}

func parseCommits(log string) []Commit {
	var cs []Commit
	for c := range strings.SplitSeq(log, "\x00") {
		head, patch, _ := strings.Cut(c, "\n")
		sha, rest, ok := strings.Cut(head, "\t")
		author, subject, ok2 := strings.Cut(rest, "\t")
		if !ok || !ok2 {
			continue
		}
		cm := Commit{SHA: sha, Author: author, Subject: subject}
		header := false // a file's header, up to its first hunk: "--- a/x" is no removed line
		for l := range strings.SplitSeq(patch, "\n") {
			switch {
			case strings.HasPrefix(l, "diff --git "):
				cm.Files, header = cm.Files+1, true
			case strings.HasPrefix(l, "@@"):
				header = false
			case header || l == "":
			case l[0] == '+':
				cm.Add++
				cm.Lines = append(cm.Lines, "+"+strings.TrimSpace(l[1:]))
			case l[0] == '-':
				cm.Del++
				cm.Lines = append(cm.Lines, "-"+strings.TrimSpace(l[1:]))
			}
		}
		cs = append(cs, cm)
	}
	return cs[max(0, len(cs)-maxCommits):]
}
