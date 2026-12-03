package gitlab

import (
	"diffharbor/internal/report"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"
	"time"
)

// The newest pipeline's jobs over two pages: an allowed failure doesn't fail, ours is left out.
func TestChecks(t *testing.T) {
	serve(t, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/projects/5/pipelines":
			if q := r.URL.Query(); q.Get("sha") != "abc" || q.Get("sort") != "desc" {
				t.Errorf("pipelines %q", r.URL.RawQuery)
			}
			fmt.Fprint(w, `[{"id":812,"web_url":"https://gl/p/812"}]`)
		case r.URL.Path != "/projects/5/pipelines/812/jobs":
			http.NotFound(w, r)
		case r.URL.Query().Get("page") == "1":
			w.Header().Set("X-Next-Page", "2")
			fmt.Fprint(w, `[{"name":"test","status":"failed","web_url":"https://gl/j/1"},{"name":"lint","status":"failed","allow_failure":true,"web_url":"https://gl/j/2"},{"name":"diffharbor","status":"success"}]`)
		default:
			fmt.Fprint(w, `[{"name":"deploy","status":"running"}]`)
		}
	})
	p := &pr{api: "/projects/5"}
	got, err := p.Checks("abc")
	want := []report.Check{
		{Name: "test", Status: "completed", Conclusion: "failure", Workflow: "#812", URL: "https://gl/j/1"},
		{Name: "lint", Status: "completed", Conclusion: "neutral", Workflow: "#812", URL: "https://gl/j/2"},
		{Name: "deploy", Status: "pending", Workflow: "#812", URL: "https://gl/p/812"},
	}
	if err != nil || !slices.Equal(got, want) {
		t.Fatalf("%v %v", got, err)
	}
}

// A branch and a merge request pipeline of one sha: a job in both by the newer, one only in the older still counts.
func TestChecksPipelines(t *testing.T) {
	serve(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/projects/5/pipelines":
			fmt.Fprint(w, `[{"id":812,"web_url":"https://gl/p/812"},{"id":800,"web_url":"https://gl/p/800"}]`)
		case "/projects/5/pipelines/812/jobs":
			fmt.Fprint(w, `[{"name":"test","status":"success"}]`)
		case "/projects/5/pipelines/800/jobs":
			fmt.Fprint(w, `[{"name":"test","status":"failed"},{"name":"danger","status":"failed"}]`)
		default:
			http.NotFound(w, r)
		}
	})
	got, err := (&pr{api: "/projects/5"}).Checks("abc")
	want := []report.Check{
		{Name: "test", Status: "completed", Conclusion: "success", Workflow: "#812", URL: "https://gl/p/812"},
		{Name: "danger", Status: "completed", Conclusion: "failure", Workflow: "#800", URL: "https://gl/p/800"},
	}
	if err != nil || !slices.Equal(got, want) {
		t.Fatalf("%v %v", got, err)
	}
}

// A Blocked PR's "failure" posts GitLab's "failed", the state name GitLab accepts.
func TestStatusFailure(t *testing.T) {
	var got map[string]string
	serve(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/projects/5/statuses/abc" {
			_ = json.NewDecoder(r.Body).Decode(&got)
		}
		fmt.Fprint(w, `{}`)
	})
	(&pr{api: "/projects/5"}).Status("abc", "failure", "Blocked")
	if got["state"] != "failed" || got["description"] != "Blocked" {
		t.Fatalf("%v", got)
	}
}

// No pipeline for the sha: no checks, no error.
func TestChecksNoPipeline(t *testing.T) {
	serve(t, func(w http.ResponseWriter, _ *http.Request) { fmt.Fprint(w, `[]`) })
	if got, err := (&pr{api: "/projects/5"}).Checks("abc"); err != nil || got != nil {
		t.Fatalf("%v %v", got, err)
	}
}

// Active members over two pages, bots and ours left out, sorted, once each; a 403 is an error, no list.
func TestMembers(t *testing.T) {
	status := 0
	serve(t, func(w http.ResponseWriter, r *http.Request) {
		if status != 0 {
			w.WriteHeader(status)
			return
		}
		if r.URL.Query().Get("page") == "1" {
			w.Header().Set("X-Next-Page", "2")
			fmt.Fprint(w, `[{"username":"zoe","state":"active"},{"username":"review-bot","state":"active"},{"username":"project_5_bot_x","state":"active"},{"username":"gone","state":"blocked"}]`)
			return
		}
		fmt.Fprint(w, `[{"username":"ann","state":"active"},{"username":"zoe","state":"active"}]`)
	})
	p := &pr{api: "/projects/5"}
	if got, err := p.Members(); err != nil || !slices.Equal(got, []string{"ann", "zoe"}) {
		t.Fatalf("%v %v", got, err)
	}
	status = http.StatusForbidden
	if got, err := p.Members(); err == nil || got != nil {
		t.Fatalf("403: %v %v", got, err)
	}
}

// A GitLab that doesn't answer in time: the read fails (after Send's retries), it doesn't hang the report.
func TestMembersTimeout(t *testing.T) {
	if testing.Short() {
		t.Skip("waits out Send's retries, 5 s")
	}
	defer func(d time.Duration) { client.Timeout = d }(client.Timeout)
	client.Timeout = 50 * time.Millisecond
	done := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { <-done }))
	defer srv.Close()
	defer close(done)
	APIURL = srv.URL
	if _, err := (&pr{api: "/projects/5"}).Members(); err == nil {
		t.Fatal("no error")
	}
}

// A CI job logs in without a webhook secret; the server's Setup still wants one.
func TestLogin(t *testing.T) {
	saved := []string{APIURL, Bot, Name, token, readToken, Findings}
	t.Cleanup(func() {
		APIURL, Bot, Name, token, readToken, Findings = saved[0], saved[1], saved[2], saved[3], saved[4], saved[5]
	})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v4/user" || r.Header.Get("PRIVATE-TOKEN") != "t" {
			http.NotFound(w, r)
			return
		}
		fmt.Fprint(w, `{"username":"project_5_bot_x","name":"DiffHarbor"}`)
	}))
	t.Cleanup(srv.Close)
	if _, _, err := Setup(Config{URL: srv.URL, Token: "t"}); err == nil {
		t.Error("the server set up without a webhook secret")
	}
	if _, err := Login(Config{URL: srv.URL + "/", Token: "t"}); err != nil || Bot != "project_5_bot_x" || APIURL != srv.URL+"/api/v4" {
		t.Fatalf("%v %q %q", err, Bot, APIURL)
	}
}

// A retried job runs in its pipeline once more: include_retried lists the earlier run too.
func TestRetried(t *testing.T) {
	serve(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/projects/5/pipelines/812/jobs" || r.URL.Query().Get("include_retried") != "true" {
			http.NotFound(w, r)
			return
		}
		fmt.Fprint(w, `[{"name":"diffharbor"},{"name":"test"},{"name":"diffharbor"}]`)
	})
	if again, err := Retried(5, 812, "diffharbor"); err != nil || !again {
		t.Errorf("a retry: %v %v", again, err)
	}
	if again, err := Retried(5, 812, "test"); err != nil || again {
		t.Errorf("a first run: %v %v", again, err)
	}
}
