package review

import (
	"cmp"
	"diffharbor/internal/agent"
	"diffharbor/internal/diff"
	"diffharbor/internal/text"
	"encoding/json"
	"fmt"
	"maps"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"
)

// Settings is a repo's review.yaml or review.json at the root (ReadSettings), from the base branch. Unknown keys are
// ignored, so "_comment" works; a route's are not.
type Settings struct {
	// Globs (globRe) of files not to review; a plain path takes its subtree, "!glob" takes paths back in.
	Ignore []string `json:"ignore"`
	pkgSettings
	// Overrides for parts of a monorepo, by path glob; the longest matching pattern wins.
	Packages map[string]pkgSettings `json:"packages"`
	// Models as provider/id[:level], unless the server pins them with REVIEW_MODEL / VERIFY_MODEL. Keys stay in
	// the server's env: a model whose provider has no key there fails the review.
	ReviewModel string `json:"review_model"`
	VerifyModel string `json:"verify_model"`
	// true: reviews switch to another provider's model when the review model's provider wrote the commits; unset =
	// MODEL_INVERSION, off by default. A pinned review_model never switches.
	ModelInversion *bool `json:"model_inversion"`
	// A diff past diff.Max reviews in parts of up to diff.Max, one review and verify pass each, at most MaxParts.
	// "all" (default): always in parts; "ask": code first up to diff.Max, the walkthrough offers a box to tick for
	// all parts; "off": never.
	LargePR  string   `json:"large_pr"`
	MaxParts MaxParts `json:"max_parts"` // default 4, at most 8, or "auto"
	// The finders per part, each with tools and then its second look, their findings verified together. Unset: one,
	// the review model's. At most 3; the first is the review model's and always runs.
	Passes []Pass `json:"passes"`
	// Other models and passes for some PRs, by path or by a CEL condition: the first that holds (Routed).
	Routes []Route `json:"routes"`
	// The HTML report to read a PR with (reading order, commits, tests), when the server has REPORT_URL.
	// "auto" (default): from ReportFiles changed files; "always"; "off".
	Report string `json:"report"`
	// From these changed lines or files of the reviewed diff, the guide asks whether the PR should be several; unset: never.
	SuggestSplit SplitAt `json:"suggest_split"`
	// The report's code colors: Shiki theme names (shiki.style/themes), by the reader's light or dark mode.
	// Default tokyo-night-day and tokyo-night.
	SyntaxTheme SyntaxTheme `json:"syntax_theme"`
	// The repo's review files, from the root. Set, a path replaces the default.
	Rules  Files    `json:"rules"`  // rules in prose, a path or several; default .review/rules.md, else AGENTS.md or CLAUDE.md
	Skills string   `json:"skills"` // dir of review skills, default .review/skills
	Checks []string `json:"checks"` // scripts run after the built-in checks, default .review/checks.sh
	// The tracker's projects whose tickets a PR may name ("WID"); unset = any, [] = none, the repo's own issues
	// included. Never for a PR from a fork, but for issues.
	Tickets []string `json:"tickets"`
	// What is real but out of a PR's scope: unset, the walkthrough lists it and opens an issue for it when asked;
	// "text": it writes the issue to copy instead, nothing is created; "off": not reported.
	FollowUps string `json:"follow_ups"`
	// The template such an issue follows, a path from the root; unset: the repo's issue templates, else our own.
	IssueTemplate string `json:"issue_template"`
	// Reference docs for the review, by glob of changed files: "name" or "name:ref" of a docs adapter (see the docs). Names
	// only, never URLs or tokens. Unset: off. Only for PRs from the repo itself, and for a private repo unless
	// KnowledgePublic: what a doc says reaches the model, and so the PR's comments.
	Knowledge       map[string][]string `json:"knowledge"`
	KnowledgePublic bool                `json:"knowledge_public"`
	// true: the checks' installs run lifecycle scripts (postinstall, native builds); default off, a dependency's
	// script would run as the repo's user next to the PR's code.
	InstallScripts bool `json:"install_scripts"`
	// Base branches besides the default branch whose PRs get reviewed without asking, as globs ("release/*").
	BaseBranches []string `json:"base_branches"`
	// Draft PRs: "manual" (default) reviewed when asked; "opt_in" once asked, every push too, like any PR;
	// "off" never.
	Drafts string `json:"drafts"`
	// Logins whose PRs get reviewed without asking; anyone else's is skipped, green. Unset (nil): everyone's; []: nobody's.
	ReviewAuthors []string `json:"authors"`
	// How GitLab gets the findings: "review" as one review, one email; "discussions" an email each. Unset: the
	// server's GITLAB_FINDINGS.
	GitLabFindings string `json:"gitlab_findings"`
	// Unset or true: where the diffharbor status would fail (a failed review, a conflict, failing tests) it posts
	// success, its description unchanged, so it never fails a pipeline; false: it fails.
	AllowFailure *bool `json:"allow_failure"`
	// What reviews and chats of this repo follow of the learnings.
	Learnings Learnings `json:"learnings"`

	ignoreRe, keepRe *regexp.Regexp // ignore's globs, its "!" ones
	Override         string         `json:"-"` // this review's profile (the PR's), over the top's and the packages'
	Authors          []string       `json:"-"` // Authors(): the provider of each commit an AI wrote
	CITests          string         // checks.CITests: the CI file running the tests; unless "tests" says otherwise, the review doesn't
	pkgs             []pkgRule      // longest pattern first
	know             []knowRule     // Knowledge's globs, in order
	routed           routed         // what Routed chose
}

