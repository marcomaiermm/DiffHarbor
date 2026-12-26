package main

import (
	"context"
	"crypto/sha256"
	"diffharbor/cmd/diffharbor/tui"
	"diffharbor/internal/proc"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

// The last review of each branch, a JSON file each: what the next one doesn't have to read again, what the person did
// with the findings, and what show opens.

// keepReviews is how long a branch's last review stays.
const keepReviews = 90 * 24 * time.Hour

func reviewsDir() (string, error) {
	d := os.Getenv("XDG_STATE_HOME")
	if !filepath.IsAbs(d) { // unset, or not what the spec allows
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		d = filepath.Join(home, ".local", "state")
	}
	return filepath.Join(d, "diffharbor", "reviews"), nil
}

func reviewFile(repo, branch, scope string) (string, error) {
	d, err := reviewsDir()
	h := sha256.Sum256([]byte(repo + "\x00" + branch + "\x00" + scope))
	return filepath.Join(d, hex.EncodeToString(h[:12])+".json"), err
}

// readReview is the review in f, nil when there is none or it is past keepReviews.
func readReview(f string) (*tui.Review, error) {
	if fi, err := os.Stat(f); err == nil && time.Since(fi.ModTime()) > keepReviews {
		return nil, nil //nolint:nilnil // as if it were deleted
	}
	b, err := os.ReadFile(f) //nolint:gosec // our state dir
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil //nolint:nilnil // none is no error
	}
	if err != nil {
		return nil, err
	}
	var r tui.Review
	if err := json.Unmarshal(b, &r); err != nil {
		return nil, err
	}
	return &r, nil
}

// errNewer is a review someone else finished meanwhile, an agent in another terminal say.
var errNewer = errors.New("a newer review of this branch exists: open the last review again")

// saveReview keeps r. With update it only changes the review saved, r's own: a newer one stays.
func saveReview(r *tui.Review, update bool) error {
	f, err := reviewFile(r.Repo, r.Branch, r.Scope)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(f), 0o700); err != nil {
		return err
	}
	lock, err := os.OpenFile(filepath.Join(filepath.Dir(f), ".lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return err
	}
	defer lock.Close() // unlocks
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX); err != nil {
		return err
	}
	if update {
		now, err := readReview(f)
		if err != nil {
			return err
		}
		if now != nil && !now.Time.Equal(r.Time) { // nil: it is gone, r brings it back
			return errNewer
		}
	}
	b, err := json.Marshal(r)
	if err != nil {
		return err
	}
	return proc.WriteAtomic(f, b)
}

// lastReview is the newest review of branch, of any scope; nil when there is none. Reviews past keepReviews go.
func lastReview(repo, branch string) (*tui.Review, error) {
	d, err := reviewsDir()
	if err != nil {
		return nil, err
	}
	fs, err := filepath.Glob(filepath.Join(d, "*.json"))
	if err != nil {
		return nil, err
	}
	var last *tui.Review
	for _, f := range fs {
		if fi, err := os.Stat(f); err == nil && time.Since(fi.ModTime()) > keepReviews {
			_ = os.Remove(f)
			continue
		}
		r, err := readReview(f)
		if err != nil || r == nil || r.Repo != repo || r.Branch != branch { // a broken file: the next review replaces it
			continue
		}
		if last == nil || r.Time.After(last.Time) {
			last = r
		}
	}
	return last, nil
}

// branch is the branch checked out; without one the commit, as each detached checkout is a change of its own.
func (r repo) branch(ctx context.Context) string {
	b, err := r.git(ctx, nil, "symbolic-ref", "-q", "--short", "HEAD")
	if err != nil || strings.TrimSpace(b) == "" {
		sha, _ := r.git(ctx, nil, "rev-parse", "--short=12", "HEAD")
		return "detached at " + sha
	}
	return b
}
