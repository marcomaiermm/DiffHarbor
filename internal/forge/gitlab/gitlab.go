// Package gitlab is the GitLab side of the bot: a bot user's token, REST API v4, merge request webhooks,
// commit status, discussions for the findings and the walkthrough note.
package gitlab

import (
	"bytes"
	"cmp"
	"crypto/subtle"
	"diffharbor/internal/forge"
	"diffharbor/internal/text"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
)

var (
	// APIURL is GITLAB_URL's REST API.
	APIURL = "https://gitlab.com/api/v4"
	// Bot is the token's user: @Bot in an MR comment talks to the bot.
	Bot string
	// BotID is its id: a note event names a note's author by it.
	BotID int64
	// Name is its display name: people type @Name when they skip the autocomplete.
	Name string
	// aliases are the bot's former usernames, GITLAB_BOT_ALIASES: their notes read as ours, but only Bot's are edited.
	aliases          []string
	token, readToken string
	client           = &http.Client{Timeout: time.Minute}
	errNotFound      = fmt.Errorf("not found: %w", fs.ErrNotExist)
	// project and group access tokens and service accounts: bots that aren't us
	otherBot = regexp.MustCompile(`^(project|group)_\d+_bot|^service_account_`)
)

// Hub takes GitLab's webhooks.
type Hub struct{ secret string }

// Config is the bot user: GITLAB_URL, GITLAB_TOKEN, GITLAB_READ_TOKEN and GITLAB_WEBHOOK_SECRET,
// GITLAB_FINDINGS: review (default) or discussions, and GITLAB_BOT_ALIASES: the bot's former usernames, by commas.
type Config struct{ URL, Token, ReadToken, Secret, Findings, Aliases string }

// Setup checks cfg and learns the bot's username. ok is false when no GITLAB_TOKEN is set.
func Setup(cfg Config) (h *Hub, ok bool, err error) {
	if cfg.Token == "" {
		return nil, false, nil
	}
	if cfg.Secret == "" {
		return nil, true, errors.New("GITLAB_WEBHOOK_SECRET is empty")
	}
	h, err = Login(cfg)
	return h, true, err
}

// Login is Setup without the webhook secret: a CI job gets no webhooks.
func Login(cfg Config) (*Hub, error) {
	token = cfg.Token
	APIURL = strings.TrimSuffix(cmp.Or(cfg.URL, "https://gitlab.com"), "/") + "/api/v4"
	if Findings = cmp.Or(cfg.Findings, "review"); Findings != "review" && Findings != "discussions" {
		return nil, fmt.Errorf("GITLAB_FINDINGS %q: want review or discussions", Findings)
	}
	readToken = cfg.ReadToken // unset: git fetches with token, which stays in the vault like this one
	var u struct {
		ID       int64  `json:"id"`
		Username string `json:"username"`
		Name     string `json:"name"`
	}
	if err := call("GET", "/user", nil, &u); err != nil || u.Username == "" {
		return nil, fmt.Errorf("gitlab GET /user: %w", err)
	}
	Bot, BotID, Name = u.Username, u.ID, u.Name
	aliases = nil
	for a := range strings.SplitSeq(cfg.Aliases, ",") {
		if a = strings.TrimPrefix(strings.TrimSpace(a), "@"); a != "" && !strings.EqualFold(a, Bot) {
			aliases = append(aliases, a)
		}
	}
	return &Hub{cfg.Secret}, nil
}

// alias reports whether user is one of the bot's former usernames. Only the operator's env names them: a
// walkthrough's state decides what gets reviewed, so nobody else's may count as ours.
func alias(user string) bool {
	return slices.ContainsFunc(aliases, func(a string) bool { return strings.EqualFold(a, user) })
}

// Bot is the token user's username.
func (*Hub) Bot() string { return Bot }

// Boxes is false: GitLab lets only a comment's author and the maintainers tick its boxes, the developers not.
func (*Hub) Boxes() bool { return false }

// Instance is GITLAB_URL's host and path.
func (*Hub) Instance() string {
	u, _ := url.Parse(APIURL)
	return u.Host + strings.TrimSuffix(u.Path, "/api/v4")
}