// SyntaxTheme is a Shiki theme for each color mode.
type SyntaxTheme struct {
	Light string `json:"light"`
	Dark  string `json:"dark"`
}

// AllowsFailure reports whether a failed or blocked review posts its status as success: allow_failure, unset true.
func (cfg Settings) AllowsFailure() bool { return cfg.AllowFailure == nil || *cfg.AllowFailure }

// Learnings is review.yaml's learnings, applied when they are read: a lower max hides the oldest, it deletes nothing.
type Learnings struct {
	Max        *int  `json:"max"`          // the newest of the repo's and of the owner's each; unset 30, 0 = none, at most MaxLearnings
	MaxAgeDays int   `json:"max_age_days"` // older ones are left out; 0 = any age, an undated one never ages
	Outcomes   *bool `json:"outcomes"`     // a finding the maintainers declined is kept as a declined finding; unset true, false = counted only
}

// Learns reports whether declined findings are saved by themselves.
func (l Learnings) Learns() bool { return l.Outcomes == nil || *l.Outcomes }

// MaxLearnings is the most learnings kept per repo and per owner, and review.yaml's highest max.
const MaxLearnings = 100

// Limit returns how many of the newest learnings of each file a review follows.
func (l Learnings) Limit() int {
	if l.Max == nil {
		return 30
	}
	return *l.Max
}

// SplitAt is review.yaml's suggest_split: either count reached asks; 0 asks by the other only.
type SplitAt struct {
	Lines int      `json:"lines"`
	Files int      `json:"files"`
	Count []string `json:"count"` // the classes (diff.Classes) counted; unset: code, [] = only skip's "!" globs
	Skip  []string `json:"skip"`  // globs not counted; "!glob" counts a path whatever its class, in any order

	skipRe, keepRe *regexp.Regexp
}

// Counts reports whether path's changes count toward suggest_split.
func (s SplitAt) Counts(path string) bool {
	if s.keepRe != nil && s.keepRe.MatchString(path) {
		return true
	}
	count := s.Count
	if count == nil {
		count = []string{"code"}
	}
	return slices.Contains(count, diff.Class(path)) && (s.skipRe == nil || !s.skipRe.MatchString(path))
}

// Pass is a finder of review.yaml's passes.
type Pass struct {
	// provider/id[:level]; unset: agent.SecondFor the review model. A server's REVIEW_MODEL pins it like review_model.
	Model    string `json:"model"`
	Again    *bool  `json:"again"`     // false: no second look
	MinLines int    `json:"min_lines"` // runs on a PR with at least this many changed lines in the files it reviews
	MaxLines int    `json:"max_lines"` // and at most this many; 0 = any
	// Globs of changed files the pass runs for whatever the PR's size ("**/auth/**", "migrations/**"); alone: only for those.
	Paths []string `json:"paths"`
	Focus string   `json:"focus"` // what the pass looks for first, one of Focuses; unset: everything, like the first
	When  string   `json:"when"`  // a CEL condition on Facts ("risky"), and its other gates still hold

	pathRe *regexp.Regexp
	same   bool // a route's "passes": 3: on the review model
}

