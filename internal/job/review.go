// Package job runs what a webhook asks for on one PR: a review (incremental diff, walkthrough comment, inline
// findings, resolving fixed threads, the report) or an answer in a thread. It joins the review engine to a forge.
package job

import (
	"bytes"
	"cmp"
	"compress/gzip"
	"context"
	"crypto/rand"
	"diffharbor/internal/agent"
	"diffharbor/internal/checks"
	"diffharbor/internal/diff"
	"diffharbor/internal/forge"
	"diffharbor/internal/knowledge"
	"diffharbor/internal/proc"
	"diffharbor/internal/report"
	"diffharbor/internal/review"
	"diffharbor/internal/store"
	"diffharbor/internal/text"
	"diffharbor/internal/ticket"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"maps"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

// pushed is the files a push changed since the last review, by their patch ids; nil when the PR lost a quarter of
// its files or more (its base took them, or the push dropped them): summary, diagram and effort describe a PR that
// is gone, so the review is a full one.
// ponytail: a quarter by file count; by changed lines if a few large files leaving goes unseen.
func pushed(last, now map[string]string) map[string]bool {
	gone := 0
	for f := range last {
		if _, ok := now[f]; !ok {
			gone++
		}
	}
	if gone > 0 && gone*4 >= len(last) {
		return nil
	}
	only := map[string]bool{}
	for f, id := range now {
		if last[f] != id {
			only[f] = true
		}
	}
	return only
}

// posts reports whether a review posts one: a full review always, so the bot shows up under Reviewers, an
// incremental one only with a finding that isn't folded and that Split on the diff's lines keeps. Folded ones have no
// thread to hold them: alone they would come back on every push.
func posts(full bool, r review.Result, threads []forge.Thread, lines map[string]string) bool {
	inline, outside, _ := forge.Split(r, threads, lines)
	return full || len(inline)+len(outside) > 0
}

// Review reviews the event's PR on f; profile is `@bot review <profile>`'s, over the description's and review.json's.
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
	baseJSON := p.File(pr.Base.SHA, "review.json")
	cfg, cfgErr := review.LoadSettings(baseJSON)
	profile = cmp.Or(profile, bodyProfile(pr.Body))
	cfg.Override = profile
	p.Configure(cfg)
	p = allowFailure(p, cfg)
	// A draft's push reads the walkthrough only under opt_in, for whether someone asked.
	if pr.Draft && !cfg.ReviewsDraft(manual, cfg.Drafts == "opt_in") {
		if manual { // drafts: off, asked anyway: say why nothing comes
			return p.Reply("⏭️ Drafts get no review in this repo (`drafts` in review.json). Mark the PR ready for review for one.\n\n" + forge.Mark)
		}
		return nil // ready_for_review brings the review
	}
	s, err := forge.LoadSticky(p)
	if err != nil {
		return err
	}
	if s.State.SHA == sha && !manual {
		return nil // reviewed already, e.g. a redelivered event; `@app review` forces one
	}
	if pr.Draft && !cfg.ReviewsDraft(manual, s.State.Drafts) {
		return nil // opt_in, nobody asked yet
	}
	// Only under opt_in: a later switch to it doesn't start reviewing drafts asked about before.
	s.State.Drafts = s.State.Drafts || pr.Draft && manual && cfg.Drafts == "opt_in" // kept by the walkthrough's first write below
	// Like a bot author: green, and `@app review` still reviews. A broken review.json reviews, its note says why.
	if !manual && cfgErr == nil && !cfg.Reviews(pr.Base.Ref, e.Repository.DefaultBranch) {
		s.Write(fmt.Sprintf("⏭️ **Review skipped:** base branch `%s` is not the default branch or in `base_branches`. Comment `@%s review` for one.", pr.Base.Ref, f.Bot()), "")
		p.Status(sha, "success", "Skipped: base branch")
		return nil
	}
	// Dependency bumps and release PRs get no review unless asked for. Green, so a required check passes.
	// A self-hosted Renovate on a user token is a User, under any name: its branch or its description tells.
	if (pr.User.Type == "Bot" || botBranch.MatchString(pr.Head.Ref) || botBody.MatchString(pr.Body)) && !manual {
		s.Write(fmt.Sprintf("⏭️ **Review skipped:** bot author. Comment `@%s review` for one.", f.Bot()), "")
		p.Status(sha, "success", "Skipped: bot author")
		return nil
	}
	// Someone else's PR runs none of its code until a maintainer asks: only they can (trusted comments). Both lists
	// hold where set, so a repo's review.json narrows the server's, never widens it.
	login, list := pr.User.Login, ""
	switch {
	case !listed(ReviewAuthors, login):
		list = "the server's `REVIEW_AUTHORS`"
	case !listed(cfg.ReviewAuthors, login):
		list = "`authors`"
	}
	if list != "" && !manual {
		s.Write(fmt.Sprintf("⏭️ **Review skipped:** `%s` is not in %s. Comment `@%s review` for one.", login, list, f.Bot()), "")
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
		case err != nil:
			s.Write(fmt.Sprintf("⚠️ Review of `%s` failed. Push again or comment `@%s review`.", sha[:7], f.Bot()), "")
			p.Status(sha, "error", "Review failed")
		default:
			p.Status(sha, state, desc)
		}
	}()
	defer proc.Recovered(func(pe error) { err, panicked = pe, true }) // a bug: a failed review, not a green one
	footer := func(what string) string {
		return fmt.Sprintf("%s · `@%s <question>` to ask, `@%s review` for a full review", what, f.Bot(), f.Bot())
	}

	id, err := forge.RepoID(f, e)
	if err != nil {
		return err
	}
	sb, err := agent.Workspace(ctx, id)
	if err != nil {
		return err
	}
	defer sb.Close()
	sp := Spend{Time: start, Job: "review", Key: key, SHA: sha[:min(len(sha), 12)], Kind: "full", Result: "failed"} // ok at the end: a panic stays failed
	defer func() { logUsage(ctx, sb, sp, err) }()                                                                        // before sb.Close: it reads the sessions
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
	var only map[string]bool
	if e.Action == "synchronize" && s.State.Patches != nil {
		if only = pushed(s.State.Patches, patches); only != nil {
			sp.Kind = "incremental"
		}
	}
	outline := diff.Analyze(raw)
	s.Outline = &outline
	guide := ReportURL != "" && cfg.Reports(len(prFiles)) // a large PR: a reading order and a report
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
	if cfgErr != nil || strings.TrimSpace(baseJSON) == "" {
		used = "the defaults"
	}
	if e.Forge == "gitlab" {
		word = "MR"
	}
	// in the walkthrough: a review that posts nothing, or has nothing to review, still says it
	cfgNote := configNote(raw, used, word, func() string { return p.File(sha, "review.json") }, func(h review.Settings) bool {
		return len(omitted) > 0 && covered(h.Ignored, h.Parts(s.State.Large)) > covered(cfg.Ignored, cfg.Parts(s.State.Large))
	})
	if strings.TrimSpace(d) == "" {
		log.Println(key, "nothing to review")
		desc = "Nothing to review"
		s.State = s.State.Update(review.Result{}, sha, prFiles, only == nil)
		s.State.Patches = reviewedPatches(s.State.Patches, patches, nil)
		s.Write("", footer(fmt.Sprintf("Reviewed up to `%s` · nothing to review%s", sha[:7], cfgNote)))
		return nil
	}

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

	var scripts []checks.Script
	for i, path := range cfg.CheckPaths() {
		if c := p.File(pr.Base.SHA, path); c != "" {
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
			if t := p.File(pr.Base.SHA, name); t != "" {
				ruled = append(ruled, [2]string{name, t})
				return t
			}
		}
		return ""
	}), 12_100)
	ruleSet := report.ReadRules(pr.Base.SHA, rules, ruled)
	rules += p.NestedRules(pr.Base.SHA, files)
	p.Skills(pr.Base.SHA, cfg.SkillPaths(), filepath.Join(sb.Dir, "skills"))

	started := time.Now()
	var tid, tk string
	var tickets ticket.Found
	var changes []review.Commit // the PR's commits with their files: the tickets' keys and stats
	var regs []checks.Registry
	var docs []review.Doc
	commits := forge.Redact(review.Messages(ctx, sb))
	cfg.Authors = review.Authors(ctx, sb)
	if pr.Head.Repo.ID == e.Repository.ID { // a fork's author could name any ticket and read it in the review, or fetch the internal packages
		changes = review.Changes(ctx, sb)
		var subjects []string
		for _, c := range changes {
			subjects = append(subjects, c.Subject)
		}
		tickets = ticket.Lookup(ctx, cfg.Tickets, pr.Title, pr.Head.Ref, pr.Body, strings.Join(subjects, "\n"))
		tid, tk = tickets.ID, tickets.Section
		regs, _ = checks.Registries(e.Owner()) // main checked them
		// what a doc says reaches the PR's comments: private repos only unless review.json opts in. Before Analyze:
		// docs reads the checkout as the merge base left it, its checks run the PR's code there.
		if picks := cfg.KnowledgeFor(prFiles); len(picks) > 0 && (e.Private() || cfg.KnowledgePublic) {
			docs = knowledge.Lookup(ctx, knowledge.Env{
				Key: key, Owner: e.Owner(), Repo: e.Repository.FullName, Diff: raw, Texts: []string{pr.Body, commits, tk},
				Sb: sb, Blob: p.Links().Blob, GitLab: e.Forge == "gitlab", Wiki: p.Wiki, Redact: forge.Redact,
			}, picks)
		}
	}
	sp.stage("analyze")
	r, stats, err := review.Analyze(ctx, review.Input{
		Agent: agent.Pi{}, Sandbox: sb, Title: forge.Redact(pr.Title), Body: forge.Redact(pr.Body), Commits: commits, Ticket: tk, Docs: docs, Parts: parts, Deleted: diff.Deleted(raw),
		Trusted: review.TrustedContext(rules, readLearnings(e.Owner(), e.Repo(), cfg.Learnings), readDeclined(e.Repo(), cfg.Learnings)), Checks: scripts, Registries: regs, Prior: prior, Addressed: addressed, Closed: closed, Settings: cfg,
		Guide: guide && only == nil, // an incremental review sees a few files: the last full one's reading order stays
	})
	if err == nil {
		err = ctx.Err() // a push or close stopped it: its findings went unverified, for a head that's gone
	}
	if err != nil {
		return err
	}
	sp.stage("post")
	sp.Findings, sp.Dropped = len(r.Comments), len(r.Dropped)
	if only != nil { // a push: minor findings only on what it changed, else every push finds new edge cases
		since, err := review.Since(ctx, sb, s.State.SHA, read)
		if err = cmp.Or(ctx.Err(), err); err != nil { // cancelled or git failed, not a force push: post and resolve nothing
			return err
		}
		if since != "" {
			n := len(r.Comments)
			if r.Comments = review.Fresh(r.Comments, diff.RightLines(since, true)); n > len(r.Comments) {
				sp.OffPush = n - len(r.Comments)
				log.Println(key, sp.OffPush, "minor findings and nits off the push dropped")
			}
		}
		for i := range r.Comments {
			r.Comments[i].Fold = cfg.FoldPush(r.Comments[i])
		}
	}
	for _, i := range r.Fixed {
		p.Resolve(open[i], sha)
	}
	post := r
	rm, vm := cfg.Models()
	// ponytail: a run is stamped with the configured models: after a fallback, or for a finding of a later review.json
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
		if all, rest := diff.Filter(raw, sb.Repo(), only, cfg.Ignored, cfg.Parts(true)); cfg.Asks() && len(all) > len(parts) {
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
		kind += " · ⚠️ review.json ignored: " + text.OneLine(cfgErr.Error(), 120)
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
	left := slices.Concat(omitted, r.Failed)
	slices.Sort(left)
	s.State.Unreviewed = slices.Compact(left)
	risk := forge.Risked(stillOpen(threads, open, r, post, seen, lines, posted), failing(r.Tests))
	s.State.Risk = &risk
	// a file with a piece left out isn't reviewed: the next push reviews it again
	s.State.Patches = reviewedPatches(s.State.Patches, patches, slices.DeleteFunc(diff.Paths(d), func(f string) bool {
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
		st := s.State
		d := report.Data{
			Repo: e.Repository.FullName, Number: pr.Number, Title: pr.Title, URL: pr.HTMLURL, SHA: pr.Head.SHA,
			Summary: st.Summary, Diagram: st.Diagram, Effort: st.Effort, Decisions: st.Decisions, Story: st.Story, Flow: st.Flow,
			Brief:       st.Brief,
			Walkthrough: st.Files, Commits: review.Commits(ctx, sb), Outline: outline, Findings: openFindings(threads, open, r),
			Diff: raw, Routine: r.Routine, Themes: cfg.SyntaxTheme,
			Others: others(p, e.Key(), raw), Behind: review.Behind(ctx, sb),
			Conflicts: pr.Mergeable != nil && !*pr.Mergeable, Forge: p.Links(),
			Bot: f.Bot(), Threads: threadIDs(threads, p.Posted()),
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
		report.Quote(ctx, sb, &d) // the lines that still name a dropped table: places the map or Drops brought
		d.Tickets, d.FollowUps, d.TicketErrs, d.TicketsCapped = tickets.Tickets, tickets.FollowUps, tickets.Failed, tickets.Capped
		d.Split = report.SplitTickets(tickets.Keys, changes, d.Flow)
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
		d.Terms = review.ReadTerms(ctx, review.TermsInput{
			Agent: agent.Pi{}, Sandbox: sb, Settings: cfg, Body: forge.Redact(pr.Body),
			Tickets: d.Tickets, Summary: st.Summary, Flow: st.Flow, Walk: st.Files, Findings: d.Findings, Decls: decls,
		})
		s.State.Secret = reportSecret(s.State.Secret)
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

// configNote is the walkthrough's note on a PR whose diff (raw) adds, changes or deletes review.json: the review read
// the base branch's (used: "`main`'s" or "the defaults"), so the change applies after the merge. The head's version
// (read only then) that doesn't load says why, before it's merged. wider: the head's settings would read more files.
func configNote(raw, used, word string, head func() string, wider func(review.Settings) bool) string {
	deleted := slices.Contains(diff.Deleted(raw), "review.json")
	if !deleted && !slices.Contains(diff.Paths(raw), "review.json") {
		return ""
	}
	note := fmt.Sprintf(" · ⚠️ review.json changes in this %s and applies after the merge; this review used %s", word, used)
	if deleted {
		return note
	}
	// a file in the diff with a +++ line has content: "" is a failed read
	// ponytail: a review.json the PR empties reads as unreadable too; rare, the File API would need an error to tell
	h := head()
	if h == "" {
		return note + "; the new one couldn't be read to check it"
	}
	switch h, err := review.LoadSettings(h); {
	case err != nil:
		note += "; the new one is broken: " + text.OneLine(err.Error(), 120)
	case wider(h):
		note += "; the new one would review more of its files"
	}
	return note
}

// greenPR is a PR whose failed statuses post as success, their description unchanged: review.json's allow_failure.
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
	s, err := forge.LoadSticky(p)
	if err != nil {
		return err
	}
	sha := e.PullRequest.Head.SHA
	cfg, _ := review.LoadSettings(p.File(e.PullRequest.Base.SHA, "review.json")) // broken: the defaults
	p = allowFailure(p, cfg)
	err = s.Post(fmt.Sprintf("⚠️ Review of `%s` not retried: the server stopped during each of its last %d tries, "+
		"maybe the PR's tests or checks ran out of memory. Comment `@%s review` to try again.", sha[:min(len(sha), 7)], tries, f.Bot()), "")
	p.Status(sha, "error", "Review failed: the server stopped during it") // logs its own failure, as every Status
	return err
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

// ReportURL is where the server serves reports (REPORT_URL); "" = no reports.
var ReportURL string

// ReviewAuthors is REVIEW_AUTHORS: the logins whose PRs get reviewed without asking on every repo; nil = everyone's.
var ReviewAuthors []string

// listed reports whether login is in authors, in any case. A nil list (unset) lists everyone, an empty one nobody.
func listed(authors []string, login string) bool {
	return authors == nil || slices.ContainsFunc(authors, func(a string) bool { return strings.EqualFold(a, login) })
}

// maxVersions is the reports a PR keeps, one per reviewed head: the newest.
const maxVersions = 10

// reportPath is a PR's folder in Reports: its forge's host, the repository's ID, the number. The ID survives a rename,
// and a repo recreated under the old name has another: the old one's close doesn't delete its reports. "id:" no repo
// name has. Its reports are in {secret}/ of it, as under /r/: a version is {sha}.html.gz, versions.json lists them
// newest first. An event without the ID has namePath's, not id:0 for all.
func reportPath(e *forge.Event) string {
	if e.Repository.ID == 0 {
		return namePath(e)
	}
	return fmt.Sprintf("%s/id:%d/%d", host(e), e.Repository.ID, e.PullRequest.Number)
}

// namePath is the PR's folder before reportPath took the repo's ID: by its name, whatever repo had it. Its links, in
// walkthroughs and shared, are served from there until the next report moves them (adopt) or the PR closes. Reports
// from before the secret, right in the folder, no longer resolve and go with the PR.
func namePath(e *forge.Event) string {
	return host(e) + "/" + e.Repository.FullName + "/" + strconv.Itoa(e.PullRequest.Number)
}

// host is the host of the PR's forge, from its page.
func host(e *forge.Event) string {
	h, _, _ := strings.Cut(strings.TrimPrefix(e.PullRequest.HTMLURL, "https://"), "/")
	return cmp.Or(h, "github.com")
}

// Secret is a report folder's secret, rand.Text's: 130 bits, URL-safe. Without it a report's URL is its PR's, which
// anyone guesses, and the app has no login: an exposed port or PR code on localhost read every report.
var Secret = regexp.MustCompile(`^[A-Z2-7]{26}$`)

// botBranch is the branch of a dependency bump, Renovate's or Dependabot's default prefix; botBody is the
// hidden comments Renovate puts in every description, whatever its branchPrefix.
var (
	botBranch = regexp.MustCompile(`^(renovate|dependabot)/`)
	botBody   = regexp.MustCompile(`<!--renovate-(debug|config-hash):`)
)

// reportSecret is the PR's secret: the one its walkthrough holds, a new one for its first report or one edited by hand.
func reportSecret(s string) string {
	if Secret.MatchString(s) {
		return s
	}
	return rand.Text()
}

// Hide is err's text without the report secret: the stores' errors name the key.
func Hide(err error, secret string) string { return strings.ReplaceAll(err.Error(), secret, "…") }

// ReportS3 holds the reports instead of DATA_DIR when set (REPORT_S3_URL).
var ReportS3 *store.S3

// Reports holds the reports.
func Reports() store.Store {
	if ReportS3 != nil {
		return ReportS3
	}
	return disk()
}

func disk() store.Disk { return store.Disk(filepath.Join(proc.DataDir, "reports")) }

// MoveReports moves the reports DATA_DIR still holds into ReportS3, after a switch to it.
// ponytail: one object at a time before the server listens; a worker pool if a big folder makes starts slow.
func MoveReports() error {
	if ReportS3 == nil {
		return nil
	}
	return disk().MoveTo(ReportS3)
}

// DeleteReports deletes a PR's reports: its code shouldn't outlive the PR. With S3, those a failed MoveReports
// left on disk too.
// ponytail: namePath's too, by name: a recreated repo's PR of the old number loses those it had before the ID, a PR
// closed without a report since (adopt) and renamed keeps them under the old name; drop namePath once those closed.
func DeleteReports(e *forge.Event) error {
	err := errors.Join(Reports().DeleteAll(reportPath(e)), Reports().DeleteAll(namePath(e)))
	if ReportS3 != nil {
		err = errors.Join(err, disk().DeleteAll(reportPath(e)), disk().DeleteAll(namePath(e)))
	}
	return err
}

// Versions is a PR's reports, newest first, by their folder (reportPath/secret); none when it has no list. Any other
// error is one: taken as none, the next report would drop the list.
func Versions(path string) ([]report.Version, error) {
	b, err := Reports().Get(path + "/versions.json")
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var vs []report.Version
	return vs, json.Unmarshal(b, &vs)
}

// namedDir is where the PR's reports from before the repo's ID are: the folder link names, the walkthrough's under a
// name the repo had then, or under its name now. The link is read past its /r/{host}/, not REPORT_URL: that may have
// changed since. "" for an event without the ID: its reports are there already. A link edited to another PR's folder
// moves nothing without that PR's secret, which is its reports' key anyway.
func namedDir(e *forge.Event, secret, link string) string {
	if e.Repository.ID == 0 {
		return ""
	}
	_, p, ok := strings.Cut(link, "/r/"+host(e)+"/")
	p = host(e) + "/" + p
	if !ok || !fs.ValidPath(p) || strings.Contains(p, "/id:") || !strings.HasSuffix(p, fmt.Sprintf("/%d/%s", e.PullRequest.Number, secret)) {
		return namePath(e) + "/" + secret
	}
	return p
}

// adopt moves the reports in old, from before the repo's ID, into dir, newest first with dir's, and leaves a moved
// file: /r/ redirects old's links there (Moved). A close finds them under the ID, whatever the repo was called then.
// old's versions.json goes last: until it did, the next report retries what is left.
func adopt(old, dir string) error {
	if old == "" {
		return nil
	}
	s := Reports()
	olds, err := Versions(old)
	if err != nil || len(olds) == 0 {
		return err
	}
	vs, err := Versions(dir)
	if err != nil {
		return err
	}
	for _, v := range olds {
		if slices.ContainsFunc(vs, func(n report.Version) bool { return n.SHA == v.SHA }) {
			continue
		}
		// page: none when moved before a retry and dropped since past maxVersions
		page := false
		for _, name := range []string{v.SHA + ".html.gz", v.SHA + ".html"} { // .html: from before .html.gz
			b, err := s.Get(old + "/" + name)
			if errors.Is(err, fs.ErrNotExist) {
				continue
			}
			if err == nil {
				err = s.Put(dir+"/"+name, b)
			}
			if err != nil {
				return err
			}
			page = true
		}
		if page {
			vs = append(vs, v)
		}
	}
	slices.SortStableFunc(vs, func(a, b report.Version) int { return b.At.Compare(a.At) }) // writeReport keeps maxVersions
	b, err := json.Marshal(vs)
	if err == nil {
		err = s.Put(dir+"/versions.json", b)
	}
	if err == nil { // before old's pages go: its links never 404
		err = s.Put(old+"/moved", []byte(dir))
	}
	if err != nil { // old's pages stay: the next report copies them again
		return err
	}
	for _, v := range olds {
		err = errors.Join(err, deletePage(s, old, v.SHA))
	}
	if err != nil {
		return err
	}
	return s.Delete(old + "/versions.json")
}

// deletePage deletes the version sha's page in dir, an .html.gz or one from before.
func deletePage(s store.Store, dir, sha string) error {
	var err error
	for _, name := range []string{sha + ".html.gz", sha + ".html"} {
		if e := s.Delete(dir + "/" + name); !errors.Is(e, fs.ErrNotExist) {
			err = errors.Join(err, e)
		}
	}
	return err
}

// Moved is the folder the reports in dir moved to (adopt), "" when they didn't.
func Moved(dir string) string {
	b, err := Reports().Get(dir + "/moved")
	if err != nil {
		return ""
	}
	return string(b)
}

// writeReport renders the PR's report into its secret's folder as the version of its head, and returns its URL and
// that version; "" when that fails, the review stands without it. d.Routine is this review's: an
// incremental one has none, and the last full one's line numbers may be stale.
// link is the walkthrough's last one: reports it names from before the repo's ID move here first (adopt). Until they
// did, it stays the link.
// ponytail: two reviews of a PR finishing at once can drop one's entry from versions.json; a lock per PR if it shows.
func writeReport(e *forge.Event, secret, link string, d report.Data) (string, report.Version) {
	dir, s := reportPath(e)+"/"+secret, Reports()
	if err := adopt(namedDir(e, secret, link), dir); err != nil { // the next report retries; till then link serves
		log.Println(e.Key(), "report:", Hide(err, secret))
		return link, report.Version{}
	}
	vs, err := Versions(dir)
	if err != nil {
		log.Println(e.Key(), "report:", Hide(err, secret))
		return "", report.Version{}
	}
	vs = slices.DeleteFunc(vs, func(v report.Version) bool { return v.SHA == d.SHA })
	b, now, err := report.Render(d)
	now.At = time.Now()
	vs = slices.Insert(vs, 0, now)
	keep := vs[:min(len(vs), maxVersions)]
	if err == nil { // compressed once at its best: /r/ sends it as it is
		var z bytes.Buffer
		zw, _ := gzip.NewWriterLevel(&z, gzip.BestCompression)
		_, _ = zw.Write(b)
		if err = zw.Close(); err == nil {
			err = s.Put(dir+"/"+d.SHA+".html.gz", z.Bytes())
		}
	}
	if err == nil { // after the page: a listed version always has one
		b, err = json.Marshal(keep)
	}
	if err == nil {
		err = s.Put(dir+"/versions.json", b)
	}
	if err != nil { // no page: the commit status keeps the review's own
		log.Println(e.Key(), "report:", Hide(err, secret))
		return "", report.Version{}
	}
	for _, v := range vs[len(keep):] {
		_ = deletePage(s, dir, v.SHA)
	}
	return ReportURL + "/r/" + dir, now
}

// maxClash is the PRs others fetches the diff of, those sharing the most files first.
const maxClash = 8

// others is the open PRs that change files this one does, the most shared first; for the first maxClash also where
// both change the same lines. nil when the forge fails: the report goes without.
// ponytail: a PR's first 100 files only; past that a shared file can go unseen.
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

// reviewedPatches is the patch IDs to remember: now's for the files reviewed, the last reviewed one for a file left out
// (too large, a failed part, nothing reviewable), so the next push reviews it unless it is still unchanged.
func reviewedPatches(last, now map[string]string, reviewed []string) map[string]string {
	ids := map[string]string{}
	for f, id := range last {
		if _, ok := now[f]; ok {
			ids[f] = id
		}
	}
	for _, f := range reviewed {
		ids[f] = now[f]
	}
	return ids
}
