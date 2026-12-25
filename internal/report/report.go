// Package report renders the page a person reads a large PR with: the reading order through the code with its
// diff, what only a person can decide, the commits, the tests as a list of cases, the mechanical rest folded away.
package report

import (
	"bytes"
	"cmp"
	"context"
	"diffharbor/internal/assets"
	"diffharbor/internal/checks"
	"diffharbor/internal/diff"
	"diffharbor/internal/proc"
	"diffharbor/internal/review"
	"diffharbor/internal/text"
	"diffharbor/internal/ticket"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"io"
	"io/fs"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Data is what a report shows.
type Data struct {
	Repo        string // owner/name
	Number      int
	Title, URL  string // URL: the PR's page
	SHA         string
	Summary     string
	Diagram     string // mermaid
	Effort      int
	Decisions   []review.Decision
	Story       review.Story
	Flow        []review.Step
	Outside     []OutsideCall     // systems outside the repo the changed code calls, found by Symbols: see Outside
	Brief       []review.Sentence // the change in brief: 2-3 sentences, each with a place
	Walkthrough map[string]string // path -> one line
	Commits     []review.Commit
	Outline     diff.Outline
	Risk        diff.Risk        // the PR's class from its diff alone; no template shows it yet
	Findings    []review.Comment // open ones, Line 0 = not on a line of the diff
	Diff        string           // the whole PR diff
	Routine     []review.Routine // hunks the review calls routine: folded
	Symbols     map[string][]Symbol
	Shapes      []Shape            // uses spec 9.2: the structures Ref.Shape, Hop.Shape and Joint.Shape index, within its budget
	Nodes       []Node             // the stations Ref.Up, Symbol.Reach and Node.Up/Down index
	UsesCut     bool               // the budget (uses spec 9.3) left a use's structure out: the sheet's note
	Themes      review.SyntaxTheme // Shiki's, by color mode; unset: Tokyo Night
	Others      []Other            // open PRs that change files this one does
	Behind      []review.Commit    // the base's commits since the fork point (review.Behind)
	Conflicts   bool               // the forge says the PR conflicts with its base
	Forge       Forge
	Dropped     []review.Comment  // what the verifier dropped, its reason in Evidence
	Failed      []string          // files whose review part failed: not reviewed
	Omitted     []string          // files the review left out, all of them or a piece: too large
	Docs        []review.Doc      // the reference docs the review read: listed by title and link, never their text
	Tests       checks.Tests      // what the checks' test runs report at SHA; empty when none ran
	PR          PR                // the header
	Knowledge   map[string]Know   // by path in the PR: Learn; Aggregate sums up a part
	Sources     map[string]string // the head's text of changed files, for the lines between hunks (see Sources)
	Map         *Map              // the map of the change (BuildMap); nil when there is none to draw
	Drops       []MapTable        // without a map, the tables a migration drops and what the head still has (Drops)
	Since       map[string][]int  // the lines changed since the last reviewed head, by path (SinceLines); nil: none known
	Route       *Route            // the change at declaration level, the Guide's Sequence and Map (BuildRoute); nil without one
	CardTexts   map[string]string // the Guide cards' sentences by "path:line" (review.CardTexts of CardHunks)
	Bot         string            // the bot's handle: @Bot talks to it
	File        bool              // a CI job's report file: no server beside it lists the versions
	Threads     map[string]int64  // the comment id of each finding's inline thread, by ThreadKey; none for one not posted inline
	Rules       Rules             // What the review covered, "Rules": the rules files read on the base, and whether a cut applied
	Parts       int               // the review's parts: Coverage, "ran in 4 parts"
	TestChanges TestChanges       // Test changes, its three groups (Static)
	Kinds       []FileKind        // What the review covered, files by kind (Static)
	Env         map[string]EnvVar // Before you merge, Environment: what reads each variable at the head (Static); nil: not searched
	Migrations  []Migration       // Before you merge, Order: the docs and tests that name each migration (Static)
	Schema      []Table           // Changes, Database: the tables the PR's migrations create, change or drop (Static)
	Infra       *Infra            // Changes, Infrastructure: the Terraform and OpenTofu blocks the PR changes (Static); nil for none
	Excerpts    []Excerpt         // lines of unchanged files and of the base the page quotes, beside Sources (Static, Excerpts)
	CI          *CI               // the forge's checks at SHA and the CI workflows on the base; nil when the forge reads none
	Members     *Members          // who has access to the repo now; nil when the forge can't list them
	// The tickets section (5.9). Tickets: the cards, open first, then done, by key. FollowUps: the follow-ups line,
	// with their states. TicketErrs: key -> why the tracker didn't answer, so the page names the tickets it couldn't
	// read; TicketsCapped: more keys than one review reads. Split: the cards' stats lines and the footer, from git;
	// its keys are the tickets the commits and texts name, read or not.
	Tickets       []ticket.Ticket
	FollowUps     []ticket.Ticket
	TicketErrs    map[string]string
	TicketsCapped bool
	Split         *Split
	SplitOff      bool // the repo turned split suggestions off: the intro says the review proposed none
	// The gate and contract passes (review.ReadTerms): Gates feed the merge status's "Waits for {gate}" (spec 4) and
	// the gate card (5.6), Serves and Order its items, Contracts the ticket cards' rows and four answers (5.9),
	// Differences the difference cards (5.7, 5.6). Errs names the passes that failed: the page says what wasn't read.
	Terms review.Terms
}

// Forge is how the forge hosting the repository names and links what a report points to.
type Forge struct {
	Name     string // "GitHub": "Open on GitHub"
	Ref      string // what goes before a PR's number: "#"; GitLab's merge requests take "!"
	Blob     string // a file at the head: Blob + path + "#L" + line
	Commit   string // a commit of the repository: Commit + SHA
	PRCommit string // a commit in the PR's own view: PRCommit + SHA
	Search   string // code search in the repository: Search + the escaped query; "" when the forge has none
	Files    string // the PR's files view, for Line and File; "" where the forge's anchor isn't built (GitLab)
	Thread   string // an inline comment: Thread + its id
}

// maxLines and maxBytes are the diff lines and their text a file shows; the rest is on the PR's page. Bytes too:
// a generated file's lines (minified JSON, seed SQL) can be megabytes each.
const maxLines, maxBytes = 3000, 100_000

// maxGone is the lines a deleted file shows, and the code that moved out of it: what the PR drops is rarely read.
const maxGone = 500

// templates is the page: report.html and the templates it calls, a file per part (see Load), and the CSS that
// styles.css imports.
//
//go:embed templates/*.html shadcn.css ui.css
var templates embed.FS

// css is styles.css with the Tailwind classes the templates use, compiled at build time: Tailwind's browser build
// rescanned the whole page on each change, a tenth of a second on a big PR. tailwindcss is Tailwind's standalone
// CLI, 4.3.4 like the Dockerfile's: the npm one resolves @import "tailwindcss" from whatever node_modules is nearby.
//
//go:generate tailwindcss -i styles.css -o styles.gen.css --minify
//go:embed styles.gen.css
var css string

//go:embed styles.css
var styles string

// compile is styles.css compiled with the classes of ours and dir's templates. Without the CLI (the image has it),
// ours: a class only dir's templates use does nothing.
func compile(dir string) (string, error) {
	if _, err := exec.LookPath("tailwindcss"); err != nil {
		log.Println("report: no tailwindcss, the classes only", dir, "uses do nothing")
		return css, nil
	}
	abs, err := filepath.Abs(dir)
	if err != nil {
		return "", err
	}
	tmp, err := os.MkdirTemp("", "diffharbor-css-")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(tmp)
	src := styles + "@source " + strconv.Quote(filepath.Join(abs, "*.html")) + ";\n"
	if err := os.CopyFS(tmp, templates); err != nil { // where styles.css looks for the templates and its imports
		return "", err
	}
	if err := os.WriteFile(filepath.Join(tmp, "styles.css"), []byte(src), 0o600); err != nil {
		return "", err
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	var out, stderr bytes.Buffer
	c := exec.CommandContext(ctx, "tailwindcss", "-i", filepath.Join(tmp, "styles.css"), "--minify")
	c.Env, c.Stdout, c.Stderr = []string{"PATH=" + os.Getenv("PATH")}, &out, &stderr // none of our keys
	if err := c.Run(); err != nil {
		return "", fmt.Errorf("tailwindcss: %w: %s", err, text.Truncate(stderr.String(), 300))
	}
	return out.String(), nil
}

var tmpl = template.Must(parseTemplates(nil))

var funcs = template.FuncMap{
	"short":  short,
	"plural": plural,
	"sep": func(i, n int) string { // before the i-th of n in a list: "", ", ", " and "
		return map[bool]string{true: "", false: map[bool]string{true: " and ", false: ", "}[i == n-1]}[i == 0]
	},
	"inc":       func(i int) int { return i + 1 },
	"add":       func(a, b int) int { return a + b },
	"icon":      icon,
	"ico":       ico,
	"kindlook":  kindLook,
	"filelook":  fileLook,
	"md":        md,
	"mdblock":   mdBlock,
	"wb":        func(s string) template.HTML { return template.HTML(wbr(s)) }, //nolint:gosec // wbr escapes
	"ev":        func(kind, label string) chip { return chip{kind, label} },
	"thousands": thousands,
	"spaced":    func(s []string) string { return strings.Join(s, " ") },
	"css":       func() template.CSS { return template.CSS(css) }, //nolint:gosec // ours, compiled by Tailwind
	"langs":     func() map[string]string { return Langs },
	"favicons":  func() template.HTML { return favicons },
	"logo":      func() template.HTML { return logo },
	"dir":       func(p string) string { return p[:strings.LastIndex(p, "/")+1] }, // "a/b/" of a/b/c.go: muted, the name stands out
	"base":      func(p string) string { return p[strings.LastIndex(p, "/")+1:] },
	"test": func(t string) string { // "a_test.go TestSave" of step.Tests: "TestSave"; a file alone stays
		_, n, ok := strings.Cut(t, " ")
		return map[bool]string{true: n, false: t}[ok]
	},
	"json": func(v any) (string, error) {
		b, err := json.Marshal(v)
		return string(b), err
	},
}

// parseTemplates is the embedded templates, then over's *.html: what over defines again replaces ours.
func parseTemplates(over fs.FS) (*template.Template, error) {
	t, err := template.New("").Funcs(funcs).ParseFS(templates, "templates/*.html")
	if err != nil || over == nil {
		return t, err
	}
	if m, _ := fs.Glob(over, "*.html"); len(m) > 0 {
		return t.ParseFS(over, "*.html")
	}
	return t, nil
}

// Load takes an operator's branding from dir, like Django's template dirs: a *.html file there defines a template
// again ({{define "theme"}}…{{end}}) or replaces a whole file of templates/ by its name; the files go in name order,
// the last definition wins. logo.png (64 px), favicon.svg and favicon-32x32.png replace the images. Reports rendered
// before keep theirs. "" keeps ours.
func Load(dir string) error {
	if dir == "" {
		return nil
	}
	d := os.DirFS(dir)
	t, err := parseTemplates(d)
	if err != nil {
		return fmt.Errorf("report: templates in %s: %w", dir, err)
	}
	img := map[string][]byte{"logo.png": assets.Logo, "favicon.svg": assets.FaviconSVG, "favicon-32x32.png": assets.FaviconPNG}
	for name := range img {
		b, err := fs.ReadFile(d, name)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return fmt.Errorf("report: %w", err)
		}
		img[name] = b
	}
	// a template naming a field the page has none of fails here, not at the first review
	v := prepare(Data{})
	v.build()
	if err := t.ExecuteTemplate(io.Discard, "report.html", v); err != nil {
		return fmt.Errorf("report: templates in %s: %w", dir, err)
	}
	c := css
	if m, _ := fs.Glob(d, "*.html"); len(m) > 0 {
		if c, err = compile(dir); err != nil {
			return fmt.Errorf("report: the CSS for %s: %w", dir, err)
		}
	}
	tmpl, css = t, c
	logo, favicons = images(img["logo.png"], img["favicon.svg"], img["favicon-32x32.png"])
	return nil
}

type line struct {
	Class, No, Text string
	ID              string // a jump target: where a declaration's change starts
	Old             int    // the line in the old file: del and ctx lines
	Run             int    // the folded run the line is in, 0 = shown
	Findings        []*finding
}

// Range is a hunk line's "@@ -a,b +c,d @@", Fn what follows it: the declaration git found it in.
func (l line) Range() string {
	if i := strings.Index(l.Text[min(2, len(l.Text)):], "@@"); strings.HasPrefix(l.Text, "@@") && i >= 0 {
		return l.Text[:i+4]
	}
	return l.Text
}

func (l line) Fn() string { return strings.TrimSpace(l.Text[len(l.Range()):]) }

type file struct {
	Path, Kind, Note string
	Short            string // Path without the directory all files share, for the side bar
	ID               string // diff.PatchIDs: "viewed" holds until the file's change changes
	Open             bool   // unfolded: code in the reading order
	Add, Del         int
	Lines            []line
	Parts            []part     // Lines as shown: plain runs and folded ones
	Moved            int        // added lines that only moved here
	Cut              int        // lines left out past maxLines
	Findings         []*finding // on the file but no line it shows
	Changes          []change   // the declarations it changes
	Moves            []change   // the declarations that only moved here, ID their fold
	Long             bool       // lists Changes above its diff
	Placed           string     // why the guide put it in its step, when it isn't plain
	Skipped          int        // tests it skips or narrows to one (skip, only)
	New, Gone        bool       // the PR adds or deletes it
	Generated        bool       // says so in its first lines: no deploy risk of its own
	Skip             bool       // the review leaves it out: diff.Skipped
	Src              string     // its text at the head, for the lines between hunks: Data.Sources
	SrcN             int        // its lines
}

// Rows is the 20 px rows its diff shows at first: the placeholder height while the diff sits off screen. A folded
// run shows its head only.
func (f *file) Rows() int {
	n := 0
	for _, p := range f.Parts {
		switch {
		case p.ID == 0:
			n += len(p.Lines)
		case p.Open:
			n += 1 + len(p.Lines)
		default:
			n++
		}
	}
	return n
}

// change is a declaration a file's diff touches: State "new", "gone" or "" (changed), ID its first changed line.
type change struct {
	Name, State, ID string
	Sev             string // the heaviest finding on its lines: "critical", "major", "minor"
	added, removed  bool   // its declaring line
	sig             bool   // what callers see of it differs: see signature
}

// stateRank weighs what the PR did to a declaration, as said: one name changed twice says the most.
var stateRank = map[string]int{"changed": 1, "signature": 2, "new": 3}

// said is what the PR did to c, as the popover says it: "new", "signature", "changed".
func (c change) said() string {
	switch {
	case c.State == "new":
		return "new"
	case c.sig:
		return "signature"
	}
	return "changed"
}

type step struct {
	Title, Why string
	Check      string // what to check in it, the guide's
	Flow       int    // its step in Data.Flow, 1-based; 0 for the rest of the code (a step whose files all went elsewhere has none)
	Files      []*file
	Graph      *flow    // how its changed declarations name each other, nil when they don't
	Tests      []string // the tests that reach what it changes, the first maxTests: "a_test.go TestSave"
	More       int      // past those
	Partial    bool     // at least: a walk stopped short
	Untested   bool     // no test reaches what it changes: see tested
	Cycles     []cycle  // directories its changes make use each other
	Way        *way     // a way into the change that reaches a major finding in its files
	bare       []string // what it changes that no test calls
}

type group struct {
	What  string
	Files []*file
	Names []string // what has no diff to show (moves, lockfiles)
}

type view struct {
	Data
	Steps                []step
	Tests, Other         []*file
	Mechanical           []group
	Deleted              []*file // what moved out of them folds, the rest is what the PR drops
	Code, NTests, NOther int
	InSteps, NSteps      int             // of Code, the files in the reading order's steps; those steps
	Added, Moved         int             // added lines, and those of them that only moved
	Ways                 []way           // how the code reaches the change: routes, declarations nothing calls
	Graphs               bool            // a graph to draw: the page loads cytoscape
	Risks                []risk          // what a merge doesn't finish
	BaseMoved            []review.Commit // of Behind, those that change the PR's files
	now                  Version         // what the next version compares with
	files                map[string]*file
	Page                 page              // what the page shows: see build
	lines                map[string]string // the diff's new lines: newLines
	found                []*card           // the findings as cards, in Findings' order
	lead                 []*card           // the differences and test group 2 in parts: before the findings, each an open item
}

// shared is the directory all paths share, with its slash; none for a single path.
func shared(paths []string) string {
	if len(paths) < 2 {
		return ""
	}
	pre := paths[0][:strings.LastIndex(paths[0], "/")+1]
	for _, p := range paths[1:] {
		for !strings.HasPrefix(p, pre) {
			pre = pre[:strings.LastIndex(strings.TrimSuffix(pre, "/"), "/")+1]
		}
	}
	return pre
}

// Render returns the report page and the version it is, for the next one to compare with; the caller sets its time.
func Render(d Data) ([]byte, Version, error) {
	var b bytes.Buffer
	v := prepare(d)
	v.build() // the page only: BuildMap prepares d too
	if err := tmpl.ExecuteTemplate(&b, "report.html", v); err != nil {
		return nil, Version{}, fmt.Errorf("report: %w", err)
	}
	// the commit status leaves the forge's CI out: GitHub shows those checks beside it, and a rerun starts no review,
	// so a status that took them in would go stale (decision 6)
	ci := v.CI
	v.CI = nil
	own := v.status()
	v.CI = ci
	v.now.Short, v.now.Blocked = own.Short, own.Kind == "blocked"
	return b.Bytes(), v.now, nil
}

// Bares is the changed files that have no lines to show, so no diff on the page.
func (d Data) Bares() []diff.Bare { return diff.Bares(d.Diff) }

// prepare is the page's view of d.
func prepare(d Data) view {
	v := view{Data: d, files: map[string]*file{}}
	v.Themes.Light = cmp.Or(v.Themes.Light, "tokyo-night-day") // the page carries this one: Shiki has only the dark
	v.Themes.Dark = cmp.Or(v.Themes.Dark, "tokyo-night")
	files := v.files
	var order []string
	ids := diff.PatchIDs(d.Diff)
	skipped := diff.Skipped(d.Diff)
	diff.EachFile(d.Diff, func(p, f string) {
		files[p] = parse(p, f, d.Walkthrough[p])
		files[p].Skip = skipped(p)
		files[p].ID = ids[p]
		files[p].Generated = diff.Generated("", p, f) || diff.GeneratedText(d.Sources[p])
		if fl := files[p]; !fl.New && fl.Cut == 0 && d.Sources[p] != "" {
			fl.Src = d.Sources[p]
			fl.SrcN = strings.Count(strings.TrimSuffix(fl.Src, "\n"), "\n") + 1
		}
		order = append(order, p)
	})
	var gone []string
	diff.EachDeleted(d.Diff, func(p, f string) {
		files[p] = parse(p, f, d.Walkthrough[p])
		files[p].ID = ids[p]
		files[p].Gone, files[p].Skip = true, skipped(p)
		var old []string
		for _, l := range files[p].Lines {
			if l.Class == "del" {
				old = append(old, l.Text)
			}
		}
		files[p].Generated = diff.GeneratedText(strings.Join(old, "\n"))
		gone, v.Deleted = append(gone, p), append(v.Deleted, files[p])
	})
	skim := map[string]map[int]string{}
	for _, r := range d.Routine {
		if skim[r.Path] == nil {
			skim[r.Path] = map[int]string{}
		}
		skim[r.Path][r.Line] = r.Why
	}
	runs := fold(slices.Concat(order, gone), files, skim)
	for _, p := range gone { // after fold: the moves it finds are in the whole file
		trim(files[p], runs)
	}
	var found []*finding
	for i, c := range d.Findings {
		fd := &finding{Comment: c}
		found = append(found, fd)
		f := files[c.Path]
		fd.ID = "note-" + strconv.Itoa(i+1) // its card is finding-{n}
		if f == nil {                       // outside the diff: only its card shows it
			continue
		}
		at := slices.IndexFunc(f.Lines, func(l line) bool { return l.No == strconv.Itoa(c.Line) })
		if c.Line == 0 || at < 0 {
			f.Findings = append(f.Findings, fd)
		} else {
			f.Lines[at].Findings = append(f.Lines[at].Findings, fd)
		}
	}
	var all []*file
	for _, p := range slices.Concat(order, gone) {
		all = append(all, files[p])
	}
	v.Risks, v.BaseMoved = risks(all, d.Env), baseMoved(d.Behind, files) // before parts: risks marks the lines it jumps to
	v.now = stamp(v, ids)
	for _, p := range slices.Concat(order, gone) {
		f := files[p]
		f.Changes, f.Moves = changes(f, runs)
		f.Long = len(f.Lines) >= minChanges
		f.Parts = parts(f.Lines, runs)
		v.Added += f.Add
		v.Moved += f.Moved
	}
	for _, w := range d.Outline.Weakened {
		if p, _, _ := strings.Cut(w.At, ":"); strings.HasPrefix(w.What, "skip/only") && files[p] != nil {
			files[p].Skipped++
		}
	}
	skip := d.Outline.Skippable()
	used := map[string]bool{}
	for _, g := range d.Outline.Mechanical {
		mg := group{What: g.What}
		for _, p := range g.Files {
			if f := files[p]; f != nil && !used[p] {
				mg.Files, used[p] = append(mg.Files, f), true
			} else {
				mg.Names = append(mg.Names, p)
			}
		}
		v.Mechanical = append(v.Mechanical, mg)
	}
	for i, s := range d.Flow {
		st := step{Title: s.Title, Why: s.Why, Check: s.Check, Flow: i + 1}
		for _, p := range s.Files {
			if f := files[p]; f != nil && !used[p] && !skip[p] {
				f.Open = f.Moved*5 < f.Add*4 // mostly moved: the folds would be all there is
				f.Placed = s.Placed[p]
				st.Files, used[p] = append(st.Files, f), true
			}
		}
		if len(st.Files) > 0 {
			v.Steps = append(v.Steps, st)
		}
	}
	var rest []*file // code the reading order left out, in the diff's order
	for _, p := range order {
		f := files[p]
		switch {
		case used[p]:
		case f.Kind == "code":
			f.Open = len(d.Flow) == 0 // with a reading order, only its files start open
			rest = append(rest, f)
		case f.Kind == "test":
			v.Tests = append(v.Tests, f)
		default:
			v.Other = append(v.Other, f)
		}
	}
	v.NSteps = len(v.Steps)
	for _, s := range v.Steps {
		v.InSteps += len(s.Files)
	}
	if len(rest) > 0 {
		title := "The rest of the code"
		if len(v.Steps) == 0 {
			title = "Code"
		}
		v.Steps = append(v.Steps, step{Title: title, Files: rest})
	}
	for _, s := range v.Steps {
		v.Code += len(s.Files)
		// a file with a finding that blocks the merge goes first in its step: what to fix is what to read first
		slices.SortStableFunc(s.Files, func(a, b *file) int { return cmp.Compare(rank(b), rank(a)) })
	}
	v.NTests, v.NOther = len(v.Tests), len(v.Other)
	pre := shared(order) // the side bar drops the directory all files share
	for _, f := range files {
		f.Short = strings.TrimPrefix(f.Path, pre)
	}
	for i := range v.Steps {
		v.Steps[i].Graph = graph(v.Steps, i, d.Symbols)
		st := &v.Steps[i]
		st.Tests, st.More, st.Partial, st.Untested, st.bare = tested(*st, d.Symbols)
		st.Cycles = cycles(v.Steps, i, d.Symbols)
		v.Graphs = v.Graphs || v.Steps[i].Graph != nil
	}
	judge(&v, found) // adds the weakened tests' findings to v.now
	chs, _ := decls(v.Steps)
	for _, c := range chs { // the popover says what the PR did to it
		for i, s := range d.Symbols[c.c.Name] {
			if s.Path != c.f.Path || c.c.State == "gone" {
				continue
			}
			s := &d.Symbols[c.c.Name][i]
			if st := c.c.said(); stateRank[st] > stateRank[s.State] { // one name twice in a file: the most
				s.State = st
			}
			if heavier(c.c.Sev, s.Sev) && review.Blocks(c.c.Sev) {
				s.Sev = c.c.Sev
			}
		}
	}
	spanStates(d.Symbols, d.Diff)
	stations(&v, chs)
	v.Ways = ways(&v, d.Symbols)
	if len(d.Tests.Ran) > 0 || len(d.Tests.Broken) > 0 {
		v.now.Tests = map[string]string{}
		names := []string{d.Story.Proof}
		for _, s := range v.Steps {
			for _, t := range s.Tests {
				_, n, _ := strings.Cut(t, " ")
				names = append(names, n)
			}
		}
		for _, c := range d.Outline.Added {
			_, n, _ := strings.Cut(c, ": ")
			names = append(names, n)
		}
		for _, n := range names {
			if n != "" {
				v.now.Tests[testKey(n)] = cmp.Or(ranOf(d.Tests.Ran, n), "none")
			}
		}
	}
	return v
}

// retired is the tests the PR deletes with the declaration they are named after: nothing is left to test.
type retired struct {
	Names []string // "TestTotalNet"
	With  string   // "totalNet"
}

// retire is those of the deleted cases ("path: TestTotalNet") whose name, past "Test", starts with a declaration
// the PR deletes and adds nowhere: TestTotalNet and TestTotalNetRounding with totalNet.
func retire(removed []string, files map[string]*file) []retired {
	gone, kept := map[string]bool{}, map[string]bool{}
	for _, f := range files {
		if f.Kind != "code" {
			continue
		}
		for _, c := range f.Changes {
			if c.State == "gone" {
				gone[c.Name] = true
			} else {
				kept[c.Name] = true
			}
		}
	}
	var out []retired
	for _, rc := range removed {
		_, n, _ := strings.Cut(rc, ": ")
		rest, ok := strings.CutPrefix(n, "Test")
		if !ok {
			continue
		}
		for g := range gone {
			if kept[g] || len(g) < 3 || len(rest) < len(g) || !strings.EqualFold(rest[:len(g)], g) {
				continue
			}
			if r := rest[len(g):]; r != "" && !(r[0] == '_' || r[0] >= 'A' && r[0] <= 'Z') { // TestTotalNet is no test of Total's
				continue
			}
			left, r := false, strings.TrimPrefix(rest[len(g):], "_")
			for k := range kept { // TestTotalNet with Net left: it may test what stays
				left = left || len(k) >= 3 && len(r) >= len(k) && strings.EqualFold(r[:len(k)], k)
			}
			if left {
				continue
			}
			i := slices.IndexFunc(out, func(r retired) bool { return r.With == g })
			if i < 0 {
				i, out = len(out), append(out, retired{With: g})
			}
			out[i].Names = append(out[i].Names, n)
			break
		}
	}
	return out
}

// ref is a stretch of a model's text and the place it names after it: "invoice.go:42", "(a/invoice.go:42)".
type ref struct {
	Text, Path, Href string // Path "": the text after the last place
	Line             int
	Out              bool // Href is the forge's: the file is not in the diff
}

var place = regexp.MustCompile(`\(([\w./-]+\.[A-Za-z]\w*):(\d+)\)|\b([\w./-]+\.[A-Za-z]\w*):(\d+)\b`)

// Refs is s cut at the places it names, each one resolved to a file of the diff when one ends in it.
func (v view) Refs(s string) []ref {
	var out []ref
	last := 0
	for _, m := range place.FindAllStringSubmatchIndex(s, -1) {
		g := 2
		if m[2] < 0 {
			g = 6
		}
		n, _ := strconv.Atoi(s[m[g+2]:m[g+3]])
		r := v.place(s[m[g]:m[g+1]], n)
		r.Text, last = s[last:m[0]], m[1]
		out = append(out, r)
	}
	return append(out, ref{Text: s[last:]})
}

// Ref is the place at names, "path:line"; nil when it names none.
func (v view) Ref(at string) *ref {
	if rs := v.Refs(at); len(rs) > 1 {
		return &rs[0]
	}
	return nil
}

func (v view) place(p string, line int) ref {
	if v.files[p] == nil {
		var hit []string
		for q := range v.files {
			if strings.HasSuffix(q, "/"+p) {
				hit = append(hit, q)
			}
		}
		if len(hit) == 1 {
			p = hit[0]
		}
	}
	r := ref{Path: p, Line: line}
	if v.files[p] != nil {
		r.Href = lineHref(p, line) // the script finds the line
	} else if v.Forge.Blob != "" {
		r.Href, r.Out = v.Forge.Blob+escPath(p)+"#L"+strconv.Itoa(line), true
	}
	return r
}

func testKey(name string) string { return strings.ReplaceAll(name, " ", "_") }

// ranOf is name's outcome in ran: by its name as given (a JS runner's "suite > test"), by its Go name, or as the one
// subtest of that name.
func ranOf(ran map[string]string, name string) string {
	if st, ok := ran[name]; ok {
		return st
	}
	n := testKey(name)
	if st, ok := ran[n]; ok {
		return st
	}
	st := ""
	for k, s := range ran {
		if strings.HasSuffix(k, "/"+n) {
			if st != "" {
				return "" // two of that name: no telling which
			}
			st = s
		}
	}
	return st
}

// trim cuts a deleted file to its first maxGone lines and what moved out of it, which the other side links to.
func trim(f *file, runs map[int]run) {
	if len(f.Lines) <= maxGone {
		return
	}
	ls := f.Lines[:maxGone]
	for _, l := range f.Lines[maxGone:] {
		if runs[l.Run].Where != "" {
			ls = append(ls, l)
		}
	}
	f.Cut += len(f.Lines) - len(ls)
	f.Lines = ls
}

// parse reads one file's diff into lines numbered as in the new file.
func parse(p, f, note string) *file {
	fl := &file{Path: p, Kind: diff.Kind(p), Note: note}
	head, body, ok := strings.Cut(f, "\n@@")
	fl.New = strings.Contains(head+"\n", "\n--- /dev/null\n")
	if !ok {
		return fl
	}
	n, o, size := 0, 0, 0
	for l := range strings.SplitSeq("@@"+body, "\n") {
		var ln line
		switch {
		case strings.HasPrefix(l, "@@"):
			if m := hunk.FindStringSubmatch(l); m != nil {
				o, _ = strconv.Atoi(m[1])
				n, _ = strconv.Atoi(m[2])
			}
			ln = line{Class: "hunk", Text: l}
		case strings.HasPrefix(l, "+"):
			ln = line{Class: "add", No: strconv.Itoa(n), Text: l[1:]}
			fl.Add++
			n++
		case strings.HasPrefix(l, "-"):
			ln = line{Class: "del", Old: o, Text: l[1:]}
			fl.Del++
			o++
		case strings.HasPrefix(l, " "):
			ln = line{Class: "ctx", No: strconv.Itoa(n), Old: o, Text: l[1:]}
			n++
			o++
		default: // "\ No newline at end of file", the trailing ""
			continue
		}
		if size += len(ln.Text); fl.Cut == 0 && len(fl.Lines) < maxLines && size <= maxBytes {
			fl.Lines = append(fl.Lines, ln)
		} else {
			fl.Cut++
		}
	}
	return fl
}

var hunk = regexp.MustCompile(`^@@ -(\d+)(?:,\d+)? \+(\d+)(?:,\d+)? @@ ?(.*)`)

// inert is a changed line outside any declaration that runs nothing: blank, a comment, an import, an import block's.
var inert = regexp.MustCompile(`^\s*(?:$|//|/\*|\*|#(?:\s|$)|--|import\b|from\s|use\s|using\s|package\s|#include\b|"[^"]*"\s*[,;]?\s*$|\w+\s+"[^"]*"\s*$|[()]\s*$)`)

// minChanges is the lines a file shows before it lists the declarations it changes.
const minChanges = 60

// changes lists the declarations whose lines the diff adds or removes, past folded runs: the one a hunk's header
// names, then each one a line of the hunk declares. moves is those whose head only moved here.
func changes(f *file, runs map[int]run) (cs, moves []change) {
	if f.Kind != "code" && f.Kind != "test" {
		return nil, nil
	}
	at := map[string]int{}
	heads := map[string]*[2]string{} // name -> its signature before and now, the first the diff shows of each
	sev := map[string]string{}
	cur := ""
	for i := range f.Lines {
		l := &f.Lines[i]
		if l.Class == "hunk" {
			cur = ""
			if m := hunk.FindStringSubmatch(l.Text); m != nil {
				if d := decl.FindStringSubmatch(m[3]); d != nil {
					cur = d[2]
				}
			}
			continue
		}
		head := false
		if d := decl.FindStringSubmatch(l.Text); d != nil {
			cur, head = d[2], true
		}
		if head && runs[l.Run].Where == "" {
			before, now, changed := sigs(f, i)
			if h := heads[cur]; h == nil && (changed || l.Class != "ctx") {
				heads[cur] = &[2]string{before, now}
			} else if h != nil {
				h[0], h[1] = cmp.Or(h[0], before), cmp.Or(h[1], now)
			}
		}
		for _, fd := range l.Findings {
			if cur != "" && heavier(fd.Severity, sev[cur]) {
				sev[cur] = fd.Severity
			}
		}
		if head && l.Class == "add" && runs[l.Run].Where != "" && !slices.ContainsFunc(moves, func(c change) bool { return c.Name == cur }) {
			moves = append(moves, change{Name: cur, ID: "fold-" + strconv.Itoa(l.Run), State: "moved"})
		}
		if cur == "" || l.Class == "ctx" || runs[l.Run].Where != "" { // moved code is no change
			continue
		}
		k, ok := at[cur]
		if !ok {
			l.ID = fmt.Sprintf("%s~%d", f.Path, i)
			k, at[cur] = len(cs), len(cs)
			cs = append(cs, change{Name: cur, ID: l.ID})
		}
		if head {
			cs[k].added, cs[k].removed = cs[k].added || l.Class == "add", cs[k].removed || l.Class == "del"
		}
	}
	for i, c := range cs {
		cs[i].Sev = sev[c.Name]
		if c.added != c.removed {
			cs[i].State = map[bool]string{true: "new", false: "gone"}[c.added]
		}
		if h := heads[c.Name]; h != nil {
			cs[i].sig = h[0] != "" && h[1] != "" && !same(h[0], h[1])
		}
	}
	moves = slices.DeleteFunc(moves, func(m change) bool { _, ok := at[m.Name]; return ok }) // moved and changed is a change
	return cs, moves
}

// sigs is the signatures the declaring line f.Lines[i] starts, from its hunk's lines: before (context and removed
// lines) unless the line is added, now (context and added ones) unless it's removed; changed, whether either takes
// an added or removed line.
func sigs(f *file, i int) (before, now string, changed bool) {
	side := func(skip string) string {
		var ls []string
		var classes []string
		for j := i; j < len(f.Lines) && f.Lines[j].Class != "hunk" && len(ls) < maxSigLines; j++ {
			if c := f.Lines[j].Class; c != skip {
				ls, classes = append(ls, f.Lines[j].Text), append(classes, c)
			}
		}
		s, n := signature(ls)
		changed = changed || slices.ContainsFunc(classes[:n], func(c string) bool { return c != "ctx" })
		return s
	}
	if c := f.Lines[i].Class; c != "add" {
		before = side("add")
	}
	if c := f.Lines[i].Class; c != "del" {
		now = side("del")
	}
	return before, now, changed
}

// rank is 1 for a file with a finding that blocks the merge, 0 for the others.
func rank(f *file) int {
	for _, fd := range f.Findings {
		if review.Blocks(fd.Severity) {
			return 1
		}
	}
	for _, l := range f.Lines {
		for _, fd := range l.Findings {
			if review.Blocks(fd.Severity) {
				return 1
			}
		}
	}
	return 0
}

// maxSource and maxSources are the bytes of one changed file and of all that a report carries for the lines
// between hunks: past them a file shows its hunks only.
const maxSource, maxSources = 256 << 10, 2 << 20 // the page carries them whole; per gap if pages grow

// Sources is the text in sb's checkout of the files diffText changes and keeps, for the unchanged lines
// between and around hunks; a file too big, unreadable or not text stays out.
func Sources(sb *proc.Sandbox, diffText string) map[string]string {
	out, total := map[string]string{}, 0
	root, err := sb.Pinned() // the PR's symlinks don't reach out of the checkout
	if err != nil {
		return out
	}
	defer root.Close()
	diff.EachFile(diffText, func(p, _ string) {
		if fi, err := root.Lstat(filepath.FromSlash(p)); err != nil || !fi.Mode().IsRegular() {
			return // a changed symlink isn't its target's text
		}
		b, err := diff.ReadIn(root, filepath.FromSlash(p), maxSource)
		if err != nil || total+len(b) > maxSources || bytes.IndexByte(b, 0) >= 0 {
			return
		}
		out[p], total = string(b), total+len(b)
	})
	return out
}

// spanStates gives a declaration the scan of heads doesn't read its state from its lines by the index: a class's
// method in TypeScript or Java, an indented def. All its lines added: "new"; its head line added: "signature"; any
// other added or removed line: "changed".
func spanStates(syms map[string][]Symbol, d string) {
	added, touched := diff.RightLines(d, false), map[string]bool{}
	diff.EachLine(d, func(at, l string) { touched[at] = touched[at] || l[0] != ' ' }) // a removed line: at the line after it
	for _, ss := range syms {
		for i := range ss {
			s := &ss[i]
			if s.State != "" || !s.Exact || s.From == 0 || s.To < s.From || !addedIn(touched, s.Path, s.From, s.To) {
				continue
			}
			all := true
			for l := s.From; l <= s.To && all; l++ {
				all = added[s.Path+":"+strconv.Itoa(l)]
			}
			switch {
			case all:
				s.State = "new"
			case added[s.Path+":"+strconv.Itoa(s.Line)]:
				s.State = "signature"
			default:
				s.State = "changed"
			}
		}
	}
}