// Focuses are a further pass's focus: the checklist its prompt gets. The first pass reviews everything.
var Focuses = map[string]string{
	"security": "who may call each new or changed entry point, input that reaches a query, a command, a path or a template, secrets in logs and responses, checks that pass when a setting is empty, sizes and counts a caller controls",
	"data":     "races and what each lock guards, resources, transactions and waiters released on every path including errors and cancellation, state left half-written, overflow and bounds, order of events",
	"contracts": "what callers, clients, stored data and the docs rely on: changed signatures and response shapes, paging and ordering, defaults, migrations against the code that reads them, " +
		"docs and specs the change makes wrong",
	"design": "the design findings of the system prompt: an existing helper reimplemented, special cases bolted onto a shared flow, a structure that departs from how this codebase solves the same problem",
}

// Files is one path or several in review.yaml.
type Files []string

func (f *Files) UnmarshalJSON(b []byte) error {
	var s string
	if json.Unmarshal(b, &s) == nil {
		if *f = nil; s != "" {
			*f = Files{s}
		}
		return nil
	}
	return json.Unmarshal(b, (*[]string)(f))
}

type pkgSettings struct {
	MinSeverity string `json:"min_severity"` // minor|major|critical: post nothing below it
	Tests       *bool  `json:"tests"`        // false: don't run the tests of changed packages; unset = inherit, at the top run unless CI does
	// What goes inline and what folds into the review's summary: "quiet" folds minor ones and nits, "chill" (default)
	// nits, "assertive" none. min_severity drops what is below it first, "minor" the nits.
	Profile string `json:"profile"`
	// Where design findings go, whatever the profile: "inline", "summary" (folded), "off" (none). Unset: like any
	// minor finding, by the profile.
	Design string `json:"design"`
}

type knowRule struct {
	re    *regexp.Regexp
	picks []string
}

// knowEntry is a Knowledge entry: an adapter's name, and after a colon a ref for it (no URL).
var knowEntry = regexp.MustCompile(`^[a-z][a-z0-9-]{0,30}(:\S{1,200})?$`)

// KnowledgeFor returns the Knowledge entries of the globs the files match, sorted, each once.
func (cfg Settings) KnowledgeFor(files []string) []string {
	var out []string
	for _, r := range cfg.know {
		if slices.ContainsFunc(files, r.re.MatchString) {
			out = append(out, r.picks...)
		}
	}
	slices.Sort(out)
	return slices.Compact(out)
}

type pkgRule struct {
	re *regexp.Regexp
	s  pkgSettings
}

var (
	modelRe = regexp.MustCompile(`^\w[\w.-]*/[\w.:/@-]+$`)
	themeRe = regexp.MustCompile(`^[a-z0-9-]{1,40}$`)
)

// Profiles are the values of review.yaml's profile, least inline first.
var Profiles = []string{"quiet", "chill", "assertive"}

// Severities are a finding's, lightest first: the order is their rank.
var Severities = []string{"nit", "minor", "major", "critical"}

// Rank is sev's weight by Severities, 0 for none or one it doesn't know.
func Rank(sev string) int { return slices.Index(Severities, sev) + 1 }

// Blocks reports whether a finding of sev blocks the merge: a critical or major one.
func Blocks(sev string) bool { return Rank(sev) >= Rank("major") }

// bySeverity orders findings most severe first.
func bySeverity(a, b Comment) int { return Rank(b.Severity) - Rank(a.Severity) }

// Models returns the review and verify model: the server's env, else review.yaml, else agent.Matrix, inverted to
// another lab's when no lab wrote more of the PR's AI-written commits than the review model's. An empty verify model means the review model verifies.
func (cfg Settings) Models() (review, verify string) {
	if review = cfg.routed.review; review != "" {
		return review, cmp.Or(cfg.routed.verify, agent.VerifyModel, cfg.VerifyModel, agent.VerifyFor(review))
	}
	if cfg.routed.verify != "" {
		review, _ = cfg.unrouted().Models()
		return review, cfg.routed.verify
	}
	review = cmp.Or(agent.Model, cfg.ReviewModel, agent.Default())
	if r, v, _ := cfg.inverted(review); r != "" {
		return r, cmp.Or(cfg.VerifyModel, v) // the env's models are the operator's default: they yield
	}
	return review, cmp.Or(agent.VerifyModel, cfg.VerifyModel, agent.VerifyFor(review))
}

