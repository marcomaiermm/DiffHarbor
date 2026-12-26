package main

import (
	"bytes"
	"context"
	"diffharbor/cmd/diffharbor/tui"
	"errors"
	"io"
	"log"
	"os"
	"os/exec"
	"os/signal"
	"strings"
	"syscall"
)

// logTo makes each log line a step.
type logTo func(string)

func (f logTo) Write(b []byte) (int, error) {
	f(string(bytes.TrimSpace(b)))
	return len(b), nil
}

// openTUI runs the screens over the CLI's own functions.
func openTUI(start tui.Start) error {
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM) // Ctrl-C is a key there
	defer stop()
	if start.Review != "" { // else an error page is all there is to see
		if _, err := connected(); err != nil {
			return err
		}
	}
	h := tui.Host{
		Review: reviewSteps, Save: func(r *tui.Review) error { return saveReview(r, true) }, Status: status,
		Last: func() (*tui.Review, error) { return nil, nil }, //nolint:nilnil // none is no error
		Self: func(ctx context.Context, args ...string) *exec.Cmd {
			exe, err := os.Executable()
			c := exec.CommandContext(ctx, exe, args...)
			c.Err = errors.Join(c.Err, err)
			return c
		},
	}
	cwd, err := os.Getwd()
	if err != nil {
		return err
	}
	g, err := openRepo(ctx, cwd)
	switch {
	case err == nil:
		_ = os.RemoveAll(g.tmp) // a review makes its own
		h.Dir, h.Branch = g.top, g.branch(ctx)
		_, h.Against, _ = g.base(ctx, "", false) // no default branch: the review says so
		h.Last = func() (*tui.Review, error) { return lastReview(g.common, g.branch(ctx)) }
	case start != tui.Start{}: // the start page also sets up, outside of a repo
		return err
	}
	out, flags := log.Writer(), log.Flags()
	log.SetOutput(io.Discard) // a line would tear the screen
	log.SetFlags(0)
	defer func() { log.SetOutput(out); log.SetFlags(flags) }()
	err = tui.Run(ctx, h, start)
	if errors.Is(err, context.Canceled) {
		return errInterrupted
	}
	return err
}

// reviewSteps is reviewOn with what it logs as steps. One at a time: the log is the process's.
func reviewSteps(ctx context.Context, scope string, full bool, step func(string), files func([]tui.File)) (*tui.Review, bool, error) {
	o := reviewOpts{uncommitted: scope == "uncommitted", full: full}
	o.base, _ = strings.CutPrefix(scope, "base:")
	if o.base == scope {
		o.base = ""
	}
	s, err := connected()
	if err != nil {
		return nil, false, err
	}
	log.SetOutput(logTo(step))
	defer log.SetOutput(io.Discard)
	done, err := reviewOn(ctx, s, o, files)
	return done.last, done.same, err
}

func status(ctx context.Context) tui.Status {
	var st tui.Status
	if s, err := connected(); err == nil {
		st.Server, st.Up = strings.TrimPrefix(strings.TrimPrefix(s.URL, "https://"), "http://"), s.check(ctx) == nil
	}
	if cwd, err := os.Getwd(); err == nil {
		if out, err := (repo{top: cwd}).git(ctx, nil, "status", "--porcelain", "-z", "--no-renames"); err == nil {
			st.Dirty = strings.Count(out, "\x00")
		}
	}
	return st
}
