// Package forgejo is the Forgejo side of the bot: a bot user's token, REST API v1, pull request webhooks, commit
// status, a review for the findings and an issue comment for the walkthrough. Its API and webhooks are shaped
// like GitHub's, its review threads like nobody's: a reply joins the review of the comment it answers.
package forgejo

import (
	"bytes"
	"cmp"
	"crypto/hmac"
	"crypto/sha256"
	"diffharbor/internal/forge"
	"diffharbor/internal/text"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

// fetches is how many calls of one list run at once (conversations, Others): more would load a busy host further.
const fetches = 4

var (
	// APIURL is FORGEJO_URL's REST API.
	APIURL = "https://codeberg.org/api/v1"
	// Bot is the token's user: @Bot in a PR comment talks to the bot.
	Bot              string
	token, readToken string
	client           = &http.Client{Timeout: time.Minute}
	errNotFound      = fmt.Errorf("not found: %w", fs.ErrNotExist)
)

// Hub takes Forgejo's webhooks.
type Hub struct{ secret string }

// Config is the bot user: FORGEJO_URL, FORGEJO_TOKEN, FORGEJO_READ_TOKEN and FORGEJO_WEBHOOK_SECRET.
type Config struct{ URL, Token, ReadToken, Secret string }

// Setup checks cfg and learns the bot's login. ok is false when no FORGEJO_TOKEN is set.
func Setup(cfg Config) (h *Hub, ok bool, err error) {
	if cfg.Token == "" {
		return nil, false, nil
	}
	if cfg.Secret == "" {
		return nil, true, errors.New("FORGEJO_WEBHOOK_SECRET is empty")
	}
	h, err = Login(cfg)
	return h, true, err
}

// Login is Setup without the webhook secret: a CI job gets no webhooks.
func Login(cfg Config) (*Hub, error) {
	token, readToken = cfg.Token, cfg.ReadToken // no read token: git fetches with token, which stays in the vault too
	APIURL = strings.TrimSuffix(cmp.Or(cfg.URL, "https://codeberg.org"), "/") + "/api/v1"
	var u struct {
		Login string `json:"login"`
	}
	if err := call("GET", "/user", nil, &u); err != nil || u.Login == "" {
		return nil, fmt.Errorf("forgejo GET /user: %w", err)
	}
	Bot = u.Login
	return &Hub{cfg.Secret}, nil
}

// Bot is the token user's login.
func (*Hub) Bot() string { return Bot }

// ours reports whether login is the bot's. Forgejo logins ignore case, and an admin may change the case of ours
// after Login read it: an exact match would then miss every comment we posted.
func ours(login string) bool { return strings.EqualFold(login, Bot) }

// Boxes is true: Forgejo lets whoever may write to the repo edit our comment, so tick its box.
func (*Hub) Boxes() bool { return true }

// Instance is FORGEJO_URL's host and path.
func (*Hub) Instance() string {
	u, _ := url.Parse(APIURL)
	return u.Host + strings.TrimSuffix(u.Path, "/api/v1")
}

type apiError struct {
	status int
	msg    string
}

func (e *apiError) Error() string { return e.msg }

// Is matches forge.ErrDenied when Forgejo refused the token (401, 403).
func (e *apiError) Is(target error) bool {
	return target == forge.ErrDenied && (e.status == http.StatusUnauthorized || e.status == http.StatusForbidden)
}

// do calls the API and returns the body; 204 has none (what GET /issues/comments/<id> answers for a review comment).
func do(method, path string, body any) ([]byte, int, error) {
	var rd io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return nil, 0, err
		}
		rd = bytes.NewReader(b)
	}
	req, err := http.NewRequest(method, APIURL+path, rd)
	if err != nil {
		return nil, 0, err
	}
	req.Header.Set("Authorization", "token "+token)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "diffharbor")
	res, err := forge.Send(client, req)
	if err != nil {
		return nil, 0, err
	}
	defer res.Body.Close()
	b, err := io.ReadAll(res.Body)
	if err != nil {
		return nil, 0, err
	}
	if res.StatusCode == http.StatusNotFound {
		return nil, res.StatusCode, fmt.Errorf("%s %s: %w", method, path, errNotFound)
	}
	if res.StatusCode < 200 || res.StatusCode > 299 {
		return nil, res.StatusCode, &apiError{res.StatusCode, fmt.Sprintf("%s %s: %d %s", method, path, res.StatusCode, text.Truncate(string(b), 300))}
	}
	return b, res.StatusCode, nil
}