// inverted is agent.Invert where model_inversion, else MODEL_INVERSION, turns it on, unless review.yaml pins the
// review model.
func (cfg Settings) inverted(review string) (rm, vm, by string) {
	on := agent.Inversion == "on" || strings.Contains(agent.Inversion, "/")
	if cfg.ModelInversion != nil {
		on = *cfg.ModelInversion
	}
	if cfg.ReviewModel != "" || cfg.routed.review != "" || !on {
		return "", "", ""
	}
	return agent.Invert(review, cfg.Authors)
}

// Inversion says why Models picked another provider's model ("" = it didn't).
func (cfg Settings) Inversion() string {
	if r, _, by := cfg.inverted(cmp.Or(agent.Model, cfg.ReviewModel, agent.Default())); r != "" {
		return "commits by " + by
	}
	return ""
}

// Finders returns the passes a PR gets by what f says of it, with their models. An error is a ConditionError.
func (cfg Settings) Finders(f Facts) ([]Pass, error) {
	review, _ := cfg.Models()
	ps := cfg.Passes
	if len(ps) == 0 {
		ps = []Pass{{}}
	}
	var out []Pass
	for k, p := range ps {
		switch {
		case k == 0 || p.same:
			p.Model = review
		case p.Model == "" || agent.Model != "" && !cfg.routed.passes: // Routed checked a route's
			p.Model = agent.SecondFor(review)
		}
		runs := f.Lines >= p.MinLines && (p.MaxLines == 0 || f.Lines <= p.MaxLines)
		if p.pathRe != nil && (p.MinLines == 0 && p.MaxLines == 0 || !runs) { // paths alone decide, or widen a size gate
			runs = f.touches(p.pathRe)
		}
		if runs && p.When != "" {
			var err error
			if runs, err = holds(p.When, f); err != nil {
				return nil, &ConditionError{fmt.Sprintf("passes %d", k+1), err}
			}
		}
		if runs {
			out = append(out, p)
		}
	}
	return out, nil
}

// Parts returns the parts a review may split into; confirmed: someone asked for all of them (the box, `review all`).
func (cfg Settings) Parts(confirmed bool) int {
	if cfg.LargePR == "" || cfg.LargePR == "all" || confirmed && cfg.LargePR == "ask" {
		if cfg.MaxParts == MaxPartsAuto {
			return AutoParts
		}
		return int(cmp.Or(cfg.MaxParts, 4))
	}
	return 1
}

// MaxParts is max_parts: 1 to 8, or "auto" (MaxPartsAuto).
type MaxParts int

// MaxPartsAuto is "auto": as many parts as the diff needs, up to AutoParts.
const MaxPartsAuto MaxParts = -1

// AutoParts is the parts of "auto": 1.9 MB of diff to review, after generated files and ignore.
// A ceiling so a job fits the server's jobDeadline; files past it are left out as with a number. Raise
// both together if a PR ever needs more.
const AutoParts = 32

// UnmarshalJSON takes 1 to 8 or "auto"; 0 and null keep the default, as before "auto".
func (m *MaxParts) UnmarshalJSON(b []byte) error {
	var s string
	if json.Unmarshal(b, &s) == nil && s == "auto" {
		*m = MaxPartsAuto
		return nil
	}
	var n *int
	if err := json.Unmarshal(b, &n); err != nil || n != nil && (*n < 0 || *n > 8) {
		return fmt.Errorf("max_parts %s: want 1 to 8 or \"auto\"", b)
	}
	if n != nil {
		*m = MaxParts(*n)
	}
	return nil
}

// SuggestsSplit reports whether a PR with diff d is asked whether it should be several: its changed lines or files
// that Counts.
func (cfg Settings) SuggestsSplit(d string) bool {
	s := cfg.SuggestSplit
	lines, files := 0, map[string]bool{}
	diff.EachFile(d, func(p, f string) {
		if s.Counts(p) {
			lines += diff.Changed(f)
			files[p] = true // Filter's pieces of one file count once
		}
	})
	return s.Lines > 0 && lines >= s.Lines || s.Files > 0 && len(files) >= s.Files
}

// ReportFiles is the changed files from which a PR gets a report unless review.yaml says otherwise.
const ReportFiles = 10

// Reports reports whether a PR with files changed files gets a report.
func (cfg Settings) Reports(files int) bool {
	return cfg.Report == "always" || cfg.Report != "off" && files >= ReportFiles
}