type apiError struct {
	status int
	msg    string
}

func (e *apiError) Error() string { return e.msg }

// Is matches forge.ErrDenied when GitLab refused the token (401, 403).
func (e *apiError) Is(target error) bool {
	return target == forge.ErrDenied && (e.status == http.StatusUnauthorized || e.status == http.StatusForbidden)
}

// do calls the API and returns the body and the next page ("" on the last).
func do(method, url string, body any) ([]byte, string, error) {
	var rd io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return nil, "", err
		}
		rd = bytes.NewReader(b)
	}
	req, err := http.NewRequest(method, APIURL+url, rd)
	if err != nil {
		return nil, "", err
	}
	req.Header.Set("PRIVATE-TOKEN", token)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "diffharbor")
	res, err := forge.Send(client, req)
	if err != nil {
		return nil, "", err
	}
	defer res.Body.Close()
	b, err := io.ReadAll(res.Body)
	if err != nil {
		return nil, "", err
	}
	if res.StatusCode == http.StatusNotFound {
		return nil, "", fmt.Errorf("%s %s: %w", method, url, errNotFound)
	}
	if res.StatusCode < 200 || res.StatusCode > 299 {
		return nil, "", &apiError{res.StatusCode, fmt.Sprintf("%s %s: %d %s", method, url, res.StatusCode, text.Truncate(string(b), 300))}
	}
	return b, res.Header.Get("X-Next-Page"), nil
}

// call calls the API with JSON in and out (out may be nil).
func call(method, url string, body, out any) error {
	b, _, err := do(method, url, body)
	if err != nil || out == nil {
		return err
	}
	return json.Unmarshal(b, out)
}

// all GETs every page of a list (url with a query), at most 30 pages.
func all[T any](url string) ([]T, error) {
	out, _, err := paged[T](url)
	return out, err
}

// paged is all that also says whether it stopped with a next page left.
func paged[T any](url string) ([]T, bool, error) {
	var out []T
	for page := "1"; page != ""; {
		b, next, err := do("GET", url+"&page="+page, nil)
		var p []T
		if err == nil {
			err = json.Unmarshal(b, &p)
		}
		if err != nil {
			return nil, false, err
		}
		if out = append(out, p...); page == "30" {
			return out, next != "", nil
		}
		page = next
	}
	return out, false, nil
}

// raw GETs a file of the project at ref.
func raw(project, ref, p string) (string, error) {
	b, _, err := do("GET", fmt.Sprintf("%s/repository/files/%s/raw?ref=%s", project, url.PathEscape(p), url.QueryEscape(ref)), nil)
	return string(b), err
}

type entry struct{ Path, Type, Mode, Name string }

// tree lists a dir of the project at ref.
func tree(project, ref, dir string, recursive bool) ([]entry, error) {
	return all[entry](fmt.Sprintf("%s/repository/tree?path=%s&ref=%s&recursive=%t&per_page=100", project, url.QueryEscape(dir), url.QueryEscape(ref), recursive))
}

// copyDir copies the file or dir p of the project at ref to dst and follows symlinks that stay inside the repo.
func copyDir(project, ref, p, dst string, calls *int) {
	if *calls--; *calls < 0 {
		return
	}
	es, err := tree(project, ref, p, true)
	if err != nil || len(es) == 0 { // a file, or nothing
		if s, err := raw(project, ref, p); err == nil {
			write(p, dst, s)
		}
		return
	}
	for _, e := range es {
		rel := strings.TrimPrefix(e.Path, p+"/")
		if e.Type != "blob" || !filepath.IsLocal(rel) {
			continue
		}
		if *calls--; *calls < 0 {
			return
		}
		s, err := raw(project, ref, e.Path)
		if err != nil {
			continue
		}
		if e.Mode != "120000" {
			write(e.Path, filepath.Join(dst, rel), s)
			continue
		}
		// A symlink, its blob the target: inside the repo and not an ancestor (a loop); other loops end with the budget.
		t := path.Join(path.Dir(e.Path), s)
		if !path.IsAbs(s) && t != ".." && !strings.HasPrefix(t, "../") && t != "." && !strings.HasPrefix(e.Path+"/", t+"/") {
			copyDir(project, ref, t, filepath.Join(dst, rel), calls)
		}
	}
}

