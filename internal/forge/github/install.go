package github

import (
	"cmp"
	"crypto/rand"
	"crypto/subtle"
	"diffharbor/internal/proc"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"io/fs"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
)

// WebURL is GitHub's web host, where the manifest flow and the install page are; a var for tests.
var WebURL = "https://github.com"

// appFile is the App the manifest flow created, in DATA_DIR: the image keeps it root's (0700), the file is 0600.
func appFile() string { return filepath.Join(proc.DataDir, "github-app.json") }

type storedApp struct {
	ID            int64  `json:"id"`
	Slug          string `json:"slug"`
	PEM           string `json:"pem"`
	WebhookSecret string `json:"webhook_secret"`
}

// OrStored is c when it has a key (the env wins), else the App the manifest flow stored, else c.
func (c Config) OrStored() (Config, error) {
	if c.KeyB64 != "" {
		return c, nil
	}
	b, err := os.ReadFile(appFile())
	if errors.Is(err, fs.ErrNotExist) {
		return c, nil
	}
	var a storedApp
	if err == nil {
		err = json.Unmarshal(b, &a)
	}
	if err != nil {
		return c, fmt.Errorf("%s: %w", appFile(), err)
	}
	return Config{AppID: strconv.FormatInt(a.ID, 10), KeyB64: base64.StdEncoding.EncodeToString([]byte(a.PEM)), Secret: a.WebhookSecret}, nil
}

// convert trades the manifest flow's code for the new App and stores it, never over one stored before.
func convert(code string) (slug string, err error) {
	// before the exchange: a code is good for an hour, the callback can be retried once the directory is fixed
	if err := os.MkdirAll(filepath.Dir(appFile()), 0o700); err != nil {
		return "", err
	}
	var a storedApp
	if err := Call("POST", "/app-manifests/"+url.PathEscape(code)+"/conversions", "", nil, &a); err != nil {
		return "", err
	}
	if a.ID == 0 || a.PEM == "" || a.WebhookSecret == "" || a.Slug == "" {
		return "", errors.New("GitHub's answer has no App")
	}
	b, _ := json.Marshal(a)
	f, err := os.OpenFile(appFile(), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return "", err
	}
	if _, err = f.Write(b); err == nil {
		err = f.Sync()
	}
	if err = cmp.Or(err, f.Close()); err != nil {
		_ = os.Remove(appFile())
		return "", err
	}
	return a.Slug, nil
}

// manifest is the App the button creates: the permissions and events of docs/src/content/docs/host/github.md.
func manifest(base, host string) string {
	b, _ := json.Marshal(map[string]any{
		"name":            truncName("DiffHarbor " + host),
		"url":             "https://marcomaiermm.github.io/DiffHarbor/",
		"hook_attributes": map[string]any{"url": base + "/webhook/github", "active": true},
		"redirect_url":    base + "/install/github/callback",
		"public":          false,
		"default_permissions": map[string]string{
			"contents": "write", "pull_requests": "write", "statuses": "write", "issues": "write",
			"metadata": "read", "checks": "read", "actions": "read",
		},
		"default_events": []string{"pull_request", "pull_request_review_comment", "issue_comment"},
	})
	return string(b)
}

// truncName keeps an App name within GitHub's 34 characters.
func truncName(s string) string {
	if r := []rune(s); len(r) > 34 {
		return string(r[:34])
	}
	return s
}

// Installer serves GET /install/github: without an App, a button that creates one from the manifest (with the setup
// token the log prints), then GitHub's install page, where the repos are picked. created runs once the App is stored.
type Installer struct {
	mu      sync.Mutex
	token   string // guards the creation; "" once an App exists
	slug    string // the App's, once there is one
	created func()
}

// NewInstaller is the installer for the App slug, "" when there is none yet: then it makes the setup token and logs
// the link.
func NewInstaller(slug string, created func()) *Installer {
	in := &Installer{slug: slug, created: created}
	if slug == "" {
		in.token = rand.Text()
		log.Printf("no GitHub App: open https://<host>/install/github?token=%s to create one", in.token)
	}
	return in
}