// Reviews reports whether a PR into base gets reviewed without asking: into the default branch (unknown: any)
// or one of BaseBranches.
func (cfg Settings) Reviews(base, defaultBranch string) bool {
	return defaultBranch == "" || base == defaultBranch || slices.ContainsFunc(cfg.BaseBranches, func(g string) bool {
		ok, _ := path.Match(g, base)
		return ok
	})
}

// ReviewsDraft reports whether a draft PR gets reviewed: asked for now (manual), or on a push once asked before.
func (cfg Settings) ReviewsDraft(manual, asked bool) bool {
	return cfg.Drafts != "off" && (manual || asked && cfg.Drafts == "opt_in")
}

// Asks reports whether a review cut short offers the box for all parts.
func (cfg Settings) Asks() bool { return cfg.LargePR == "ask" }

// globRe matches a path any of globs matches, or a path under it. The syntax is doublestar's
// (github.com/bmatcuk/doublestar), translated to a regexp, so linear: * and ? within a segment, ** as a whole
// segment any depth (else as *), [abc], [a-z], [!abc], {a,b} nested, \ escapes the next byte.
func globRe(globs ...string) (*regexp.Regexp, error) {
	var res []string
	for _, g := range globs {
		var b strings.Builder
		lit := func(c byte) {
			if strings.IndexByte(`\.+*?()|[]{}^$-`, c) >= 0 {
				b.WriteByte('\\')
			}
			b.WriteByte(c)
		}
		depth, class := 0, false
		for i := 0; i < len(g); i++ {
			c := g[i]
			seg := i == 0 || g[i-1] == '/'
			switch {
			case c == '\\' && i+1 < len(g):
				i++
				lit(g[i])
			case class && c == ']':
				b.WriteByte(']')
				class = false
			case class && c == '-':
				b.WriteByte('-')
			case class:
				lit(c)
			case c == '[':
				b.WriteByte('[')
				class = true
				if i+1 < len(g) && (g[i+1] == '!' || g[i+1] == '^') {
					b.WriteString("^/")
					i++
				}
			case seg && strings.HasPrefix(g[i:], "**/"):
				b.WriteString("(.*/)?")
				i += 2
			case seg && g[i:] == "**":
				b.WriteString(".*")
				i++
			case c == '*':
				b.WriteString("[^/]*")
			case c == '?':
				b.WriteString("[^/]")
			case c == '{':
				b.WriteString("(?:")
				depth++
			case c == '}': // a stray one fails to compile below
				b.WriteString(")")
				depth--
			case c == ',' && depth > 0:
				b.WriteString("|")
			default:
				lit(c)
			}
		}
		if _, err := regexp.Compile(b.String()); err != nil {
			return nil, fmt.Errorf("glob %q: want closed [] and {}, ranges low-high", g)
		}
		res = append(res, b.String())
	}
	return regexp.Compile(`(?s)^(` + strings.Join(res, "|") + `)(/.*)?$`)
}

// globsRe compiles globs (globRe) apart from its "!glob" ones; none of a kind is nil.
func globsRe(globs []string) (in, out *regexp.Regexp, err error) {
	var plain, not []string
	for _, g := range globs {
		if k, ok := strings.CutPrefix(g, "!"); ok {
			not = append(not, k)
		} else {
			plain = append(plain, g)
		}
	}
	if len(plain) > 0 {
		if in, err = globRe(plain...); err != nil {
			return nil, nil, err
		}
	}
	if len(not) > 0 {
		if out, err = globRe(not...); err != nil {
			return nil, nil, err
		}
	}
	return in, out, nil
}

