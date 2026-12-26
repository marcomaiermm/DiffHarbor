package server

import (
	"context"
	"diffharbor/internal/forge"
	"diffharbor/internal/job"
	core "diffharbor/internal/review"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"
)

// A CLI review waits for the forges' jobs that can start, also when it was queued first; one that can't start (its
// repo runs a job) doesn't hold it up.
func TestSchedulerCLILast(t *testing.T) {
	s := newScheduler(1, 100)
	cli := ev("cli/github.com/o/r", 1, "cli")
	queued(s, cli, ev("b", 1, ""))
	if got := started(s); got != "b#1" {
		t.Fatalf("started %q, want the PR's review", got)
	}
	s.free("b")
	queued(s, ev("b", 2, ""))
	s.busy["b"] = busy{lane: "b", name: "b", pr: "b#9"} // b runs a job: its waiting one can't start
	s.limit = 2
	if got := started(s); got != cli.Key() {
		t.Fatalf("started %q, want the CLI's", got)
	}
}

// cliServer serves the CLI's API with token t and runs a queued job right away.
func cliServer(t *testing.T, tok string) *httptest.Server {
	t.Helper()
	old := cliToken
	cliToken = tok
	t.Cleanup(func() { cliToken = old })
	mux := http.NewServeMux()
	mux.HandleFunc("GET /cli", serveCLIInfo)
	mux.HandleFunc("POST /cli/review", serveCLIReview(func(e *forge.Event) bool {
		go func() { _ = runCLI(context.Background(), e) }()
		return true
	}))
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv
}

// post is POST /cli/review's status code with token tok.
func post(t *testing.T, srv *httptest.Server, tok, query string) int {
	t.Helper()
	code, _ := request(t, srv, tok, query)
	return code
}

// events is the events of POST /cli/review with the right token.
func events(t *testing.T, srv *httptest.Server, query string) []cliEvent {
	t.Helper()
	_, evs := request(t, srv, "secret", query)
	return evs
}

func request(t *testing.T, srv *httptest.Server, tok, query string) (int, []cliEvent) {
	t.Helper()
	req, _ := http.NewRequest(http.MethodPost, srv.URL+"/cli/review?"+query, strings.NewReader("bundle"))
	req.Header.Set("Authorization", "Bearer "+tok)
	resp, err := (&http.Client{Timeout: time.Minute}).Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var evs []cliEvent
	for dec := json.NewDecoder(resp.Body); ; {
		var ev cliEvent
		if dec.Decode(&ev) != nil {
			return resp.StatusCode, evs
		}
		evs = append(evs, ev)
	}
}

// Without the token nothing runs; a bad repo or SHA is a 400. A review streams its steps, then its result or that
// the server needs the history; the bundle and the learnings' names reach the job.
func TestCLIReview(t *testing.T) {
	srv := cliServer(t, "secret")
	sha := strings.Repeat("a", 40)
	ok := "repo=github.com/o/r&base=" + sha + "&head=" + strings.Repeat("b", 40)
	var got job.CLI
	var body string
	reviewCLI = func(_ context.Context, c job.CLI, progress func(string)) (core.Result, job.Carry, string, error) {
		got = c
		b, _ := os.ReadFile(c.Bundle)
		body = string(b)
		progress("checkout")
		if c.Base == sha {
			return core.Result{}, job.Carry{}, "", job.ErrNeedHistory
		}
		return core.Result{Comments: []core.Comment{{Path: "a.go", Title: "Leak"}}}, job.Carry{Patches: map[string]string{"a.go": "1"}}, "1 pass", nil
	}
	t.Cleanup(func() { reviewCLI = job.ReviewCLI })
	forges["github"] = &instanceForge{"api.github.com"}
	t.Cleanup(func() { delete(forges, "github") })

	resp, err := (&http.Client{Timeout: time.Minute}).Get(srv.URL + "/cli")
	if err != nil || resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("GET /cli without the token: %v %v", resp, err)
	}
	resp.Body.Close()
	if code := post(t, srv, "wrong", ok); code != http.StatusUnauthorized {
		t.Fatalf("a wrong token: %s", resp.Status)
	}
	for _, q := range []string{"repo=../x&base=" + sha + "&head=" + sha, "repo=github.com/o/r&base=main&head=" + sha, "repo=h/a/../b&base=" + sha + "&head=" + sha} {
		if code := post(t, srv, "secret", q); code != http.StatusBadRequest {
			t.Fatalf("%s: %d", q, code)
		}
	}
	if code := post(t, srv, "secret", "repo=local/app..backup&base="+sha+"&head="+sha); code == http.StatusBadRequest {
		t.Fatal("a dir named app..backup is a valid repo name")
	}
	evs := events(t, srv, ok)
	if len(evs) != 3 || evs[0].Status != "queued" || evs[1].Status != "checkout" || evs[2].Type != "error" || evs[2].Need != "history" {
		t.Fatalf("events %+v", evs)
	}
	if body != "bundle" || got.ID != "cli:github.com/o/r" || got.Repo != "o/r" || got.Owner != "o" {
		t.Fatalf("job %+v with %q", got, body)
	}
	evs = events(t, srv, strings.Replace(ok, "base="+sha, "base="+strings.Repeat("c", 40), 1))
	if last := evs[len(evs)-1]; last.Type != "result" || last.Stats != "1 pass" || !strings.Contains(string(mustJSON(last.Result)), "Leak") {
		t.Fatalf("events %+v", evs)
	}
}

