package server

import (
	"cmp"
	"context"
	"crypto/rand"
	"crypto/subtle"
	"diffharbor/internal/forge"
	"diffharbor/internal/job"
	"diffharbor/internal/proc"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// The CLI's API: GET /cli says what the server takes (the CLI checks its token with it), POST /cli/review queues a
// review of a bundle (review.Unbundle) behind the PR reviews and streams its steps and result as NDJSON.

// cliAPI is the version of the API GET /cli reports; a CLI refuses a server whose it doesn't know.
const cliAPI = 1

// cliToken is the bearer token of the CLI's API: CLI_TOKEN, else the one cliTokenFile keeps.
var cliToken string

func cliTokenFile() string { return filepath.Join(proc.DataDir, "cli-token") }

// loadCLIToken sets cliToken: CLI_TOKEN, else DATA_DIR/cli-token, made on the first start. The log names the file,
// not the token: logs travel further than the data dir.
func loadCLIToken() error {
	if cliToken = strings.TrimSpace(os.Getenv("CLI_TOKEN")); cliToken != "" {
		return nil
	}
	b, err := os.ReadFile(cliTokenFile())
	if errors.Is(err, os.ErrNotExist) {
		b = []byte(rand.Text())
		err = proc.WriteAtomic(cliTokenFile(), append(b, '\n'))
		if err == nil {
			err = os.Chmod(cliTokenFile(), 0o600)
		}
	}
	if err != nil {
		return fmt.Errorf("cli token: %w", err)
	}
	cliToken = strings.TrimSpace(string(b))
	log.Printf("CLI on /cli with the token in %s: diffharbor connect <this server's URL>", cliTokenFile())
	return nil
}

// authorized is whether r carries cliToken; else it answers 401.
func authorized(w http.ResponseWriter, r *http.Request) bool {
	t, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	if ok && cliToken != "" && subtle.ConstantTimeCompare([]byte(t), []byte(cliToken)) == 1 {
		return true
	}
	w.Header().Set("WWW-Authenticate", "Bearer")
	http.Error(w, "the CLI token is missing or wrong: diffharbor connect <url> --token <the server's DATA_DIR/cli-token>", http.StatusUnauthorized)
	return false
}

func serveCLIInfo(w http.ResponseWriter, r *http.Request) {
	if !authorized(w, r) {
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]int{"api": cliAPI})
}

// cliRepo is a repo as the CLI names it, host/path of its origin, or local/<dir> without one.
var cliRepo = regexp.MustCompile(`^[A-Za-z0-9.-]+(:[0-9]+)?(/[A-Za-z0-9._~-]+)+$`)

// cliJobs is the queued CLI reviews' jobs by their event: the pool runs events (runJob).
var cliJobs sync.Map

// reviewCLI is job.ReviewCLI, a fake in tests.
var reviewCLI = job.ReviewCLI

// cliSeq numbers the CLI's events: each its own "PR", none replaces another.
var cliSeq atomic.Int64

// isCLI is a CLI review's event.
func isCLI(e *forge.Event) bool { return e.Kind == "cli" }

func runCLI(ctx context.Context, e *forge.Event) error {
	run, ok := cliJobs.LoadAndDelete(e)
	if !ok {
		return errors.New("cli review: no job")
	}
	return run.(func(context.Context) error)(ctx) //nolint:forcetypeassert // only serveCLIReview stores, these
}

// cliEvent is a line of POST /cli/review's answer.
type cliEvent struct {
	Type   string   `json:"type"` // status, heartbeat, result or error
	Status string   `json:"status,omitempty"`
	Result any      `json:"result,omitempty"` // a review.Result
	Stats  string   `json:"stats,omitempty"`
	Error  string   `json:"error,omitempty"`
	Need   string   `json:"need,omitempty"`   // "history": send the bundle again with all of it
	Failed []string `json:"failed,omitempty"` // the result's files whose review failed
}