// LoadSettings parses s ("" = defaults). A broken file reviews with the defaults, the error says why.
func LoadSettings(s string) (Settings, error) {
	var cfg Settings
	if strings.TrimSpace(s) == "" {
		return cfg, nil
	}
	if err := json.Unmarshal([]byte(s), &cfg); err != nil {
		return Settings{}, err
	}
	if len(cfg.Rules) > 8 {
		return Settings{}, fmt.Errorf("rules: %d files, want at most 8", len(cfg.Rules))
	}
	for i, p := range slices.Concat([]string{cfg.Skills, cfg.IssueTemplate}, cfg.Rules, cfg.Checks) {
		// Paths go into API URLs and the checkout: in the repo, no query. Only skills and issue_template may be unset.
		if (p != "" || i > 1) && (!filepath.IsLocal(p) || strings.ContainsAny(p, "?#\\")) {
			return Settings{}, fmt.Errorf("path %q: want one inside the repo, from its root", p)
		}
	}
	pm, err := checkPasses(cfg.Passes)
	if err != nil {
		return Settings{}, err
	}
	rm, err := checkRoutes(cfg.Routes)
	if err != nil {
		return Settings{}, err
	}
	models := slices.Concat([]string{cfg.ReviewModel, cfg.VerifyModel}, pm, rm)
	for _, m := range models {
		if m != "" && !modelRe.MatchString(m) { // goes to pi's argv: no flag
			return Settings{}, fmt.Errorf("model %q: want provider/id[:level]", m)
		}
	}
	if !slices.Contains([]string{"", "ask", "all", "off"}, cfg.LargePR) {
		return Settings{}, fmt.Errorf("large_pr %q: want ask, all or off", cfg.LargePR)
	}
	if !slices.Contains([]string{"", "auto", "always", "off"}, cfg.Report) {
		return Settings{}, fmt.Errorf("report %q: want auto, always or off", cfg.Report)
	}
	for _, t := range []string{cfg.SyntaxTheme.Light, cfg.SyntaxTheme.Dark} {
		if t != "" && !themeRe.MatchString(t) { // goes into the page's script
			return Settings{}, fmt.Errorf("syntax_theme %q: want a Shiki theme name", t)
		}
	}
	for _, g := range cfg.BaseBranches {
		if _, err := path.Match(g, ""); err != nil {
			return Settings{}, fmt.Errorf("base_branches %q: %w", g, err)
		}
	}
	if !slices.Contains([]string{"", "manual", "opt_in", "off"}, cfg.Drafts) {
		return Settings{}, fmt.Errorf("drafts %q: want manual, opt_in or off", cfg.Drafts)
	}
	if !slices.Contains([]string{"", "text", "off"}, cfg.FollowUps) {
		return Settings{}, fmt.Errorf("follow_ups %q: want text or off", cfg.FollowUps)
	}
	if f := cfg.GitLabFindings; f != "" && f != "review" && f != "discussions" {
		return Settings{}, fmt.Errorf("gitlab_findings %q: want review or discussions", f)
	}
	if l := cfg.Learnings; l.Limit() < 0 || l.Limit() > MaxLearnings || l.MaxAgeDays < 0 {
		return Settings{}, fmt.Errorf("learnings: max %d, max_age_days %d: want max 0 to %d, max_age_days 0 (any) or more", l.Limit(), l.MaxAgeDays, MaxLearnings)
	}
	if s := cfg.SuggestSplit; s.Lines < 0 || s.Files < 0 {
		return Settings{}, fmt.Errorf("suggest_split: lines %d, files %d: want 0 (off) or more", s.Lines, s.Files)
	}
	for _, c := range cfg.SuggestSplit.Count {
		if !slices.Contains(diff.Classes, c) {
			return Settings{}, fmt.Errorf("suggest_split: count %q: want %s", c, strings.Join(diff.Classes, ", "))
		}
	}
	if err := cfg.pkgSettings.check(); err != nil {
		return Settings{}, err
	}
	if cfg.ignoreRe, cfg.keepRe, err = globsRe(cfg.Ignore); err != nil {
		return Settings{}, fmt.Errorf("ignore: %w", err)
	}
	sp := &cfg.SuggestSplit
	if sp.skipRe, sp.keepRe, err = globsRe(sp.Skip); err != nil {
		return Settings{}, fmt.Errorf("suggest_split: skip: %w", err)
	}
	for _, g := range slices.Sorted(maps.Keys(cfg.Knowledge)) {
		re, err := globRe(g)
		if err != nil {
			return Settings{}, fmt.Errorf("knowledge: %w", err)
		}
		for _, e := range cfg.Knowledge[g] {
			if !knowEntry.MatchString(e) || strings.Contains(e, "://") {
				return Settings{}, fmt.Errorf("knowledge %q: %q: want an adapter's name, or name:ref (no URL)", g, e)
			}
		}
		cfg.know = append(cfg.know, knowRule{re, cfg.Knowledge[g]})
	}
	for _, p := range slices.SortedFunc(maps.Keys(cfg.Packages), func(a, b string) int { return cmp.Compare(len(b), len(a)) }) {
		ps := cfg.Packages[p]
		if err := ps.check(); err != nil {
			return Settings{}, fmt.Errorf("packages %q: %w", p, err)
		}
		re, err := globRe(strings.TrimSuffix(p, "/"))
		if err != nil {
			return Settings{}, fmt.Errorf("packages: %w", err)
		}
		cfg.pkgs = append(cfg.pkgs, pkgRule{re, ps})
	}
	return cfg, nil
}