func write(p, dst, s string) {
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		log.Println("skill", p+":", err)
	} else if err := os.WriteFile(dst, []byte(s), 0o644); err != nil {
		log.Println("skill", p+":", err)
	}
}

// access is a user's access level in the project, inherited ones included: 30 developer, 40 maintainer; 0 = none.
func access(project string, user int64) (int, error) {
	var m struct {
		Level int `json:"access_level"`
	}
	err := call("GET", fmt.Sprintf("%s/members/all/%d", project, user), nil, &m)
	if errors.Is(err, errNotFound) {
		return 0, nil
	}
	return m.Level, err
}

// association maps an access level onto GitHub's: maintainers may set rules for the group, developers for the repo.
func association(level int) string {
	switch {
	case level >= 40:
		return "MEMBER"
	case level >= 30:
		return "COLLABORATOR"
	}
	return ""
}

// mr is a merge request as webhooks and the API show it.
type mr struct {
	IID             int                 `json:"iid"`
	Title           string              `json:"title"`
	Description     string              `json:"description"`
	Draft           bool                `json:"draft"`
	WIP             bool                `json:"work_in_progress"` // GitLab before 14
	State           string              `json:"state"`
	URL             string              `json:"url"`     // webhooks
	WebURL          string              `json:"web_url"` // the API
	SHA             string              `json:"sha"`
	LastCommit      struct{ ID string } `json:"last_commit"`
	SourceBranch    string              `json:"source_branch"`
	TargetBranch    string              `json:"target_branch"`
	SourceProjectID int64               `json:"source_project_id"`
	HasConflicts    bool                `json:"has_conflicts"`
	Created         string              `json:"created_at"`
	Author          struct {
		ID       int64  `json:"id"`
		Username string `json:"username"` // the API's: webhooks have the id only
	} `json:"author"`
	DiffRefs *struct {
		Base  string `json:"base_sha"`
		Start string `json:"start_sha"`
		Head  string `json:"head_sha"`
	} `json:"diff_refs"`
}

// fill sets the event's PullRequest from m.
func (m *mr) fill(e *forge.Event) {
	p := &e.PullRequest
	p.Number, p.Title, p.Body, p.Draft = m.IID, m.Title, m.Description, m.Draft || m.WIP
	p.State = m.State
	if m.State == "opened" {
		p.State = "open"
	}
	p.HTMLURL = cmp.Or(m.WebURL, m.URL)
	p.Head.SHA, p.Head.Ref, p.Head.Repo.ID = cmp.Or(m.SHA, m.LastCommit.ID), m.SourceBranch, m.SourceProjectID
	p.Base.Ref = m.TargetBranch
	p.User.Login = cmp.Or(m.Author.Username, p.User.Login)
	if t, err := time.Parse(time.RFC3339, m.Created); err == nil {
		p.CreatedAt = t
	} else if t, err := time.Parse("2006-01-02 15:04:05 MST", m.Created); err == nil {
		p.CreatedAt = t
	}
	if m.DiffRefs != nil {
		p.Base.SHA = m.DiffRefs.Start // the target branch the diff is against
	}
	p.Base.SHA = cmp.Or(p.Base.SHA, m.TargetBranch)
	mergeable := !m.HasConflicts
	p.Mergeable = &mergeable
}

