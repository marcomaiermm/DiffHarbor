package server

import (
	"cmp"
	"diffharbor/internal/forge"
	"diffharbor/internal/job"
	"slices"
	"strings"
	"time"
)

// scheduler picks the queued job that runs next. Jobs of different repos run at once, up to limit. A repo has two
// lanes: its reviews (with closes and comments that ask for a review) and its answers. The answers run one at a time,
// the reviews in up to limit-1 slots, so one is left for an answer or another repo. A slot's jobs share its uid
// (job.AnswersUID, job.Slot), which is what fences a job's PR code off from another's. A fork's PR is reviewed beside
// no other review of its repo (busyOf). Repos of one name, a recreated
// one and the old one's, or an event without the repo's id, never run at once: they share the learnings and the
// reports from before the repo id, keyed by name. A PR runs one job at a time: running, pending and stop know one per
// PR. Lanes take turns, so a repo with many PRs doesn't hold up the others. pool.mu guards it.
type scheduler struct {
	limit   int                        // jobs at once
	room    int                        // jobs that may still wait: past it a webhook gets a 503, GitHub's is redelivered (Redeliver)
	waiting map[string][]*forge.Event  // by lane: comments before reviews, a human waits for them; else in order
	turns   []string                   // the lanes with waiting jobs, the next turn first
	busy    map[string]busy            // the running jobs, by lane and slot (slotKey)
	since   map[*forge.Event]time.Time // when each waiting job's webhook came, or when it was queued without one
}

// busy is a running job: its lane, its repo's name with the lane's kind, its PR (prKey), and whether it runs beside
// no other job of its lane.
type busy struct {
	lane, name, pr string
	alone          bool
}

// busyOf is e's job on lane repo. Alone is a review lane's job of a PR whose head isn't the repo's own, a fork's: its
// author needn't be the team's, and jobs that run at once share /tmp, the loopback network and the process list. So
// is one whose event doesn't name the head repo: a comment's review on GitHub and Forgejo.
func busyOf(repo string, e *forge.Event) busy {
	alone := !strings.HasSuffix(repo, job.AnswersUID) && e.PullRequest.Head.Repo.ID != e.Repository.ID
	return busy{repo, lane(e.Repo(), e), prKey(e), alone}
}

// slots is how many jobs of lane run at once: one answer, limit-1 reviews (one with a limit of 1).
func (s *scheduler) slots(lane string) int {
	if strings.HasSuffix(lane, job.AnswersUID) {
		return 1
	}
	return max(s.limit-1, 1)
}

// slotKey is lane's slot n in busy: the lane itself for the first, whose uid is the repo's.
func slotKey(lane string, n int) string { return lane + job.Slot(n) }

func newScheduler(limit, room int) *scheduler {
	return &scheduler{limit: limit, room: room, waiting: map[string][]*forge.Event{}, busy: map[string]busy{}, since: map[*forge.Event]time.Time{}}
}

// lane is repo's lane for e: answers get their own, beside the reviews. An unknown forge's comment (no mention) stays
// with the reviews.
func lane(repo string, e *forge.Event) string {
	if m := mentions[e.Forge]; e.Kind != "pull_request" && m != nil && !job.AsksReview(m, e) {
		return repo + job.AnswersUID
	}
	return repo
}

// add queues e on its lane of repo; false when the queue is full. A review takes the place of the PR's waiting one:
// only the newest push's would run (review), and a PR pushed to again and again must not fill the queue.
func (s *scheduler) add(repo string, e *forge.Event) bool {
	repo = lane(repo, e)
	q, ok := s.waiting[repo]
	if isReview(e) {
		n := len(q)
		q = slices.DeleteFunc(q, func(o *forge.Event) bool {
			old := isReview(o) && o.PullRequest.Number == e.PullRequest.Number
			if old {
				delete(s.since, o)
			}
			return old
		})
		s.room += n - len(q)
	}
	if s.room == 0 { // none replaced: q is as it was
		return false
	}
	s.room--
	if !ok {
		s.turns = append(s.turns, repo)
	}
	i := len(q)
	for e.Kind != "pull_request" && i > 0 && isReview(q[i-1]) { // after the answers and closes queued before it
		i--
	}
	s.waiting[repo], s.since[e] = slices.Insert(q, i, e), cmp.Or(e.Received, time.Now())
	return true
}