// checkPasses validates a passes list and compiles its globs; it returns the models the list names.
func checkPasses(ps []Pass) (models []string, err error) {
	if len(ps) > 3 {
		return nil, fmt.Errorf("passes: %d, want at most 3", len(ps))
	}
	for k, p := range ps {
		if k == 0 && (p.Model != "" || p.MinLines != 0 || p.MaxLines != 0 || p.Paths != nil || p.Focus != "" || p.When != "") {
			return nil, fmt.Errorf("passes: the first is review_model's and always runs, it takes again only")
		}
		if p.MinLines < 0 || p.MaxLines < 0 || p.MaxLines > 0 && p.MaxLines < p.MinLines {
			return nil, fmt.Errorf("passes %d: min_lines %d, max_lines %d: want 0 <= min_lines <= max_lines, max_lines 0 = any", k+1, p.MinLines, p.MaxLines)
		}
		if p.When != "" {
			if err := checkWhen(p.When); err != nil {
				return nil, fmt.Errorf("passes %d: when: %w", k+1, err)
			}
		}
		if _, ok := Focuses[p.Focus]; p.Focus != "" && !ok {
			return nil, fmt.Errorf("passes %d: focus %q: want one of %s", k+1, p.Focus, strings.Join(slices.Sorted(maps.Keys(Focuses)), ", "))
		}
		if p.Paths != nil {
			if len(p.Paths) == 0 {
				return nil, fmt.Errorf("passes %d: paths: want at least one glob", k+1)
			}
			if ps[k].pathRe, err = globRe(p.Paths...); err != nil {
				return nil, fmt.Errorf("passes %d: paths: %w", k+1, err)
			}
		}
		models = append(models, p.Model)
	}
	return models, nil
}

// check validates the keys a package may override.
func (s pkgSettings) check() error {
	if s.MinSeverity != "" && Rank(s.MinSeverity) < Rank("minor") {
		return fmt.Errorf("min_severity %q: want minor, major or critical", s.MinSeverity)
	}
	if s.Profile != "" && !slices.Contains(Profiles, s.Profile) {
		return fmt.Errorf("profile %q: want one of %s", s.Profile, strings.Join(Profiles, ", "))
	}
	if s.Design != "" && !slices.Contains([]string{"inline", "summary", "off"}, s.Design) {
		return fmt.Errorf("design %q: want inline, summary or off", s.Design)
	}
	return nil
}

// RulePaths returns the rules files: all that exist hold.
func (cfg Settings) RulePaths() []string {
	if len(cfg.Rules) > 0 {
		return cfg.Rules
	}
	return []string{".review/rules.md"}
}

// shares cuts the texts to budget runes together, joined by blank lines, so a long one can't push the others out: the shortest first, each
// to an equal share of what is left, so what a short one leaves goes to the longer ones.
func shares(rs []string, budget int) {
	order := make([]int, len(rs))
	for i := range order {
		order[i] = i
	}
	slices.SortStableFunc(order, func(a, b int) int { return len(rs[a]) - len(rs[b]) })
	budget -= 2 * (len(rs) - 1) // the blank lines that join them
	for k, i := range order {
		rs[i] = text.Truncate(rs[i], budget/(len(order)-k))
		budget -= utf8.RuneCountInString(rs[i])
	}
}

// ReadRules reads the rules with read (the first of names that exists, "" if none): the rules files, several each
// under its path, then the root's AGENTS.md or CLAUDE.md too. A rules file says what to report, the root's
// conventions still hold. Only both are cut, each on its own, so long rules can't push the conventions out.
func (cfg Settings) ReadRules(read func(names ...string) string) string {
	var rs []string
	for _, p := range cfg.RulePaths() {
		r := read(p)
		if r == "" {
			continue
		}
		if len(cfg.Rules) > 1 {
			r = "## " + p + "\n\n" + r
		}
		rs = append(rs, r)
	}
	if len(rs) > 1 && len(strings.Join(rs, "\n\n")) > 8000 { // also without conventions: the prompt's later cut would take the last files
		shares(rs, 8000)
	}
	rules, conv := strings.Join(rs, "\n\n"), read("AGENTS.md", "CLAUDE.md")
	if rules == "" || conv == "" || rules == conv {
		return cmp.Or(rules, conv)
	}
	return text.Truncate(rules, 8000) + "\n\n## Conventions (the repo root's AGENTS.md or CLAUDE.md)\n\n" + text.Truncate(conv, 4000)
}