var page = template.Must(template.New("").Parse(`<!doctype html>
<meta charset="utf-8"><meta name="viewport" content="width=device-width">
<title>Create the GitHub App</title>
<body style="font:16px system-ui,sans-serif;max-width:36em;margin:3em auto;padding:0 1em">
<h1>DiffHarbor</h1>
<p>Creates a private GitHub App{{if .Org}} for the organization <b>{{.Org}}</b>{{else}} on your account (<code>?org=&lt;name&gt;</code> for an organization){{end}}.
GitHub sends its webhooks to <code>{{.Hook}}</code>: GitHub must reach that address.</p>
{{if .Plain}}<p><b>That address is http:</b> the webhooks would go unencrypted. Open this page over https, or have your proxy set <code>X-Forwarded-Proto</code>.</p>
{{end}}<form method="post" action="{{.Action}}">
<input type="hidden" name="manifest" value="{{.Manifest}}">
<button style="font:inherit;padding:.5em 1em">Create the GitHub App</button>
</form>
<p>Then GitHub asks which repos it may review.</p>`))

func (in *Installer) installURL() string {
	return WebURL + "/apps/" + url.PathEscape(in.slug) + "/installations/new"
}

// ok is whether r carries the setup token as key; the caller holds mu.
func (in *Installer) ok(r *http.Request, key string) bool {
	return in.token != "" && subtle.ConstantTimeCompare([]byte(r.URL.Query().Get(key)), []byte(in.token)) == 1
}

// Page is GET /install/github.
func (in *Installer) Page(w http.ResponseWriter, r *http.Request) {
	in.mu.Lock()
	defer in.mu.Unlock()
	if in.slug != "" {
		http.Redirect(w, r, in.installURL(), http.StatusSeeOther)
		return
	}
	if !in.ok(r, "token") {
		http.Error(w, "Open the link with the setup token that the server's log prints at start.", http.StatusForbidden)
		return
	}
	scheme, host := cmp.Or(forwarded(r, "X-Forwarded-Proto"), "http"), cmp.Or(forwarded(r, "X-Forwarded-Host"), r.Host)
	base := scheme + "://" + host
	org := r.URL.Query().Get("org")
	action := WebURL + "/settings/apps/new"
	if org != "" {
		action = WebURL + "/organizations/" + url.PathEscape(org) + "/settings/apps/new"
	}
	// the token is in this page's URL: no Referer takes it along, the form goes only to GitHub
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; frame-ancestors 'none'; form-action "+WebURL)
	// state comes back to the callback: only who has the token can store an App
	_ = page.Execute(w, map[string]any{
		"Org": org, "Hook": base + "/webhook/github", "Manifest": manifest(base, host),
		"Action": action + "?state=" + url.QueryEscape(in.token), "Plain": scheme == "http" && !local(host),
	})
}

// forwarded is the first value of a proxy's header: a chain of proxies appends theirs.
func forwarded(r *http.Request, name string) string {
	v, _, _ := strings.Cut(r.Header.Get(name), ",")
	return strings.TrimSpace(v)
}

// local is whether host (with or without port) is this machine, where http is fine.
func local(host string) bool {
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	ip := net.ParseIP(strings.Trim(host, "[]"))
	return host == "localhost" || ip != nil && ip.IsLoopback()
}

// Callback is GET /install/github/callback: GitHub's redirect with the new App's code.
func (in *Installer) Callback(w http.ResponseWriter, r *http.Request) {
	in.mu.Lock()
	defer in.mu.Unlock()
	if in.slug != "" {
		http.Redirect(w, r, in.installURL(), http.StatusSeeOther)
		return
	}
	if !in.ok(r, "state") {
		http.Error(w, "wrong or missing state", http.StatusForbidden)
		return
	}
	slug, err := convert(r.URL.Query().Get("code"))
	if err != nil {
		log.Println("creating the GitHub App:", err)
		http.Error(w, "creating the GitHub App: "+err.Error(), http.StatusBadGateway)
		return
	}
	in.slug, in.token = slug, ""
	log.Printf("GitHub App %s stored in %s", slug, appFile())
	http.Redirect(w, r, in.installURL(), http.StatusSeeOther)
	if in.created != nil {
		go in.created()
	}
}
