// Package job runs what a webhook asks for on one PR: a review (incremental diff, walkthrough comment, inline
// findings, resolving fixed threads, the report) or an answer in a thread. It joins the review engine to a forge.
package job

import (
	"cmp"
	"context"
	"diffharbor/internal/agent"
	"diffharbor/internal/checks"
	"diffharbor/internal/diff"
	"diffharbor/internal/forge"
	"diffharbor/internal/knowledge"
	"diffharbor/internal/proc"
	"diffharbor/internal/report"
	"diffharbor/internal/review"
	"diffharbor/internal/text"
	"diffharbor/internal/ticket"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"maps"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

// posts reports whether a review posts one: a full review always, so the bot shows up under Reviewers, an
// incremental one only with a finding that isn't folded and that Split on the diff's lines keeps. Folded ones have no
// thread to hold them: alone they would come back on every push.
func posts(full bool, r review.Result, threads []forge.Thread, lines map[string]string) bool {
	inline, outside, _ := forge.Split(r, threads, lines)
	return full || len(inline)+len(outside) > 0
}

// Review reviews the event's PR on f; profile is `@bot review <profile>`'s, over the description's and review.yaml's.
//
//nolint:gocognit,gocyclo // one job step by step, each step a few lines
func Review(ctx context.Context, f forge.Forge, e *forge.Event, profile string) (err error) {
	key, start := e.Key(), time.Now()
	p, err := f.Open(e)
	if err != nil {
		return err
	}
	// A redelivered or long-queued event can be stale: review the PR as it is now.
	if err := p.Refresh(); err != nil {
		return err
	}
	if e.PullRequest.State != "open" {
		return nil
	}
	pr, sha := e.PullRequest, e.PullRequest.Head.SHA
	manual := e.Action == "manual" || e.Action == "large"
	cfg, cfgSrc, cfgErr := review.ReadSettings(func(n string) (string, error) { return p.Read(pr.Base.SHA, n) })
	unread := review.Unread(cfgErr) // the review fails, unless it would have been skipped under any settings
	if unread {
		log.Println(key, cfgSrc.Name+":", cfgErr)
	}
	profile = cmp.Or(profile, bodyProfile(pr.Body))
	cfg.Override = profile
	p.Configure(cfg)
	if !unread { // red: allow_failure may be false
		p = allowFailure(p, cfg)
	}
	// A draft's push reads the walkthrough only under opt_in, for whether someone asked.
	if pr.Draft && !unread && !cfg.ReviewsDraft(manual, cfg.Drafts == "opt_in") {
		if manual { // drafts: off, asked anyway: say why nothing comes
			return p.Reply("⏭️ Drafts get no review in this repo (`drafts` in " + cfgSrc.Name + "). Mark the PR ready for review for one.\n\n" + forge.Mark)
		}
		return nil // ready_for_review brings the review
	}
	s, err := walkthrough(f, p)
	if err != nil {
		return err
	}
	if s.State.SHA == sha && !manual {
		return nil // reviewed already, e.g. a redelivered event; `@app review` forces one
	}
	if pr.Draft && !cfg.ReviewsDraft(manual, s.State.Drafts) && (!unread || !s.State.Drafts) {
		return nil // opt_in, nobody asked yet
	}
	// Only under opt_in: a later switch to it doesn't start reviewing drafts asked about before. Settings that can't be
	// read may say opt_in, so the request is kept then too; once they can be, ReviewsDraft checks.
	s.State.Drafts = s.State.Drafts || pr.Draft && manual && (unread || cfg.Drafts == "opt_in") // kept by the walkthrough's first write below
	// Like a bot author: green, and `@app review` still reviews. A broken review.yaml reviews, its note says why.
	if !manual && cfgErr == nil && !cfg.Reviews(pr.Base.Ref, e.Repository.DefaultBranch) {
		s.Write(fmt.Sprintf("⏭️ **Review skipped:** base branch `%s` is not the default branch or in `base_branches`. For a review, %s.", pr.Base.Ref, again(f)), "")
		p.Status(sha, "success", "Skipped: base branch")
		return nil
	}
	// Dependency bumps and release PRs get no review unless asked for. Green, so a required check passes.
	// A self-hosted Renovate or Releasaurus on a user token is a User, under any name: its branch or its description tells.
	if (pr.User.Type == "Bot" || botBranch.MatchString(pr.Head.Ref) || botBody.MatchString(pr.Body)) && !manual {
		s.Write("⏭️ **Review skipped:** bot author. For a review, "+again(f)+".", "")
		p.Status(sha, "success", "Skipped: bot author")
		return nil
	}
	// Someone else's PR runs none of its code until a maintainer asks: only they can (trusted comments). Both lists
	// hold where set, so a repo's review.yaml narrows the server's, never widens it.
	login, on, list := pr.User.Login, cmp.Or(e.Forge, "github"), ""
	switch {
	case !listed(ReviewAuthors, on, login):
		list = "the server's `REVIEW_AUTHORS`"
	case !listed(cfg.ReviewAuthors, "", login): // a repo is on one forge: its authors are bare logins
		list = "`authors`"
	}
	if list != "" && !manual {
		s.Write(fmt.Sprintf("⏭️ **Review skipped:** `%s` is not in %s. For a review, %s.", login, list, again(f)), "")
		p.Status(sha, "success", "Skipped: author")
		return nil
	}
	// The lighthouse comes from this server when it has a public URL, else from the docs site: the forge fetches it.
	// GitHub picks a <source> by its theme setting; elsewhere the <img> follows the OS's color scheme.
	img := cmp.Or(ReportURL, "https://marcomaiermm.github.io/DiffHarbor") + "/reviewing"
	s.Write(fmt.Sprintf(`<picture><source media="(prefers-color-scheme: dark)" srcset="%[1]s-dark.svg">`+
		`<source media="(prefers-color-scheme: light)" srcset="%[1]s-light.svg">`+
		`<img src="%[1]s.svg" width="440" alt="A lighthouse sweeping its beam"></picture><br>⏳ **Reviewing** `+"`%[2]s` …", img, sha[:7]), "")
	desc, state := "Review completed", "success"
	p.Status(sha, "pending", "Review in progress")
	panicked := false
	defer func() {
		switch {
		// server.review keeps a push's review queued: the next push or a restart retries it; a chat's isn't.
		case errors.Is(err, proc.ErrCleanup):
			retry := "retried on the next push"
			if e.Kind != "pull_request" {
				retry = "ask again in a while"
			}
			s.Write(fmt.Sprintf("⚠️ Review of `%s` not started: cleaning up after the last job failed, %s.", sha[:7], retry), "")
			p.Status(sha, "error", "Review not started: cleanup failed, "+retry)
		case err != nil && !panicked && errors.Is(context.Cause(ctx), ErrShutdown): // a deploy: the server keeps it queued
			log.Println(key, sha[:7], "paused")
			s.Write(fmt.Sprintf("⏸️ Review of `%s` paused: the server is restarting, it resumes on its own.", sha[:7]), "")
			p.Status(sha, "pending", "Review paused: server restarting")
			err = ErrShutdown
		case err != nil && ctx.Err() != nil && !panicked: // PR closed or a newer push: that one gets the review
			log.Println(key, sha[:7], "stopped")
			s.Write(fmt.Sprintf("⏹️ Review of `%s` stopped.", sha[:7]), "")
			p.Status(sha, "error", "Review stopped")
			err = nil
		case errors.As(err, new(*review.ConditionError)): // pushing again helps only once it is fixed on the base branch
			s.Write(fmt.Sprintf("⚠️ Review of `%s` failed: a condition in %s: %s", sha[:7], cfgSrc.Name, text.OneLine(err.Error(), 200)), "")
			p.Status(sha, "error", "Review failed: a condition in "+cfgSrc.Name)
		case unread:
			s.Write(fmt.Sprintf("⚠️ Review of `%s` failed: %s couldn't be read from the base branch. Push again or %s.", sha[:7], cfgSrc.Name, again(f)), "")
			p.Status(sha, "error", "Review failed: "+cfgSrc.Name+" couldn't be read")
		case err != nil:
			s.Write(fmt.Sprintf("⚠️ Review of `%s` failed. Push again or %s.", sha[:7], again(f)), "")
			p.Status(sha, "error", "Review failed")
		default:
			p.Status(sha, state, desc)
		}
	}()
	defer proc.Recovered(func(pe error) { err, panicked = pe, true }) // a bug: a failed review, not a green one
	if unread {
		return fmt.Errorf("%s: %w", cfgSrc.Name, cfgErr)
	}
	footer := func(what string) string {
		if !listens(f) {
			return what + " · " + again(f) + " for a full review"
		}
		return fmt.Sprintf("%s · `@%s <question>` to ask, `@%s review` for a full review", what, f.Bot(), f.Bot())
	}

	id, err := forge.RepoID(f, e)
	if err != nil {
		return err
	}
	sb, err := agent.Workspace(ctx, id+slot(ctx))
	if err != nil {
		return err
	}
	defer sb.Close()
	sp := Spend{Time: start, Job: "review", Key: key, SHA: sha[:min(len(sha), 12)], Kind: "full", Result: "failed"} // ok at the end: a panic stays failed
	defer func() { logUsage(ctx, sb, sp, err) }()                                                                   // before sb.Close: it reads the sessions
	sp.stage("checkout")
	read, err := p.ReadToken()
	if err != nil {
		return err
	}
	raw, err := review.Checkout(ctx, sb, e.Repository.CloneURL, sha, "refs/heads/"+pr.Base.Ref, read)
	if err != nil {
		return err
	}
	sp.stage("context")
	prFiles := diff.Paths(raw)
	// On push only files whose changed lines differ from the last review: a rebase changes none.
	patches := diff.PatchIDs(raw)
	last := s.State // as the last review left it: the report's since marks
	var only map[string]bool
	if e.Action == "synchronize" && s.State.Patches != nil {
		if only = diff.Pushed(s.State.Patches, patches); only != nil {
			sp.Kind = "incremental"
		}
	}
	outline := diff.Analyze(raw)
	class := diff.Classify(raw) // the whole diff: review.yaml's ignore list hides no file from it
	sp.Risk = &class
	log.Printf("%s %s risk %s", key, sha[:7], class)
	s.Outline = &outline
	guide := writesReports() && cfg.Reports(len(prFiles)) // a large PR: a reading order and a report
	// A diff past diff.Max: in parts once someone asked for them on this PR, else code first up to diff.Max.
	s.State.Large = s.State.Large || e.Action == "large"
	skip, note := outline.Unread(sb.Repo(), func(p string) bool { return (only == nil || only[p]) && !cfg.Ignored(p) })
	parts, omitted := diff.Filter(raw, sb.Repo(), only, func(p string) bool { return skip[p] || cfg.Ignored(p) }, cfg.Parts(s.State.Large))
	if len(parts) > 0 {
		parts[len(parts)-1] += note
	}
	d := strings.Join(parts, "")
	sp.DiffChars = utf8.RuneCountInString(d)
	// the files a review with these settings reads in full: the parts' files without those a piece was left out of
	covered := func(ignored func(string) bool, n int) int {
		ps, rest := diff.Filter(raw, sb.Repo(), only, ignored, n)
		return len(slices.DeleteFunc(diff.Paths(strings.Join(ps, "")), func(f string) bool { return slices.Contains(rest, f) }))
	}
	used, word := "`"+pr.Base.Ref+"`'s", "PR"
	if cfgErr != nil || strings.TrimSpace(cfgSrc.Text) == "" {
		used = "the defaults"
	}
	if e.Forge == "gitlab" {
		word = "MR"
	}
	// in the walkthrough: a review that posts nothing, or has nothing to review, still says it
	cfgNote := configNote(raw, used, word, func(n string) (string, error) { return p.Read(sha, n) }, func(h review.Settings) bool {
		return len(omitted) > 0 && covered(h.Ignored, h.Parts(s.State.Large)) > covered(cfg.Ignored, cfg.Parts(s.State.Large))
	})
	if n := cfgSrc.Note(); n != "" {
		cfgNote = " · ⚠️ " + n + cfgNote
	}
	if strings.TrimSpace(d) == "" {
		log.Println(key, "nothing to review")
		desc = "Nothing to review"
		s.State = s.State.Update(review.Result{}, sha, prFiles, only == nil)
		s.State.Patches = diff.Reviewed(s.State.Patches, patches, nil)
		s.Write("", footer(fmt.Sprintf("Reviewed up to `%s` · nothing to review%s", sha[:7], cfgNote)))
		return nil
	}

	// before any pass: each takes its model from cfg
	changed := review.ChangedFiles(raw, only, cfg.Ignored)
	facts := review.PRFacts{Draft: pr.Draft, Author: pr.User.Login, Base: pr.Base.Ref, Fork: pr.Head.Repo.ID != e.Repository.ID}
	if cfg, err = cfg.Routed(review.NewFacts(d, changed, class, facts)); err != nil {
		return err
	}
	sp.Route = cfg.Route()

	threads, err := p.Threads()
	if err != nil {
		return err
	}
	// Every earlier finding of the PR, also on files this push left alone or renamed: findings go on the whole PR
	// diff. The model must not repeat them and may report open ones fixed. A fixed one it may report back, which
	// reopens its thread; without the closed ones a declined finding comes back on the next push.
	files := diff.Paths(d)
	var open, gone []forge.Thread
	var prior, addressed, closed []review.Comment
	// the newest 100: about 150 KB at most, as each is cut to its first comment and three short replies
	for _, t := range threads[max(0, len(threads)-100):] {
		// with the replies: a point declined there would come back as a new finding
		c := review.Comment{Path: t.Path, Line: cmp.Or(t.Line, t.Original), Body: text.Truncate(forge.Unseal(forge.Redact(t.Body)), 600) + t.Replies}
		switch {
		case t.Resolved && t.Addressed:
			gone, addressed = append(gone, t), append(addressed, c)
		case t.Resolved:
			closed = append(closed, c)
		default:
			open, prior = append(open, t), append(prior, c)
		}
	}

	base := baseFiles{ctx: ctx, p: p, sb: sb, sha: pr.Base.SHA, token: read, capped: e.Forge != "github"}
	var scripts []checks.Script
	for i, path := range cfg.CheckPaths() {
		if c := base.File(path); c != "" {
			f := filepath.Join(sb.Dir, fmt.Sprintf("checks-%d.sh", i))
			if err := sb.WriteFile(ctx, f, []byte(c)); err != nil {
				return err
			}
			scripts = append(scripts, checks.Script{Name: path, File: f})
		}
	}
	// at most 12,100 so nested rules keep their 6000 in TrustedContext's 18,500
	var ruled [][2]string // the rules files read: name, text
	rules := text.Truncate(cfg.ReadRules(func(n ...string) string {
		for _, name := range n {
			if t := base.File(name); t != "" {
				ruled = append(ruled, [2]string{name, t})
				return t
			}
		}
		return ""
	}), 12_100)
	ruleSet := report.ReadRules(pr.Base.SHA, rules, ruled)
	rules += base.NestedRules(files)
	base.Skills(cfg.SkillPaths(), filepath.Join(sb.Dir, "skills"))

	started := time.Now()
	var tid, tk string
	var tickets ticket.Found
	var regs []checks.Registry
	var docs []review.Doc
	commits := forge.Redact(review.Messages(ctx, sb))
	cfg.Authors = review.Authors(ctx, sb)
	own := pr.Head.Repo.ID == e.Repository.ID // a fork's author could name any ticket and read it in the review, or fetch the internal packages
	projects := []string{}
	if own {
		projects = cfg.Tickets
	}
	changes := review.Changes(ctx, sb) // the PR's commits with their files: the tickets' keys and stats
	var subjects []string
	for _, c := range changes {
		subjects = append(subjects, c.Subject)
	}
	repoIssues := issues(p, e, cfg, own)
	tickets = ticket.Lookup(ctx, projects, repoIssues, pr.Title, pr.Head.Ref, pr.Body, strings.Join(subjects, "\n"))
	tid, tk = tickets.ID, tickets.Section
	if own {
		regs, _ = checks.Registries(e.Owner()) // main checked them
		// what a doc says reaches the PR's comments: private repos only unless review.yaml opts in. Before Analyze:
		// docs reads the checkout as the merge base left it, its checks run the PR's code there.
		if picks := cfg.KnowledgeFor(prFiles); len(picks) > 0 && (e.Private() || cfg.KnowledgePublic) {
			docs = knowledge.Lookup(ctx, knowledge.Env{
				Key: key, Owner: e.Owner(), Repo: e.Repository.FullName, Diff: raw, Texts: []string{pr.Body, commits, tk},
				Sb: sb, Blob: p.Links().Blob, GitLab: e.Forge == "gitlab", Wiki: p.Wiki, Redact: forge.Redact,
			}, picks)
		}
	}
	var gates func() (string, error) // the report's gates pass reads the description and tickets only: beside the review
	if guide {
		gctx, stop := context.WithCancel(ctx)
		gates = review.StartGates(gctx, review.TermsInput{Agent: agent.Pi{}, Sandbox: sb, Settings: cfg, Body: forge.Redact(pr.Body), Tickets: tickets.Tickets})
		defer func() { // a failed or stopped review stops it too; before logUsage reads its session, and sb.Close
			stop()
			if gates != nil {
				_, _ = gates()
			}
		}()
	}
	since := ""              // the diff from the last reviewed head to this one
	var near map[string]bool // a push: minor findings only on what it changed, else every push finds new edge cases
	if only != nil {
		since, err = review.Since(ctx, sb, s.State.SHA, read)
		if err = cmp.Or(ctx.Err(), err); err != nil { // cancelled or git failed, not a force push: review nothing
			return err
		}
		if since != "" {
			near = diff.RightLines(since, true)
		}
	}
	sp.stage("analyze")
	r, stats, err := review.Analyze(ctx, review.Input{
		Agent: agent.Pi{}, Sandbox: sb, Title: forge.Redact(pr.Title), Body: forge.Redact(pr.Body), Commits: commits, Ticket: tk, Docs: docs, Parts: parts, Files: changed,
		Trusted: review.TrustedContext(rules, readLearnings(e.Owner(), e.Repo(), cfg.Learnings), readDeclined(e.Repo(), cfg.Learnings)), Checks: scripts, Registries: regs, Prior: prior, Addressed: addressed, Closed: closed, Noted: s.State.Noted(), Near: near, Settings: cfg, Risk: class, PR: facts,
		Guide:     guide && only == nil, // an incremental review sees a few files: the last full one's reading order stays
		PriorFlow: last.Flow,
	})
	if err == nil {
		err = ctx.Err() // a push or close stopped it: its findings went unverified, for a head that's gone
	}
	if err != nil {
		return err
	}
	sp.stage("post")
	sp.Findings, sp.Dropped = len(r.Comments), len(r.Dropped)
	if only != nil {
		if near != nil { // again after verify: it lowers severities and moves findings
			n := len(r.Comments)
			r.Comments = review.Fresh(r.Comments, near)
			if sp.OffPush, sp.OffPushEarly = n-len(r.Comments), r.OffPush; sp.OffPush+sp.OffPushEarly > 0 {
				log.Printf("%s minor findings and nits off the push dropped: %d before verify, %d after", key, sp.OffPushEarly, sp.OffPush)
			}
		}
		for i := range r.Comments {
			r.Comments[i].Fold = cfg.FoldPush(r.Comments[i])
		}
	}
	fixed := map[string]bool{}
	for _, i := range r.Fixed {
		p.Resolve(open[i], sha)
		fixed[open[i].ID] = true
	}
	forge.Prune(p, threads, fixed) // before Post: a finding back at a resolved one's line keeps its prompt
	post := r
	rm, vm := cfg.Models()
	// A run is stamped with the configured models: after a fallback, or for a finding of a later review.yaml
	// pass, they are not its own; per-pass models would need the agent to report them.
	post.Run = forge.Stamp(forge.Run{Version: cmp.Or(Version, "dev"), Review: rm, Verify: vm, SHA: sha[:min(len(sha), 12)]})
	var reopened int
	var free map[string]bool
	post.Comments, reopened, free = reopen(p, gone, sha, r.Comments)
	// one back but not reopened posts anew: its resolved thread mustn't keep it off the line
	seen := slices.DeleteFunc(slices.Clone(threads), func(t forge.Thread) bool { return free[t.ID] })

	kind := "full"
	if only != nil {
		kind = "incremental"
	}
	if agent.FallbackUntil.Load() > started.UnixMilli() { // some passes may have run on the fallback
		kind += " · fallback " + agent.FallbackFor(rm, "review")
	}
	if len(omitted) > 0 { // the rest only by name: findings cover part of the PR
		inline := len(slices.DeleteFunc(diff.Paths(d), func(f string) bool { return slices.Contains(omitted, f) }))
		kind += fmt.Sprintf(" · ⚠️ inline %d of %d files", inline, inline+len(omitted))
		if all, rest := diff.Filter(raw, sb.Repo(), only, cfg.Ignored, cfg.Parts(true)); cfg.Asks() && listens(f) && len(all) > len(parts) { // a box only the bot reads
			// a file with a piece still left out isn't one "review all" reviews
			full := slices.DeleteFunc(diff.Paths(strings.Join(all, "")), func(f string) bool { return slices.Contains(rest, f) })
			s.Ask = forge.AskLarge(len(full), inline+len(omitted), len(all), f.Boxes(), f.Bot())
		}
	}
	if tid != "" {
		kind += " · ticket " + tid
	}
	if profile != "" {
		kind += " · profile " + profile
	}
	if cfgErr != nil {
		kind += " · ⚠️ " + cfgSrc.Name + " ignored: " + text.OneLine(cfgErr.Error(), 120)
	}
	n := 0
	lines := diff.NewLines(raw)
	posted := posts(only == nil, post, seen, lines)
	if posted {
		// Lines of the whole PR diff take inline comments, also in files this incremental review skipped: only
		// a thread can be resolved once fixed.
		if n, err = p.Post(sha, post, seen, raw,
			fmt.Sprintf("%s · %s · %s · %ds", stats, kind, sha[:7], int(time.Since(started).Round(time.Second).Seconds()))); err != nil {
			return err
		}
	} else {
		p.Publish() // the answers to fixed threads
	}
	n += reopened
	still := -len(r.Fixed) // earlier findings left open: all open threads, not the newest 100 the review saw
	for _, t := range threads {
		if !t.Resolved {
			still++
		}
	}
	desc = text.Count(n, "finding")
	if len(r.Fixed) > 0 {
		desc += fmt.Sprintf(", %d fixed", len(r.Fixed))
	}
	if still > 0 {
		desc += fmt.Sprintf(", %d earlier still open", still)
	}
	// their part failed: not green, the next push or `@app review` reviews them; a report's merge status counts them
	// as the gap in the review instead
	if len(r.Failed) > 0 {
		desc, state = desc+", "+text.Count(len(r.Failed), "file")+" not reviewed", "error"
	}
	log.Printf("%s %s %s %s: %s", key, sha[:7], kind, stats, desc)
	s.State = s.State.Update(r, sha, prFiles, only == nil)
	if cfg.FollowUps == "off" {
		s.State.FollowUps = nil
	}
	s.State.Offer = ""
	if len(s.State.FollowUps) > 0 && listens(f) {
		s.State.Offer = ticketsTo(cfg, tickets).offer(f.Bot())
	}
	left := slices.Concat(omitted, r.Failed)
	slices.Sort(left)
	s.State.Unreviewed = slices.Compact(left)
	cs := stillOpen(threads, open, r, post, seen, lines, posted)
	risk := forge.Risked(cs, failing(r.Tests))
	s.State.Risk = &risk
	ids := threadIDs(threads, p.Posted())
	opened, resolved := findingRows(threads, open, gone, cs, r, post, ids, near, sha)
	s.State.Open, s.State.OpenN = forge.Rows(opened)
	s.State.Resolved, s.State.ResolvedN = forge.Rows(resolved)
	s.State.Threads = ""
	if len(opened)+len(resolved) > 0 {
		s.State.Threads = p.Links().Thread
	}
	// a file with a piece left out isn't reviewed: the next push reviews it again
	s.State.Patches = diff.Reviewed(s.State.Patches, patches, slices.DeleteFunc(diff.Paths(d), func(f string) bool {
		return slices.Contains(r.Failed, f) || slices.Contains(omitted, f)
	}))
	banner := ""
	switch {
	case n == 0 && still > 0:
		banner = fmt.Sprintf("No actionable comments were generated in the latest review; %s from earlier reviews still open.", text.Count(still, "finding"))
	case n == 0:
		banner = "No actionable comments were generated in the latest review."
	}
	reviewed := footer(fmt.Sprintf("Reviewed up to `%s` · %s%s", sha[:7], desc, cfgNote))
	// Right after posting: a restart from here on finds this head reviewed, rather than posting its findings again.
	s.Write(banner, reviewed)
	merge := false // the report's merge status set the commit status
	if guide {
		sp.stage("report")
		st := s.State
		d := report.Data{
			Repo: e.Repository.FullName, Number: pr.Number, Title: pr.Title, URL: pr.HTMLURL, SHA: pr.Head.SHA,
			Summary: st.Summary, Diagram: st.Diagram, Effort: st.Effort, Decisions: st.Decisions, Story: st.Story, Flow: st.Flow,
			Brief:       st.Brief,
			Walkthrough: st.Files, Commits: review.Commits(ctx, sb, read), Outline: outline, Risk: class, Findings: openFindings(threads, open, r),
			Diff: raw, Routine: r.Routine, Themes: cfg.SyntaxTheme,
			Others: others(p, e.Key(), raw), Behind: review.Behind(ctx, sb),
			Conflicts: pr.Mergeable != nil && !*pr.Mergeable, Forge: p.Links(),
			Bot: f.Bot(), Threads: ids,
			Docs: docs, Dropped: r.Dropped, Failed: r.Failed, Omitted: omitted, Tests: r.Tests, Sources: report.Sources(sb, raw),
		}
		d.Symbols, d.Shapes, d.Nodes, d.UsesCut = report.Symbols(sb, raw)
		d.PR = report.Header(ctx, sb, report.PR{Created: pr.CreatedAt, Author: pr.User.Login, Head: pr.Head.Ref, Base: pr.Base.Ref, Body: forge.Redact(pr.Body)})
		d.Knowledge = report.Learn(ctx, sb, raw, pr.CreatedAt)
		d.CI = ciOf(ctx, p, sb, key, sha, prFiles)
		d.Members = membersOf(p, key)
		d.Outside = report.Outside(d.Symbols)
		d.Rules, d.Parts = ruleSet, len(parts)
		report.Static(ctx, sb, &d, diff.Paths(strings.Join(parts, ""))) // before the map: its Before merging reads Env
		// no map to draw: code can still name a table the PR drops
		if d.Map = report.BuildMap(sb, d, d.Outside); d.Map == nil {
			d.Drops = report.Drops(sb, d)
		}
		d.Route = report.BuildRoute(d)
		if since == "" && last.SHA != "" && last.SHA != sha { // a full review after an earlier one: git fails, no marks
			since, _ = review.Since(ctx, sb, last.SHA, read)
		}
		d.Since = report.SinceLines(since, raw, last.Patches)
		report.Quote(ctx, sb, &d) // the lines that still name a dropped table: places the map or Drops brought
		d.Tickets, d.FollowUps, d.TicketErrs, d.TicketsCapped = tickets.Tickets, tickets.FollowUps, tickets.Failed, tickets.Capped
		d.Split = report.SplitTickets(tickets.Keys, repoIssues, changes, d.Flow)
		d.SplitOff = cfg.SuggestSplit.Lines == 0 && cfg.SuggestSplit.Files == 0
		var decls []string // the declarations the PR adds or changes: places the contract pass may cite
		for name, ss := range d.Symbols {
			for _, sy := range ss {
				if sy.State != "" {
					decls = append(decls, fmt.Sprintf("%s:%d %s", sy.Path, sy.Line, name))
				}
			}
		}
		slices.Sort(decls)
		terms := review.TermsInput{
			Agent: agent.Pi{}, Sandbox: sb, Settings: cfg, Body: forge.Redact(pr.Body),
			Tickets: d.Tickets, Summary: st.Summary, Flow: st.Flow, Walk: st.Files, Findings: d.Findings, Decls: decls, Gates: gates,
		}
		s.State.Secret = reportSecret(s.State.Secret)
		hunks := report.CardHunks(d, cfg.Ignored) // before the passes start: it builds the page, which writes to d.Route
		var cards sync.WaitGroup
		cards.Go(func() {
			defer proc.Recovered(func(err error) { log.Println(key, err) })
			d.CardTexts = cardTexts(e, s.State.Secret, hunks, func(hs []review.Hunk) map[string]string { return review.CardTexts(ctx, terms, hs) })
		})
		d.Terms = review.ReadTerms(ctx, terms)
		cards.Wait()
		var now report.Version
		s.State.Report, now = writeReport(e, s.State.Secret, s.State.Report, d)
		s.Write(banner, reviewed) // again, with the report's link
		if now.Short != "" {      // the report's merge status decides (decision 6): failure only when blocked, its short form says why
			desc, state, merge = text.OneLine(now.Short, 140), "success", true
			if now.Blocked {
				state = "failure"
			}
		}
	}
	if w := fmt.Sprintf("%s, merge risk %d/5", desc, risk.Score); !merge && len(w) <= 140 { // GitHub's limit
		desc = w
	}
	sp.Result = "ok"
	if len(r.Failed) > 0 {
		sp.Result = "partial"
	}
	return nil
}

// baseFiles reads the base's files for the trusted context from the checkout, where git has the base commit: on
// some forges each file or dir is an API call of seconds. The commit's, never the head's or the work tree's: the
// PR's author writes those. Each read the checkout can't answer goes to the forge, as before: no commit, a git error,
// a name git spells otherwise, a symlink or submodule (the forges follow links, each its own way).
type baseFiles struct {
	ctx        context.Context
	p          forge.PR
	sb         *proc.Sandbox
	sha, token string
	capped     bool // NestedRules reads 40 dirs: the forges that list each dir, all but GitHub's one tree
}

// regular is a file's mode, not a symlink's, a dir's or a submodule's.
func regular(mode string) bool { return mode == "100644" || mode == "100755" }

// entries lists names at the base, ok false where the forge must answer: one isn't spelled as git spells it.
func (b baseFiles) entries(names ...string) (map[string]review.Entry, bool) {
	for _, n := range names {
		if path.Clean(n) != n {
			return nil, false
		}
	}
	es, err := review.Entries(b.ctx, b.sb, b.sha, names...)
	return es, err == nil
}

// File is forge.PR's File at the base: the first of names that exists.
func (b baseFiles) File(names ...string) string {
	if es, ok := b.entries(names...); ok {
		for _, n := range names {
			e, there := es[n]
			if !there {
				continue
			}
			if regular(e.Mode) {
				if s, err := review.Blob(b.ctx, b.sb, e.ID, b.token); err == nil {
					return s
				}
			}
			return b.p.File(b.sha, names...)
		}
		return ""
	}
	return b.p.File(b.sha, names...)
}

// NestedRules is forge.PR's NestedRules at the base: AGENTS.md, else CLAUDE.md, in each dir above files.
func (b baseFiles) NestedRules(files []string) string {
	dirs := forge.RuleDirs(files)
	if b.capped {
		dirs = dirs[:min(len(dirs), 40)]
	}
	ls := make([]string, len(dirs))
	for i, d := range dirs {
		ls[i] = d + "/"
	}
	es, err := review.Entries(b.ctx, b.sb, b.sha, ls...) // the diff's dirs, as git spells them
	if err != nil {
		return b.p.NestedRules(b.sha, files)
	}
	pick := map[string]string{}
	for _, d := range dirs {
		for _, n := range []string{"CLAUDE.md", "AGENTS.md"} { // AGENTS.md last: it wins
			if e, there := es[d+"/"+n]; there {
				if !regular(e.Mode) {
					return b.p.NestedRules(b.sha, files)
				}
				pick[d] = d + "/" + n
			}
		}
	}
	return forge.Rules(pick, func(f string) string { return b.File(f) })
}

// Skills is forge.PR's Skills at the base, asked only for the dirs that exist there: a missing one costs the forge a
// call that fails. The copy stays the forge's, which follows a skill's symlinks.
func (b baseFiles) Skills(dirs []string, dst string) {
	if es, ok := b.entries(dirs...); ok {
		dirs = slices.DeleteFunc(slices.Clone(dirs), func(d string) bool { _, there := es[d]; return !there })
	}
	b.p.Skills(b.sha, dirs, dst)
}

// configNote is the walkthrough's note on a PR whose diff (raw) adds, changes or deletes a settings file: the review
// read the base branch's (used: "`main`'s" or "the defaults"), so the change applies after the merge. The head's
// version (read only then) that doesn't load says why, before it's merged. One that another file there overrides never
// applies, changed by the same PR or not; if that one can't be read, nobody knows. wider: the head's settings would
// read more files.
func configNote(raw, used, word string, head func(string) (string, error), wider func(review.Settings) bool) string {
	there := map[string]bool{} // the changed settings files: whether one is still there
	added := map[string]bool{}
	for _, h := range diff.Heads(raw) {
		if _, seen := there[h.From]; h.From != "" && !seen { // seen: another file may have taken its place
			there[h.From] = false
		}
		there[h.Path], added[h.Path] = !h.Deleted, h.New
	}
	var names, left []string // those changed, and those of them still there
	for _, n := range review.SettingsFiles {
		if is, changed := there[n]; changed {
			names = append(names, n)
			if is {
				left = append(left, n)
			}
		}
	}
	if len(names) == 0 {
		return ""
	}
	change := func(names []string) (string, string) {
		if len(names) > 1 {
			return strings.Join(names, " and ") + " change", "apply"
		}
		return names[0] + " changes", "applies"
	}
	h, src, err := review.ReadSettings(func(n string) (string, error) {
		t, err := head(n)
		if there[n] && errors.Is(err, fs.ErrNotExist) { // the forge lacks the head, e.g. after a force push
			err = errors.New("missing at the head")
		}
		return t, err
	})
	unread := review.Unread(err)
	pos := func(n string) int { return slices.Index(review.SettingsFiles, n) }
	if src.Found && pos(src.Name) < pos(names[0]) {
		what, _ := change(names)
		return fmt.Sprintf(" · ⚠️ %s in this %s without effect: %s overrides it", what, word, src.Name)
	}
	counts := src.Found || there[src.Name] // not known of a file the PR leaves alone that can't be read
	loses := func(n string) bool { return counts && slices.Contains(left, n) && pos(n) > pos(src.Name) }
	over := ""
	if lost := slices.DeleteFunc(slices.Clone(left), func(n string) bool { return !loses(n) }); len(lost) > 0 {
		names = slices.DeleteFunc(names, loses)
		what, _ := change(lost)
		over = "; " + what + " without effect: " + src.Name + " overrides it"
	}
	if added[src.Name] { // the file that counted until now, if the PR leaves it as it is
		was := slices.IndexFunc(review.SettingsFiles, func(n string) bool {
			_, changed := there[n]
			return changed && !added[n] || !changed && slices.Contains(src.Ignored, n)
		})
		if was >= 0 {
			n := review.SettingsFiles[was]
			if _, changed := there[n]; !changed {
				over += "; " + n + " no longer counts then"
			}
		}
	}
	what, applies := change(names)
	if unread && !counts && pos(src.Name) < pos(names[len(names)-1]) { // it may override a changed one
		they := "it"
		if len(names) > 1 {
			they = "they"
		}
		return fmt.Sprintf(" · ⚠️ %s in this %s; whether %s %s after the merge is unknown: %s couldn't be read; this review used %s", what, word, they, applies, src.Name, used)
	}
	note := fmt.Sprintf(" · ⚠️ %s in this %s and %s after the merge; this review used %s", what, word, applies, used)
	the := "the new one"
	switch {
	case unread && !counts:
		return note + "; " + src.Name + " couldn't be read to check it"
	case unread:
		return note + "; the new one couldn't be read to check it" + over
	case !src.Found: // none is left
		return note
	case !slices.Contains(names, src.Name): // with the one before it deleted, another file counts
		the = src.Name + ", which then counts,"
	}
	switch {
	case err != nil:
		note += "; " + the + " is broken: " + text.OneLine(err.Error(), 120)
	case wider(h):
		note += "; " + the + " would review more of its files"
	case the != "the new one":
		note += "; " + src.Name + " counts then"
	}
	return note + over
}

// greenPR is a PR whose failed statuses post as success, their description unchanged: review.yaml's allow_failure.
// GitLab counts the status as a job of the pipeline, and neither forge's status takes an allow_failure of its own.
type greenPR struct{ forge.PR }

func (p greenPR) Status(sha, state, desc string) {
	if state == "failure" || state == "error" {
		state = "success"
	}
	p.PR.Status(sha, state, desc)
}

// allowFailure wraps p in greenPR when cfg allows failure.
func allowFailure(p forge.PR, cfg review.Settings) forge.PR {
	if cfg.AllowsFailure() {
		return greenPR{p}
	}
	return p
}

// ErrMoved is GiveUp's for a PR whose head isn't the queued one any more: the runs that stopped were on another.
var ErrMoved = errors.New("the head moved")

// ErrShutdown is the cause the server cancels its running jobs with on SIGTERM: a review says it is paused and returns
// it, the server keeps the job on disk for the next start.
var ErrShutdown = errors.New("server shutting down")

// GiveUp marks e's review failed without running it: the server stopped during each of its last tries times. Another
// error: the walkthrough's note isn't out, the server tries again.
func GiveUp(f forge.Forge, e *forge.Event, tries int) error {
	p, err := f.Open(e)
	if err != nil {
		return err
	}
	queued := e.PullRequest.Head.SHA
	if err := p.Refresh(); err != nil || e.PullRequest.State != "open" {
		return err
	}
	if e.PullRequest.Head.SHA != queued {
		return ErrMoved
	}
	s, err := walkthrough(f, p)
	if err != nil {
		return err
	}
	sha := e.PullRequest.Head.SHA
	if cfg, err := settings(e, p); !review.Unread(err) { // else red: allow_failure may be false
		p = allowFailure(p, cfg)
	}
	err = s.Post(fmt.Sprintf("⚠️ Review of `%s` not retried: the server stopped during each of its last %d tries, "+
		"maybe the PR's tests or checks ran out of memory. Comment `@%s review` to try again.", sha[:min(len(sha), 7)], tries, f.Bot()), "")
	p.Status(sha, "error", "Review failed: the server stopped during it") // logs its own failure, as every Status
	return err
}

// settings are those of e's PR for a job that only needs them in passing: broken or unread, the defaults.
func settings(e *forge.Event, p forge.PR) (review.Settings, error) {
	cfg, src, err := review.ReadSettings(func(n string) (string, error) { return p.Read(e.PullRequest.Base.SHA, n) })
	if err != nil {
		log.Println(e.Key(), src.Name+":", err)
	}
	return cfg, err
}

// failing counts the tests that fail, a subtest with its test once, and the packages that don't build.
func failing(t checks.Tests) int {
	n := len(t.Broken)
	for name, out := range t.Ran {
		if out == "fail" && !strings.Contains(name, "/") {
			n++
		}
	}
	return n
}

// listens reports whether the bot answers comments: not in a CI job (diffharbor ci), whose forge has no bot. The
// report page then offers no @bot either.
func listens(f forge.Forge) bool { return f.Bot() != "" }

// again is how the walkthrough says to ask for a review: on the server a comment, in a CI job a re-run of it.
func again(f forge.Forge) string {
	if !listens(f) {
		return "re-run the DiffHarbor job"
	}
	return fmt.Sprintf("comment `@%s review`", f.Bot())
}

// walkthrough loads the PR's walkthrough, with AskAgain's box where the bot answers comments: a CI job's has none.
func walkthrough(f forge.Forge, p forge.PR) (*forge.Sticky, error) {
	s, err := forge.LoadSticky(p)
	if err == nil && listens(f) {
		s.Again = forge.AskAgain(f.Bot())
	}
	return s, err
}

// ReviewAuthors is REVIEW_AUTHORS: the logins whose PRs get reviewed without asking on every repo, each forge:login
// for one forge's PRs or a bare login for any forge's (ParseAuthors, CheckAuthors); nil = everyone's.
var ReviewAuthors []string

// forgeNames are the values of an Event's Forge: the prefixes REVIEW_AUTHORS takes.
var forgeNames = []string{"github", "gitlab", "forgejo"}

// ParseAuthors reads REVIEW_AUTHORS, logins by commas or spaces. A prefix that is no forge (a typo) or a prefix
// without a login is an error: it would list nobody, or someone else.
func ParseAuthors(v string) ([]string, error) {
	authors := strings.Fields(strings.ReplaceAll(v, ",", " "))
	if len(authors) == 0 {
		return nil, errors.New("no login in it")
	}
	for _, a := range authors {
		f, login, ok := strings.Cut(a, ":")
		switch {
		case ok && !slices.Contains(forgeNames, strings.ToLower(f)):
			return nil, fmt.Errorf("%q: %q is no forge, want one of %s", a, f, strings.Join(forgeNames, ", "))
		case ok && login == "":
			return nil, fmt.Errorf("%q: no login after the forge", a)
		}
	}
	return authors, nil
}

// CheckAuthors fails when the server takes PRs of more than one forge and REVIEW_AUTHORS has a bare login: it would
// let in that name on each of them, also whoever registers it later on a forge where it is still free.
func CheckAuthors(forges []string) error {
	if len(forges) < 2 {
		return nil
	}
	for _, a := range ReviewAuthors {
		if !strings.Contains(a, ":") {
			return fmt.Errorf("REVIEW_AUTHORS: %q names no forge, and this server takes %s: write forge:login, e.g. %s:%s",
				a, strings.Join(forges, " and "), forges[0], a)
		}
	}
	return nil
}

// listed reports whether the login on forge f is in authors, in any case: a forge:login entry for f or a bare login.
// f "" takes bare logins only, each entry whole. A nil list (unset) lists everyone, an empty one nobody.
func listed(authors []string, f, login string) bool {
	return authors == nil || slices.ContainsFunc(authors, func(a string) bool {
		if af, al, ok := strings.Cut(a, ":"); ok && f != "" {
			return strings.EqualFold(af, f) && strings.EqualFold(al, login)
		}
		return strings.EqualFold(a, login)
	})
}

// prPath is what a PR's address has after its repo's.
var prPath = regexp.MustCompile(`(?:/-)?/(?:pulls?|merge_requests)/\d+$`)

// issues are the repo's own a review may read: none with "tickets": []. For a fork's PR only where whoever sees the
// repo sees its issues: GitLab can hide a public project's.
func issues(p forge.PR, e *forge.Event, cfg review.Settings, own bool) ticket.Issues {
	off := cfg.Tickets != nil && len(cfg.Tickets) == 0
	readable := own || e.Forge == "github" || e.Forge == "forgejo" && e.PullRequest.Base.Repo.Visibility == "public"
	if off || !readable {
		return ticket.Issues{}
	}
	return ticket.Issues{Path: e.Repository.FullName, Repo: prPath.ReplaceAllString(e.PullRequest.HTMLURL, ""), Get: p.Issue}
}

// botBranch is the branch of a dependency bump, Renovate's or Dependabot's default prefix, or of a Releasaurus
// release; botBody is the hidden comments Renovate puts in every description, whatever its branchPrefix.
var (
	botBranch = regexp.MustCompile(`^(renovate/|dependabot/|releasaurus-release-)`)
	botBody   = regexp.MustCompile(`<!--renovate-(debug|config-hash):`)
)

// maxClash is the PRs others fetches the diff of, those sharing the most files first.
const maxClash = 8

// others is the open PRs that change files this one does, the most shared first; for the first maxClash also where
// both change the same lines. nil when the forge fails: the report goes without.
// A PR's first 100 files only; past that a shared file can go unseen.
func others(p forge.PR, key, raw string) []report.Other {
	prs, err := p.Others()
	if err != nil {
		log.Println(key, "other PRs:", err)
		return nil
	}
	ours := map[string][][2]int{}
	read := func(p, f string) { ours[p] = diff.OldRanges(f) }
	diff.EachFile(raw, read)
	diff.EachDeleted(raw, read)
	var out []report.Other
	for _, o := range prs {
		o.Files = slices.DeleteFunc(o.Files, func(f string) bool { _, ok := ours[f]; return !ok })
		if len(o.Files) > 0 {
			out = append(out, o)
		}
	}
	slices.SortStableFunc(out, func(a, b report.Other) int { return len(b.Files) - len(a.Files) })
	for i := range out[:min(len(out), maxClash)] {
		ps, err := p.Patches(out[i].Number)
		if err != nil {
			log.Println(key, "other PRs:", err)
			break
		}
		for _, f := range out[i].Files {
			if diff.Overlap(ours[f], diff.OldRanges(ps[f])) {
				out[i].Clash = append(out[i].Clash, f)
			}
		}
	}
	return out
}

// openFindings is what the report shows inline: the threads still open after this review, Earlier, and its new findings.
func openFindings(threads, open []forge.Thread, r review.Result) []review.Comment {
	fixed := map[string]bool{}
	for _, i := range r.Fixed {
		fixed[open[i].ID] = true
	}
	var cs []review.Comment
	for _, t := range threads {
		if !t.Resolved && !fixed[t.ID] {
			c := forge.Parse(forge.Clean(t.Body))
			c.Path, c.Line, c.Earlier = t.Path, t.Line, true
			cs = append(cs, c)
		}
	}
	return append(cs, r.Comments...)
}

// threadIDs is the comment id of each finding's thread: the ids Post read back, and the open threads' of earlier reviews.
func threadIDs(threads []forge.Thread, posted map[string]int64) map[string]int64 {
	ids := map[string]int64{}
	maps.Copy(ids, posted)
	for _, t := range threads {
		if !t.Resolved && t.Comment > 0 {
			c := forge.Parse(forge.Clean(t.Body))
			c.Path, c.Line = t.Path, t.Line
			ids[report.ThreadKey(c)] = t.Comment
		}
	}
	return ids
}

// stillOpen is what is open after the post: the threads left open, the findings reopen brought back (r's not in
// post) and, if the review posted, the ones Post sends, as Split keeps them.
func stillOpen(threads, open []forge.Thread, r, post review.Result, seen []forge.Thread, lines map[string]string, posted bool) []review.Comment {
	cs := openFindings(threads, open, review.Result{Fixed: r.Fixed})
	for _, c := range r.Comments {
		if !slices.Contains(post.Comments, c) {
			cs = append(cs, c)
		}
	}
	if posted {
		inline, outside, folded := forge.Split(post, seen, lines)
		for _, f := range slices.Concat(inline, outside, folded) {
			cs = append(cs, f.Comment)
		}
	}
	return cs
}

// findingRows is the walkthrough's list after the post. Open: cs, what stillOpen counts, but the folded ones, which
// have no thread to track; tagged new, back (reopen brought it back) or, in a push review, new in code an earlier
// round read (off near; nil in a full review). Resolved: every thread resolved after it, fixed in a commit when our
// AddressedIn resolved it, or by someone, fixed or declined.
func findingRows(threads, open, gone []forge.Thread, cs []review.Comment, r, post review.Result, ids map[string]int64, near map[string]bool, sha string) (opened, resolved []forge.Row) {
	reopened := map[string]bool{}
	for _, c := range cs {
		if c.Fold {
			continue
		}
		row := forge.Row{Severity: c.Severity, Title: text.OneLine(cmp.Or(c.Title, c.Body), 150), Path: c.Path, Line: c.Line, ID: ids[report.ThreadKey(c)]}
		switch {
		case c.Earlier:
		case slices.Contains(r.Comments, c) && !slices.Contains(post.Comments, c): // reopen took it out of post
			row.Tag = "back"
			if c.Again != nil && *c.Again >= 0 && *c.Again < len(gone) {
				row.ID, reopened[gone[*c.Again].ID] = gone[*c.Again].Comment, true
			}
		case near != nil && !near[fmt.Sprintf("%s:%d", c.Path, c.Line)]:
			row.Tag = "new, in code from an earlier round"
		default:
			row.Tag = "new"
		}
		opened = append(opened, row)
	}
	fixed := map[string]bool{}
	for _, i := range r.Fixed {
		fixed[open[i].ID] = true
	}
	for _, t := range threads {
		if !fixed[t.ID] && (!t.Resolved || reopened[t.ID]) {
			continue
		}
		c := forge.Parse(forge.Clean(t.Body))
		row := forge.Row{Severity: c.Severity, Title: text.OneLine(cmp.Or(c.Title, c.Body), 150), Path: t.Path, Line: t.Line, ID: t.Comment}
		if row.Fixed = forge.FixedIn(t); fixed[t.ID] {
			row.Fixed = sha[:min(len(sha), 7)]
		}
		resolved = append(resolved, row)
	}
	return opened, resolved
}

// reopen reopens the thread of each fixed finding (gone) that one of cs brings back, and returns the others to post,
// how many it reopened and the threads of those it brings back but left resolved (by ID): posted anew at its line,
// Split would drop one there. A folded one stays folded; one on another file than its thread, or refused, posts anew.
func reopen(p forge.PR, gone []forge.Thread, sha string, cs []review.Comment) (post []review.Comment, n int, free map[string]bool) {
	done := map[int]bool{}
	free = map[string]bool{}
	for _, c := range cs {
		if c.Again != nil && *c.Again >= 0 && *c.Again < len(gone) { // Analyze bounds it: no panic if that changes
			t := gone[*c.Again]
			if !c.Fold && !done[*c.Again] && t.Path == c.Path {
				err := p.Reopen(t, sha, forge.Finding{Comment: c})
				if err == nil {
					done[*c.Again] = true
					continue
				}
				log.Println("reopen:", err)
			}
			free[t.ID] = true
		}
		post = append(post, c)
	}
	for i := range done { // a repeat of one reopened: its thread holds it off
		delete(free, gone[i].ID)
	}
	return post, len(done), free
}