func mustJSON(v any) []byte { b, _ := json.Marshal(v); return b }

// instanceForge is a forge of an instance, for learnings.
type instanceForge struct{ inst string }

func (f *instanceForge) Instance() string                              { return f.inst }
func (*instanceForge) Bot() string                                     { return "bot" }
func (*instanceForge) Parse(http.Header, []byte) (*forge.Event, error) { return nil, nil }
func (*instanceForge) Open(*forge.Event) (forge.PR, error)             { return nil, nil }
func (*instanceForge) Boxes() bool                                     { return false }

// A repo's learnings are its forge's names: GitHub's as they are, another forge's with its name; none off a forge.
func TestCLILearnings(t *testing.T) {
	forges["github"], forges["gitlab"] = &instanceForge{"api.github.com"}, &instanceForge{"git.example.com/sub"}
	t.Cleanup(func() { delete(forges, "github"); delete(forges, "gitlab") })
	for repo, want := range map[string][2]string{
		"github.com/o/r":            {"o/r", "o"},
		"git.example.com/sub/g/s/r": {"gitlab/g/s/r", "gitlab/g"},
		"git.example.com/other/g/r": {"", ""},
		"local/dir":                 {"", ""},
	} {
		if r, o := learnings(repo); r != want[0] || o != want[1] {
			t.Errorf("%s: %q %q, want %q", repo, r, o, want)
		}
	}
}

// The last review comes before the bundle and reaches the job apart from it; a length that doesn't fit is a 400.
func TestCLIEarlier(t *testing.T) {
	srv := cliServer(t, "secret")
	var got job.CLI
	var bundle string
	reviewCLI = func(_ context.Context, c job.CLI, _ func(string)) (core.Result, job.Carry, string, error) {
		b, _ := os.ReadFile(c.Bundle)
		got, bundle = c, string(b)
		return core.Result{}, job.Carry{Incremental: true, Fixed: []int{0}}, "", nil
	}
	t.Cleanup(func() { reviewCLI = job.ReviewCLI })
	sha := strings.Repeat("a", 40)
	send := func(earlier, length string) (int, string) {
		req, _ := http.NewRequest(http.MethodPost, srv.URL+"/cli/review?repo=local/x&base="+sha+"&head="+sha+"&earlier="+length, strings.NewReader(earlier+"bundle"))
		req.Header.Set("Authorization", "Bearer secret")
		resp, err := (&http.Client{Timeout: time.Minute}).Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, string(b)
	}
	e := `{"head":"h","patches":{"a.go":"1"},"findings":[{"comment":{"path":"a.go","title":"Leak"},"state":"open"}]}`
	code, out := send(e, strconv.Itoa(len(e)))
	if code != http.StatusOK || bundle != "bundle" || got.Earlier.Patches["a.go"] != "1" || got.Earlier.Findings[0].Comment.Title != "Leak" {
		t.Fatal(code, bundle, got.Earlier)
	}
	if !strings.Contains(out, `"carry":{"patches":null,"incremental":true,"files":0,"fixed":[0]}`) {
		t.Fatal(out)
	}
	for _, n := range []string{"-1", "x", "3", "99999999999", "5000"} {
		if code, _ := send(e, n); code != http.StatusBadRequest {
			t.Errorf("earlier=%s: %d", n, code)
		}
	}
}