// serveCLIReview is POST /cli/review?repo=&base=&head= with the bundle as the body. The review stops when the CLI
// hangs up.
func serveCLIReview(add func(*forge.Event) bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !authorized(w, r) {
			return
		}
		q := r.URL.Query()
		repo, base, snap := q.Get("repo"), q.Get("base"), q.Get("head")
		if !cliRepo.MatchString(repo) || slices.ContainsFunc(strings.Split(repo, "/"), func(p string) bool { return p == "." || p == ".." }) || !head.MatchString(base) || !head.MatchString(snap) {
			http.Error(w, "want repo=host/path, base= and head= full commit SHAs", http.StatusBadRequest)
			return
		}
		_ = http.NewResponseController(w).SetReadDeadline(time.Now().Add(30 * time.Minute)) // a big first bundle
		f, err := os.CreateTemp("", "cli-*.bundle")
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		defer os.Remove(f.Name())
		_, err = io.Copy(f, http.MaxBytesReader(w, r.Body, 2<<30))
		if err = cmp.Or(err, f.Close()); err != nil {
			http.Error(w, "bundle: "+err.Error(), http.StatusRequestEntityTooLarge)
			return
		}
		learn, owner := learnings(repo)
		c := job.CLI{ID: "cli:" + repo, Repo: learn, Owner: owner, Bundle: f.Name(), Base: base, Head: snap}
		events := make(chan cliEvent, 8) // the job closes it when it ends
		send := func(ev cliEvent) {
			select {
			case events <- ev:
			case <-r.Context().Done():
			}
		}
		e := &forge.Event{Forge: "cli", Kind: "cli"}
		e.Repository.FullName = repo
		e.PullRequest.Number = int(cliSeq.Add(1))
		cliJobs.Store(e, func(ctx context.Context) error {
			defer close(events)
			ctx, cancel := context.WithCancel(ctx)
			defer context.AfterFunc(r.Context(), cancel)()
			defer cancel()
			if r.Context().Err() != nil { // the CLI hung up while it waited
				return nil
			}
			res, stats, err := reviewCLI(ctx, c, func(s string) { send(cliEvent{Type: "status", Status: s}) })
			switch {
			case errors.Is(err, job.ErrNeedHistory):
				send(cliEvent{Type: "error", Error: err.Error(), Need: "history"})
			case err != nil:
				send(cliEvent{Type: "error", Error: err.Error()})
				return fmt.Errorf("cli review of %s: %w", repo, err)
			default:
				send(cliEvent{Type: "result", Result: res, Stats: stats, Failed: res.Failed})
			}
			return nil
		})
		if !add(e) {
			cliJobs.Delete(e)
			http.Error(w, "the queue is full: try again later", http.StatusServiceUnavailable)
			return
		}
		w.Header().Set("Content-Type", "application/x-ndjson")
		enc, rc := json.NewEncoder(w), http.NewResponseController(w)
		write := func(ev cliEvent) bool { return enc.Encode(ev) == nil && rc.Flush() == nil }
		write(cliEvent{Type: "status", Status: "queued"})
		tick := time.NewTicker(20 * time.Second) // proxies close a quiet connection; a review takes minutes
		defer tick.Stop()
		for {
			select {
			case ev, ok := <-events:
				if !ok || !write(ev) {
					return
				}
			case <-tick.C:
				if !write(cliEvent{Type: "heartbeat"}) {
					return
				}
			case <-r.Context().Done():
				return
			}
		}
	}
}

// learnings is the learnings' repo and owner (forge.Event's Repo and Owner) of repo, host/path: those of the forge
// whose instance hosts it, none for a host no forge of this server's has.
func learnings(repo string) (string, string) {
	for name, f := range forges {
		inst := f.Instance()
		if name == "github" && inst == "api.github.com" {
			inst = "github.com"
		}
		p, ok := strings.CutPrefix(repo, inst+"/")
		if !ok {
			continue
		}
		e := &forge.Event{Forge: name}
		e.Repository.FullName = p
		return e.Repo(), e.Owner()
	}
	return "", ""
}