// SkillPaths returns the candidates for the skills dir, the first that exists holds.
func (cfg Settings) SkillPaths() []string {
	if cfg.Skills != "" {
		return []string{cfg.Skills}
	}
	return []string{".review/skills"}
}

// CheckPaths returns the check scripts; all that exist run.
func (cfg Settings) CheckPaths() []string {
	if cfg.Checks != nil {
		return cfg.Checks
	}
	return []string{".review/checks.sh"}
}

// At returns the settings for path: the top level, overridden by the longest package pattern matching it.
func (cfg Settings) At(path string) (minSeverity string, tests bool) {
	s := cfg.at(path)
	if s.Tests == nil {
		return s.MinSeverity, cfg.CITests == ""
	}
	return s.MinSeverity, *s.Tests
}

func (cfg Settings) at(path string) pkgSettings {
	s := cfg.pkgSettings
	for _, r := range cfg.pkgs {
		if r.re.MatchString(path) {
			s.MinSeverity, s.Tests, s.Profile = cmp.Or(r.s.MinSeverity, s.MinSeverity), cmp.Or(r.s.Tests, s.Tests), cmp.Or(r.s.Profile, s.Profile)
			s.Design = cmp.Or(r.s.Design, s.Design)
			break
		}
	}
	return s
}

// LeftToCI reports whether path's tests are skipped because the CI runs them, not because review.yaml says so.
func (cfg Settings) LeftToCI(path string) bool {
	return cfg.CITests != "" && cfg.at(path).Tests == nil
}

// Ignored reports whether path is not reviewed: an ignore glob matches it and no "!" one does, in any order.
func (cfg Settings) Ignored(path string) bool {
	return cfg.ignoreRe != nil && cfg.ignoreRe.MatchString(path) && (cfg.keepRe == nil || !cfg.keepRe.MatchString(path))
}

// Keep reports whether c reaches the min_severity for its file.
func (cfg Settings) Keep(c Comment) bool {
	if c.Kind == "design" && cfg.at(c.Path).Design == "off" { // the verifier may have moved it into such a file
		return false
	}
	if c.Kind == "followup" && cfg.FollowUps == "off" { // the verifier may have made it one
		return false
	}
	m, _ := cfg.At(c.Path)
	return m == "" || Rank(c.Severity) >= Rank(m)
}

// Fold reports whether c goes folded into the review's summary instead of inline, by its file's profile: a nit
// unless assertive, a minor one under quiet. A finding the verifier found no trigger for folds under every profile,
// a major or critical one excepted: folded, a push could show none of it. It sits here so FoldPush, which calls Fold, folds it too.
// A design finding goes where review.yaml's design says, if it says.
func (cfg Settings) Fold(c Comment) bool {
	if c.noCause && !Blocks(c.Severity) {
		return true
	}
	if d := cfg.at(c.Path).Design; c.Kind == "design" && d != "" {
		return d == "summary"
	}
	switch cmp.Or(cfg.Override, cfg.at(c.Path).Profile) {
	case "assertive":
		return false
	case "quiet":
		return !Blocks(c.Severity)
	}
	return c.Severity == "nit"
}

// FoldPush is Fold for a push's review: a minor one folds too unless the file's profile is assertive. A push
// mostly fixes earlier findings, and each fix's own edge cases opened new threads, round after round.
func (cfg Settings) FoldPush(c Comment) bool {
	return cfg.Fold(c) || !Blocks(c.Severity) && cmp.Or(cfg.Override, cfg.at(c.Path).Profile) != "assertive"
}

// Fresh drops the minor findings and nits of a push's review that lie off the lines the push touched (near: the added lines
// and diff.RightLines' context of since): an old line seen again yields new edge cases on every push, never done.
func Fresh(cs []Comment, near map[string]bool) []Comment {
	return slices.DeleteFunc(cs, func(c Comment) bool {
		return !Blocks(c.Severity) && !near[fmt.Sprintf("%s:%d", c.Path, c.Line)]
	})
}

// RunsTests reports whether the tests of path's package run.
func (cfg Settings) RunsTests(path string) bool {
	_, t := cfg.At(path)
	return t
}