// call calls the API with JSON in and out (out may be nil).
func call(method, path string, body, out any) error {
	b, _, err := do(method, path, body)
	if err != nil || out == nil || len(b) == 0 {
		return err
	}
	if err := json.Unmarshal(b, out); err != nil { // its text only: an answer's broken JSON isn't a payload's, which no resend mends
		return fmt.Errorf("%s %s: answer: %s", method, path, err.Error())
	}
	return nil
}

// all GETs every page of a list (path with a query), 50 a page, at most 30 pages.
func all[T any](path string) ([]T, error) {
	out, cut, err := paged[T](path)
	if err == nil && cut { // a partial list would miss a thread, a member
		err = fmt.Errorf("GET %s: more than 30 pages", path)
	}
	return out, err
}

// list GETs a list the API doesn't page: page and limit would return all of it again.
func list[T any](path string) ([]T, error) {
	var out []T
	return out, call("GET", path, nil, &out)
}

// paged is all that says whether it stopped with pages left instead of failing.
func paged[T any](path string) ([]T, bool, error) {
	var out []T
	for page := 1; page <= 30; page++ {
		var p []T
		if err := call("GET", fmt.Sprintf("%s&limit=50&page=%d", path, page), nil, &p); err != nil {
			return nil, false, err
		}
		if out = append(out, p...); len(p) < 50 {
			return out, false, nil
		}
	}
	return out, true, nil
}

func verify(secret string, body []byte, sig string) bool {
	m := hmac.New(sha256.New, []byte(secret))
	m.Write(body)
	return hmac.Equal([]byte(sig), []byte(hex.EncodeToString(m.Sum(nil))))
}

// Parse checks X-Forgejo-Signature and reads pull request and comment events. Its payloads are GitHub's shape
// with Forgejo's names: the event, its actions, a draft, a base change and a review comment's thread are read here.
func (h *Hub) Parse(hd http.Header, body []byte) (*forge.Event, error) {
	if !verify(h.secret, body, cmp.Or(hd.Get("X-Forgejo-Signature"), hd.Get("X-Gitea-Signature"))) {
		return nil, forge.ErrSignature
	}
	return Read(cmp.Or(hd.Get("X-Forgejo-Event"), hd.Get("X-Gitea-Event")), body)
}