// waited is how long e, a job next just returned, waited: from its webhook (Event.Received), so with what Parse and
// the handler took before it was queued; a job without one (resumed, the CLI's) from when it was queued.
func (s *scheduler) waited(e *forge.Event) time.Duration {
	t, ok := s.since[e]
	delete(s.since, e)
	if !ok {
		return 0
	}
	return time.Since(t)
}

// next takes the job to start with its slot (slotKey, for free) and the slot's number, if the limit and its lane
// leave one free and the lane has a job waiting whose PR runs nothing; the slot is busy until free. A job of a PR that
// runs one waits, the lane's others may go first. A repo's answers go before its reviews, as when they shared a queue: a human waits for them. The
// CLI's reviews go after the forges' jobs: a PR's review is the team's, a CLI's one person's draft.
func (s *scheduler) next() (string, int, *forge.Event, bool) {
	if len(s.busy) >= s.limit {
		return "", 0, nil, false
	}
	for _, cli := range []bool{false, true} {
		if key, n, e, ok := s.take(cli); ok {
			return key, n, e, true
		}
	}
	return "", 0, nil, false
}

// take is next of the lanes of CLI reviews (cli) or of the others.
func (s *scheduler) take(cli bool) (string, int, *forge.Event, bool) {
	for i, repo := range s.turns {
		j := s.first(repo)
		if j < 0 || isCLI(s.waiting[repo][j]) != cli || isReview(s.waiting[repo][j]) && s.first(repo+job.AnswersUID) >= 0 {
			continue // keeps its place: its turn comes once its job is done
		}
		q := s.waiting[repo]
		e := q[j]
		s.turns = slices.Delete(s.turns, i, i+1)
		if q = slices.Delete(q, j, j+1); len(q) > 0 {
			s.waiting[repo], s.turns = q, append(s.turns, repo) // to the back: the other lanes first
		} else {
			delete(s.waiting, repo)
		}
		n := 0
		for s.busy[slotKey(repo, n)] != (busy{}) {
			n++
		}
		s.busy[slotKey(repo, n)] = busyOf(repo, e)
		s.room++
		return slotKey(repo, n), n, e, true
	}
	return "", 0, nil, false
}

// first is the index of the first job of lane repo that may start now, -1 for none: the lane has a slot free, and
// neither the job's PR nor another repo of its name runs a job. A fork's job (alone) runs beside none of its lane.
// Nothing passes a waiting close, later jobs don't hold up its delete, nor, where reviews run side by side, a
// waiting fork's job: it would never find the lane empty, or its PR without an answer running.
func (s *scheduler) first(repo string) int {
	n := 0
	for _, o := range s.busy {
		if o.lane != repo {
			continue
		}
		if n++; o.alone || n >= s.slots(repo) {
			return -1
		}
	}
	for j, e := range s.waiting[repo] {
		b := busyOf(repo, e)
		free := !b.alone || n == 0
		for _, o := range s.busy {
			free = free && o.pr != b.pr && (o.name != b.name || o.lane == b.lane)
		}
		if free {
			return j
		}
		if closing(e) || b.alone && s.slots(repo) > 1 {
			break
		}
	}
	return -1
}

// isReview is a push's review, not a closed PR's delete or an answer.
func isReview(e *forge.Event) bool { return e.Kind == "pull_request" && !closing(e) }

// free ends the running job of slot key, as next returned it.
func (s *scheduler) free(key string) { delete(s.busy, key) }