// Parse checks X-Gitlab-Token and reads merge request and note events.
func (h *Hub) Parse(hd http.Header, body []byte) (*forge.Event, error) {
	if subtle.ConstantTimeCompare([]byte(hd.Get("X-Gitlab-Token")), []byte(h.secret)) != 1 {
		return nil, forge.ErrSignature
	}
	var w struct {
		Kind string `json:"object_kind"`
		User struct {
			ID       int64  `json:"id"`
			Username string `json:"username"`
		} `json:"user"`
		Project struct {
			ID       int64  `json:"id"`
			Path     string `json:"path_with_namespace"`
			CloneURL string `json:"git_http_url"`
			Default  string `json:"default_branch"`
			Level    *int   `json:"visibility_level"` // 0 private, 10 internal, 20 public
			Vis      string `json:"visibility"`
		} `json:"project"`
		Attrs   json.RawMessage `json:"object_attributes"`
		MR      mr              `json:"merge_request"`
		Changes struct {
			Draft  *struct{ Previous, Current bool } `json:"draft"`
			Target *struct{ Previous string }        `json:"target_branch"`
		} `json:"changes"`
	}
	if err := json.Unmarshal(body, &w); err != nil {
		return nil, err
	}
	e := &forge.Event{Forge: "gitlab"}
	e.Repository.ID, e.Repository.FullName, e.Repository.CloneURL = w.Project.ID, w.Project.Path, w.Project.CloneURL
	e.Repository.DefaultBranch = w.Project.Default
	e.Repository.Visibility = "public" // unknown too: only a payload that says private makes it so
	if w.Project.Level != nil && *w.Project.Level == 0 || w.Project.Vis == "private" {
		e.Repository.Visibility = "private"
	}
	e.Sender.Login = w.User.Username
	switch w.Kind {
	case "merge_request":
		var a struct {
			mr
			Action string `json:"action"`
			OldRev string `json:"oldrev"`
		}
		if err := json.Unmarshal(w.Attrs, &a); err != nil {
			return nil, err
		}
		a.fill(e)
		e.Kind = "pull_request"
		d := w.Changes.Draft
		switch {
		case a.Action == "open":
			e.Action = "opened"
		case a.Action == "reopen":
			e.Action = "reopened"
		case a.Action == "close" || a.Action == "merge":
			e.Action = "closed"
		case a.Action == "update" && w.Changes.Target != nil: // retargeted, maybe pushed too: as GitHub's edited base, a full review
			e.Action, e.Changes.Base.Ref.From = "edited", w.Changes.Target.Previous
		case a.Action == "update" && a.OldRev != "": // a push
			e.Action = "synchronize"
		case a.Action == "update" && d != nil && d.Previous && !d.Current:
			e.Action = "ready_for_review"
		case a.Action == "update" && d != nil && !d.Previous && d.Current:
			e.Action = "converted_to_draft"
		default: // title, labels, approvals: nothing to review
			return nil, nil
		}
		return e, nil
	case "note":
		var a struct {
			ID           int64  `json:"id"`
			Note         string `json:"note"`
			NoteableType string `json:"noteable_type"`
			Type         string `json:"type"` // DiffNote, DiscussionNote; "" for a top-level comment
			Discussion   string `json:"discussion_id"`
			Action       string `json:"action"` // create, update; "" before GitLab 15
			AuthorID     int64  `json:"author_id"`
			Position     *struct {
				NewPath string `json:"new_path"`
			} `json:"position"`
		}
		if err := json.Unmarshal(w.Attrs, &a); err != nil {
			return nil, err
		}
		if a.NoteableType != "MergeRequest" || a.Action == "update" && a.AuthorID != BotID {
			return nil, nil // of the edits only ours count: a maintainer may have ticked the walkthrough's box
		}
		w.MR.fill(e)
		e.Kind, e.Action = "pull_request_review_comment", "created"
		if a.Type == "" {
			e.Kind = "issue_comment"
			e.Issue.Number, e.Issue.PullRequest = w.MR.IID, &struct{}{}
		}
		c := &e.Comment
		c.ID, c.Body, c.Discussion, c.User.Login = a.ID, a.Note, a.Discussion, w.User.Username
		if a.Position != nil {
			c.Path = a.Position.NewPath
		}
		if a.Action == "update" {
			// The event's user is the note's author, us, not who edited it: the server goes by the ticked box
			// (forge.AgainTicked), which only maintainers can tick and our renders never do.
			e.Action, e.Sender.Login, c.User.Login, c.User.Type, c.Ours = "edited", "", Bot, "Bot", true
			return e, nil
		}
		c.Ours = w.User.Username == Bot || alias(w.User.Username)
		if c.Ours || otherBot.MatchString(w.User.Username) {
			c.User.Type = "Bot"
			return e, nil
		}
		if a.Type == "" && !strings.Contains(strings.ToLower(a.Note), "@"+strings.ToLower(Bot)) {
			return e, nil // not for us: no API calls
		}
		project := fmt.Sprintf("/projects/%d", w.Project.ID)
		level, err := access(project, w.User.ID)
		if err != nil {
			return nil, err
		}
		c.AuthorAssociation = association(level)
		if a.Type != "" { // the server answers replies in threads: InReplyTo is the thread's first note
			ns, err := discussion(project, w.MR.IID, a.Discussion)
			if err != nil {
				return nil, err
			}
			if len(ns) > 0 && ns[0].ID != a.ID {
				c.InReplyTo = ns[0].ID
			}
		}
		return e, nil
	}
	return nil, nil
}