// Read reads a webhook's payload of event kind, or a Forgejo Actions run's (diffharbor ci).
func Read(kind string, body []byte) (*forge.Event, error) {
	if kind != "pull_request" && kind != "issue_comment" {
		return nil, nil // a review's own event names no comment: its replies come as issue_comment
	}
	e := &forge.Event{Kind: kind, Forge: "forgejo"}
	var w struct { // what Forgejo names its own way
		Repo struct {
			Private  bool `json:"private"`
			Internal bool `json:"internal"`
		} `json:"repository"`
		IsPull  bool `json:"is_pull"`
		Comment struct {
			User struct {
				Bot bool `json:"is_bot"`
			} `json:"user"`
		} `json:"comment"`
		Sender struct {
			Bot bool `json:"is_bot"`
		} `json:"sender"`
		PR struct {
			User struct {
				Bot bool `json:"is_bot"`
			} `json:"user"`
		} `json:"pull_request"`
		Changes struct {
			Title *struct{ From string } `json:"title"`
			Ref   *struct{ From string } `json:"ref"` // the base branch
		} `json:"changes"`
	}
	if err := json.Unmarshal(body, e); err != nil {
		return nil, err
	}
	if err := json.Unmarshal(body, &w); err != nil {
		return nil, err
	}
	e.PullRequest.Mergeable = nil // false while Forgejo still checks it: nothing to tell from
	e.PullRequest.User.Type, e.Comment.User.Type, e.Sender.Type = bot(w.PR.User.Bot), bot(w.Comment.User.Bot), bot(w.Sender.Bot)
	e.Repository.Visibility = "public"
	switch {
	case w.Repo.Private:
		e.Repository.Visibility = "private"
	case w.Repo.Internal:
		e.Repository.Visibility = "internal"
	}
	if kind == "pull_request" {
		switch a := e.Action; {
		case a == "opened" || a == "reopened" || a == "closed":
		case a == "synchronized":
			e.Action = "synchronize"
		case a == "edited" && w.Changes.Ref != nil:
			e.Changes.Base.Ref.From = w.Changes.Ref.From
		case a == "edited" && w.Changes.Title != nil && wip(w.Changes.Title.From) && !e.PullRequest.Draft:
			e.Action = "ready_for_review"
		case a == "edited" && w.Changes.Title != nil && !wip(w.Changes.Title.From) && e.PullRequest.Draft:
			e.Action = "converted_to_draft"
		default: // title, labels, reviewers: nothing to review
			return nil, nil
		}
		return e, nil
	}
	if !w.IsPull || e.Action != "created" && e.Action != "edited" {
		return nil, nil
	}
	e.PullRequest.Number = e.Issue.Number // a comment's payload names no pull_request, a thread reply's job needs it
	c := &e.Comment
	if c.Ours = ours(c.User.Login); c.Ours {
		c.User.Type = "Bot"
		return e, nil
	}
	if e.Action == "edited" || c.User.Type == "Bot" { // a person's edit, another bot: chat answers neither
		return e, nil
	}
	pr := e.Issue.Number
	repo := "/repos/" + e.Repository.FullName
	// a reply in a review thread comes as an issue comment, which the issue's comments API doesn't know
	_, status, err := do("GET", fmt.Sprintf("%s/issues/comments/%d", repo, c.ID), nil)
	if err != nil {
		return nil, err
	}
	if status == http.StatusNoContent {
		ts, err := conversations(repo, pr)
		if err != nil {
			return nil, err
		}
		for _, t := range ts {
			for i, n := range t.comments {
				if n.ID == c.ID {
					e.Kind, c.Path, c.Discussion = "pull_request_review_comment", t.path, t.id()
					if i > 0 {
						c.InReplyTo = t.comments[0].ID
					}
				}
			}
		}
		if e.Kind != "pull_request_review_comment" {
			return nil, fmt.Errorf("comment %d: in no review of %s#%d", c.ID, e.Repository.FullName, pr)
		}
	} else if !strings.Contains(strings.ToLower(c.Body), "@"+strings.ToLower(Bot)) {
		return e, nil // not for us: no more calls
	}
	perm, err := permission(repo, c.User.Login)
	if err != nil {
		return nil, err
	}
	c.AuthorAssociation = map[string]string{"owner": "OWNER", "admin": "MEMBER", "write": "COLLABORATOR"}[perm]
	return e, nil
}

// bot is a Forgejo user's is_bot as GitHub's user type.
func bot(isBot bool) string {
	if isBot {
		return "Bot"
	}
	return ""
}

// wip is a title Forgejo takes for a draft, by its default WORK_IN_PROGRESS_PREFIXES.
func wip(title string) bool {
	t := strings.ToUpper(strings.TrimSpace(title))
	return strings.HasPrefix(t, "WIP:") || strings.HasPrefix(t, "[WIP]")
}

