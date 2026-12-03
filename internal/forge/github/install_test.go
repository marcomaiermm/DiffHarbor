package github

import (
	"diffharbor/internal/proc"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestManifestFlow(t *testing.T) {
	defer func(d, a, w string) { proc.DataDir, APIURL, WebURL = d, a, w }(proc.DataDir, APIURL, WebURL)
	proc.DataDir, WebURL = filepath.Join(t.TempDir(), "fresh"), "https://gh.test" // convert makes it
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "POST" || r.URL.Path != "/app-manifests/c0de/conversions" || r.Header.Get("Authorization") != "" {
			http.Error(w, "unexpected "+r.Method+" "+r.URL.Path, 400)
			return
		}
		_, _ = w.Write([]byte(`{"id":7,"slug":"dh-test","pem":"PEM","webhook_secret":"whs","client_secret":"no"}`))
	}))
	defer srv.Close()
	APIURL = srv.URL

	created := make(chan struct{})
	in := NewInstaller("", func() { close(created) })
	get := func(h http.HandlerFunc, target string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		r := httptest.NewRequest("GET", target, nil)
		r.Host, r.Header["X-Forwarded-Proto"], r.Header["X-Forwarded-Host"] = "internal:3000", []string{"https, http"}, []string{"dh.example.com"}
		h(w, r)
		return w
	}
	if w := get(in.Page, "/install/github"); w.Code != 403 {
		t.Fatalf("no token: %d", w.Code)
	}
	w := get(in.Page, "/install/github?org=acme&token="+in.token)
	body := w.Body.String()
	for _, want := range []string{`action="https://gh.test/organizations/acme/settings/apps/new?state=` + in.token,
		"https://dh.example.com/webhook/github", "https://dh.example.com/install/github/callback", "pull_request_review_comment"} {
		if !strings.Contains(body, want) {
			t.Fatalf("page lacks %q:\n%s", want, body)
		}
	}
	if strings.Contains(body, "is http") || w.Header().Get("Referrer-Policy") != "no-referrer" ||
		!strings.Contains(w.Header().Get("Content-Security-Policy"), "form-action https://gh.test") {
		t.Fatalf("https page: %v\n%s", w.Header(), body)
	}
	for host, warn := range map[string]bool{"dh.example.com": true, "localhost:3000": false, "127.0.0.1:3000": false, "[::1]:3000": false} {
		w := httptest.NewRecorder()
		r := httptest.NewRequest("GET", "/install/github?token="+in.token, nil)
		r.Host = host
		if in.Page(w, r); strings.Contains(w.Body.String(), "is http") != warn {
			t.Fatalf("%s: http warning should be %v", host, warn)
		}
	}
	if w := get(in.Callback, "/install/github/callback?code=c0de&state=wrong"); w.Code != 403 {
		t.Fatalf("wrong state: %d", w.Code)
	}
	w = get(in.Callback, "/install/github/callback?code=c0de&state="+in.token)
	if loc := w.Header().Get("Location"); w.Code != 303 || loc != "https://gh.test/apps/dh-test/installations/new" {
		t.Fatalf("callback: %d %q %s", w.Code, loc, w.Body)
	}
	<-created
	fi, err := os.Stat(appFile())
	if err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("stored: %v %v", fi, err)
	}
	b, _ := os.ReadFile(appFile())
	var a map[string]any
	if json.Unmarshal(b, &a); a["client_secret"] != nil {
		t.Fatalf("stores more than it needs: %s", b)
	}
	// an App exists: no second one, only the install page
	for _, target := range []string{"/install/github", "/install/github/callback?code=c0de&state=x"} {
		if w := get(in.Page, target); w.Code != 303 {
			t.Fatalf("%s after creation: %d", target, w.Code)
		}
	}
	if _, err := convert("c0de"); err == nil {
		t.Fatal("convert overwrote the stored App")
	}

	// env wins; the file serves when the env has no key
	env := Config{AppID: "1", KeyB64: "ZW52", Secret: "s"}
	if c, err := env.OrStored(); err != nil || c != env {
		t.Fatalf("env: %+v %v", c, err)
	}
	c, err := Config{}.OrStored()
	if err != nil || c.AppID != "7" || c.Secret != "whs" || c.KeyB64 != base64.StdEncoding.EncodeToString([]byte("PEM")) {
		t.Fatalf("stored: %+v %v", c, err)
	}
	os.Remove(appFile())
	if c, err := (Config{}).OrStored(); err != nil || c != (Config{}) {
		t.Fatalf("none: %+v %v", c, err)
	}
}