type note struct {
	ID         int64  `json:"id"`
	Body       string `json:"body"`
	System     bool   `json:"system"`
	Resolved   bool   `json:"resolved"`
	Resolvable bool   `json:"resolvable"` // false for a note of its own: only a thread can be resolved
	Created    string `json:"created_at"`
	Updated    string `json:"updated_at"` // resolving the thread moves it too: then chat may answer twice, not never
	Author     struct {
		Username string `json:"username"`
	} `json:"author"`
	Position *struct {
		NewPath string `json:"new_path"`
		NewLine int    `json:"new_line"`
	} `json:"position"`
}

func (n note) forge() forge.Note {
	a := alias(n.Author.Username)
	return forge.Note{ID: n.ID, Login: n.Author.Username, Body: n.Body, Ours: n.Author.Username == Bot || a, Alias: a, Edited: n.Updated != n.Created}
}

func discussion(project string, iid int, id string) ([]note, error) {
	var d struct {
		Notes []note `json:"notes"`
	}
	err := call("GET", fmt.Sprintf("%s/merge_requests/%d/discussions/%s", project, iid, url.PathEscape(id)), nil, &d)
	return d.Notes, err
}

var hunkStart = regexp.MustCompile(`^@@ -(\d+)(?:,\d+)? \+(\d+)`)

type old struct {
	path string
	line int // 0 for an added line
}

// olds maps each "path:line" of the diff's new side to the old path and, for an unchanged line, its old line: a
// GitLab position needs both on an unchanged line.
func olds(raw string) map[string]old {
	m := map[string]old{}
	from, file, o, n, hunk := "", "", 0, 0, false
	for _, l := range strings.Split(raw, "\n") {
		switch {
		case strings.HasPrefix(l, "diff --git "):
			from, file, hunk = "", "", false
		case !hunk && strings.HasPrefix(l, "--- a/"):
			from = l[6:]
		case !hunk && strings.HasPrefix(l, "+++ b/"):
			file = l[6:]
		case strings.HasPrefix(l, "@@"):
			hunk = true
			if s := hunkStart.FindStringSubmatch(l); s != nil {
				o, _ = strconv.Atoi(s[1])
				n, _ = strconv.Atoi(s[2])
			}
		case !hunk || file == "":
		case strings.HasPrefix(l, "+"):
			m[fmt.Sprintf("%s:%d", file, n)] = old{cmp.Or(from, file), 0}
			n++
		case strings.HasPrefix(l, "-"):
			o++
		case strings.HasPrefix(l, " "):
			m[fmt.Sprintf("%s:%d", file, n)] = old{cmp.Or(from, file), o}
			o++
			n++
		}
	}
	return m
}

