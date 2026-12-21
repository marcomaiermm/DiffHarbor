package job

import (
	"context"
	"diffharbor/internal/agent"
	"diffharbor/internal/proc"
	"diffharbor/internal/review"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// ErrNeedHistory is review.ErrNeedHistory, for the server.
var ErrNeedHistory = review.ErrNeedHistory

// CLI is a review the CLI sent: Bundle (a file) holds Head, its snapshot of a checkout, with the history since Base or
// all of it (review.Unbundle). ID is the repo's sandbox (proc.Workspace), Repo and Owner name its learnings as
// forge.Event's Repo and Owner do: "" for a repo of no forge of this server's, which has none.
type CLI struct {
	ID, Repo, Owner    string
	Bundle, Base, Head string
}

// ReviewCLI reviews c like a PR of its commits, with the learnings this server keeps for c.Repo and c.Owner, and
// returns the review and its stats. progress gets each step as it starts.
func ReviewCLI(ctx context.Context, c CLI, progress func(string)) (review.Result, string, error) {
	sb, err := agent.Workspace(ctx, c.ID+slot(ctx))
	if err != nil {
		return review.Result{}, "", err
	}
	defer sb.Close()
	progress("checkout")
	bundle := filepath.Join(sb.Dir, "cli.bundle") // the job's user reads it; sb.Dir is fresh, nothing ran in it yet
	f, err := os.Open(c.Bundle)
	if err != nil {
		return review.Result{}, "", err
	}
	cp := sb.Command(ctx, "/", nil, "sh", "-c", `cat > "$1"`, "sh", bundle)
	cp.Stdin = f
	_, err = proc.Run(cp)
	f.Close()
	if err != nil {
		return review.Result{}, "", err
	}
	d, err := review.Unbundle(ctx, sb, filepath.Join(sb.Cache(), "cli", c.ID+".git"), bundle, c.Base, c.Head)
	if err != nil {
		return review.Result{}, "", err
	}
	n := strings.Count("\n"+d, "\ndiff --git ") // files, deletions too
	if n == 0 {
		return review.Result{Comments: []review.Comment{}}, "", nil
	}
	progress(fmt.Sprintf("review of %d file(s): checks, then review and verify passes", n))
	r, stats, err := review.Local(ctx, sb, d, func(l review.Learnings) (string, string) {
		if c.Repo == "" {
			return "", ""
		}
		return readLearnings(c.Owner, c.Repo, l), readDeclined(c.Repo, l)
	})
	if err != nil {
		return review.Result{}, "", err
	}
	return r, stats + "\n" + agent.Usage(context.WithoutCancel(ctx), sb), nil
}