// permission is login's permission on the repo: owner, admin, write, read; "" for none. Only a repo admin may read
// another user's. Denied, it falls back to what the bot may read: the owner, and on a user's repo its assignees, who
// may write there. An org's assignees include read-only teams, so there only the owner counts.
func permission(repo, login string) (string, error) {
	var p struct {
		Permission string `json:"permission"`
	}
	err := call("GET", fmt.Sprintf("%s/collaborators/%s/permission", repo, url.PathEscape(login)), nil, &p)
	owner, _, _ := strings.Cut(strings.TrimPrefix(repo, "/repos/"), "/")
	switch {
	case errors.Is(err, errNotFound):
		return "", nil
	case !errors.Is(err, forge.ErrDenied):
		return p.Permission, err
	case strings.EqualFold(owner, login):
		return "owner", nil
	}
	// only the teams API tells a user's repo for sure (405); /orgs/<owner> is 404 for a private org the bot isn't in
	switch err := call("GET", repo+"/teams", nil, nil); {
	case err == nil:
		return "", nil // an org's repo
	case !userRepo(err):
		return "", err
	}
	us, err := list[struct {
		Login string `json:"login"`
	}](repo + "/assignees")
	if err != nil {
		return "", err
	}
	for _, u := range us {
		if strings.EqualFold(u.Login, login) {
			return "write", nil
		}
	}
	return "", nil
}

// comment is a review comment, the first of a thread or a reply in it.
type comment struct {
	ID       int64  `json:"id"`
	Type     string `json:"type"` // in a timeline: "comment", "review", …
	Body     string `json:"body"`
	Path     string `json:"path"`
	Position int    `json:"position"`          // its line on the new side
	Original int    `json:"original_position"` // on the old side, for one there
	Review   int64  `json:"pull_request_review_id"`
	DiffHunk string `json:"diff_hunk"`
	Created  string `json:"created_at"`
	Updated  string `json:"updated_at"`
	User     struct {
		Login string `json:"login"`
	} `json:"user"`
	Resolver *struct {
		Login string `json:"login"`
	} `json:"resolver"`
}

func (c comment) note() forge.Note {
	return forge.Note{ID: c.ID, Login: c.User.Login, Body: c.Body, Ours: ours(c.User.Login), Edited: c.Updated != c.Created}
}

// conversation is a review thread: the comments of one review on one line, where a reply joins its first comment.
type conversation struct {
	review   int64
	path     string
	line     int // negative on the old side
	comments []comment
}

// id names the thread for forge.Thread.ID and Event.Comment.Discussion: review, line and path.
func (t conversation) id() string { return fmt.Sprintf("%d:%d:%s", t.review, t.line, t.path) }

// conversations are the PR's review threads, in the order they started. A review's comments come one call each:
// GitHub has no review threads in REST either. On a busy host each takes seconds: fetches of them run at once.
func conversations(repo string, n int) ([]conversation, error) {
	rs, err := all[struct {
		ID       int64 `json:"id"`
		Comments int   `json:"comments_count"`
	}](fmt.Sprintf("%s/pulls/%d/reviews?", repo, n))
	if err != nil {
		return nil, err
	}
	css, errs := make([][]comment, len(rs)), make([]error, len(rs))
	slots := make(chan struct{}, fetches)
	var wg sync.WaitGroup
	for i, r := range rs {
		if r.Comments == 0 {
			continue
		}
		wg.Go(func() {
			slots <- struct{}{}
			defer func() { <-slots }()
			errs[i] = call("GET", fmt.Sprintf("%s/pulls/%d/reviews/%d/comments", repo, n, r.ID), nil, &css[i])
		})
	}
	wg.Wait()
	var ts []conversation
	for i, r := range rs {
		if errs[i] != nil { // the first in order: what one call after the other returned
			return nil, errs[i]
		}
		at := map[string]int{}
		for _, c := range css[i] {
			line := cmp.Or(c.Position, -c.Original) // a thread on the old side: its line, negative
			k := fmt.Sprintf("%d:%s", line, c.Path)
			if i, ok := at[k]; ok {
				ts[i].comments = append(ts[i].comments, c)
				continue
			}
			at[k] = len(ts)
			ts = append(ts, conversation{r.ID, c.Path, line, []comment{c}})
		}
	}
	return ts, nil
}