// inert escapes each line that would run as a quick action (/merge, /approve) with the bot's rights: a finding's
// text comes from the PR's untrusted code. Every such line, fenced or not: guessing what GitLab's markdown parser
// calls a code block is how one slips through. discuss keeps them out of a suggestion, which must stay as written.
// It also escapes the "$" of prose, see dollars.
func inert(body string) string {
	lines := strings.Split(body, "\n")
	fence, para := "", -1    // para: the first line of the prose paragraph dollars hasn't seen yet
	prose := func(end int) { // dollars sees a paragraph at once: a code span can cross its lines
		if para >= 0 {
			copy(lines[para:], strings.Split(dollars(strings.Join(lines[para:end], "\n")), "\n"))
			para = -1
		}
	}
	for i, l := range lines {
		t, indent := content(l)
		switch {
		case fence != "":
			if indent < 4 && len(t) >= len(fence) && strings.Trim(strings.TrimRight(t, " \r"), fence[:1]) == "" {
				fence = ""
			}
		case indent < 4 && (strings.HasPrefix(t, "```") || strings.HasPrefix(t, "~~~")):
			prose(i)
			fence = t[:run(t)]
		case indent >= 4 || strings.TrimSpace(t) == "": // indented code, or the blank line ending a paragraph
			prose(i)
		case para < 0:
			para = i
		}
	}
	prose(len(lines))
	for i, l := range lines {
		if command(l) {
			lines[i] = `\` + l
		}
	}
	return strings.Join(lines, "\n")
}

// content is l after its blockquote ">"s and a list item's marker ("-", "1."), and how far that is indented, a tab as 4: a
// fence opens or closes only under 4, and 4 make indented code. A list nested twice reads as code: its "$" stay.
func content(l string) (string, int) {
	for {
		t := strings.TrimLeft(l, " ")
		switch {
		case len(l)-len(t) < 4 && strings.HasPrefix(t, ">"):
			l = strings.TrimPrefix(t[1:], " ")
		case len(l)-len(t) < 4 && len(t) > 1 && strings.Contains("-*+", t[:1]) && t[1] == ' ':
			l = t[2:]
		case len(l)-len(t) < 4 && ordered(t) > 0:
			l = t[ordered(t):]
		default:
			if strings.HasPrefix(t, "\t") || len(l)-len(t) >= 4 {
				return t, 4
			}
			return t, len(l) - len(t)
		}
	}
}

// tag is where the HTML tag starting at l[i] ends, past its ">": one in a quoted attribute doesn't end it. i+1 for
// a "<" no ">" closes, which is text.
func tag(l string, i int) int {
	var quote byte
	for j := i + 1; j < len(l); j++ {
		switch c := l[j]; {
		case quote != 0:
			if c == quote {
				quote = 0
			}
		case c == '"' || c == '\'':
			quote = c
		case c == '>':
			return j + 1
		}
	}
	return i + 1
}

// ordered is the length of an ordered list item's marker at the start of t ("1. ", "12) "), 0 for none.
func ordered(t string) int {
	n := len(t) - len(strings.TrimLeft(t, "0123456789"))
	if n == 0 || n > 9 || len(t) < n+2 || !strings.Contains(".)", t[n:n+1]) || t[n+1] != ' ' {
		return 0
	}
	return n + 2
}

// dollars escapes each "$" of prose outside its code spans and HTML tags: GitLab sets what stands between two as a
// formula, and a path like routes/legal.$page.tsx named twice has two. One already escaped stays. A "\" in a tag
// would land in its attribute, a link's URL. Code keeps its "$": what inert takes for code, rightly or not, isn't
// passed, so a suggestion stays as written.
func dollars(l string) string {
	if !strings.Contains(l, "$") {
		return l
	}
	var b strings.Builder
	for i := 0; i < len(l); {
		end := i + 1
		switch c := l[i]; {
		case c == '\\':
			end = min(i+2, len(l))
		case c == '`':
			n := run(l[i:])
			end = i + n
			for j := end; j < len(l); { // the span closes at a run as long as the one that opened it
				if l[j] != '`' {
					j++
					continue
				}
				m := run(l[j:])
				if j += m; m == n {
					end = j
					break
				}
			}
		case c == '<' && i+1 < len(l) && (l[i+1] == '/' || l[i+1] == '!' || unicode.IsLetter(rune(l[i+1]))):
			end = tag(l, i)
		case c == '$':
			b.WriteByte('\\')
		}
		b.WriteString(l[i:end])
		i = end
	}
	return b.String()
}

// run is how often s repeats its first byte at its start.
func run(s string) int { return len(s) - len(strings.TrimLeft(s, s[:1])) }

// command is a line GitLab could read as a quick action: "/" and a name at its start, once it drops "\r".
// "//" and "/*" start no command, they are code comments.
func command(l string) bool {
	l = strings.ReplaceAll(l, "\r", "")
	return strings.HasPrefix(l, "/") && !strings.HasPrefix(l, "//") && !strings.HasPrefix(l, "/*")
}
