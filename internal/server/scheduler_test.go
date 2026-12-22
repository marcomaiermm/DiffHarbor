package server

import (
	"diffharbor/internal/forge"
	"diffharbor/internal/job"
	"maps"
	"slices"
	"strings"
	"testing"
	"time"
)

// ev is a job on PR n of repo: a review, or with kind an answer.
func ev(repo string, n int, kind string) *forge.Event {
	e := &forge.Event{Kind: "pull_request"}
	if kind != "" {
		e.Kind = kind
	}
	e.Repository.FullName, e.PullRequest.Number = repo, n
	return e
}

// started is the job s starts now, "" when none.
func started(s *scheduler) string {
	if _, _, e, ok := s.next(); ok {
		return e.Key()
	}
	return ""
}

func queued(s *scheduler, es ...*forge.Event) {
	for _, e := range es {
		if !s.add(e.Repo(), e) {
			panic("full")
		}
	}
}

// Repos run at once up to the limit, a repo's jobs one at a time.
func TestSchedulerLimit(t *testing.T) {
	s := newScheduler(2, 100)
	queued(s, ev("a", 1, ""), ev("a", 2, ""), ev("b", 1, ""), ev("c", 1, ""))
	if a, b, none := started(s), started(s), started(s); a != "a#1" || b != "b#1" || none != "" {
		t.Fatal(a, b, none)
	}
	s.free("a")
	if c := started(s); c != "c#1" { // a's second waits behind c's turn
		t.Fatal(c)
	}
	if none := started(s); none != "" {
		t.Fatal("past the limit:", none)
	}
	s.free("b")
	if a := started(s); a != "a#2" {
		t.Fatal(a)
	}
}

// A repo's reviews run beside each other in limit-1 slots, each its own (its uid's), a PR in one at a time; a freed
// slot is the next review's.
func TestSchedulerSlots(t *testing.T) {
	mentions[""] = forge.MentionOf("bot")
	t.Cleanup(func() { delete(mentions, "") })
	s := newScheduler(4, 100)
	queued(s, ev("a", 1, ""), ev("a", 2, ""), ev("a", 3, ""), ev("a", 4, ""))
	var keys []string
	for i := range 3 {
		key, n, e, ok := s.next()
		if !ok || n != i || e.PullRequest.Number != i+1 {
			t.Fatal(key, n, e.Key(), ok)
		}
		keys = append(keys, key)
	}
	if !slices.Equal(keys, []string{"a", "a#2", "a#3"}) {
		t.Fatal(keys)
	}
	if none := started(s); none != "" {
		t.Fatal("a fourth review:", none)
	}
	answer := ev("a", 4, "issue_comment")
	answer.Comment.Body = "@bot why?"
	queued(s, answer)
	answers, n, e, _ := s.next() // the limit's last slot
	if answers != "a"+job.AnswersUID || n != 0 || e != answer {
		t.Fatal(answers, n, e.Key())
	}
	s.free("a#2")
	if none := started(s); none != "" {
		t.Fatal("a PR twice:", none)
	}
	s.free(answers)
	key, n, e, _ := s.next()
	if key != "a#2" || n != 1 || e.PullRequest.Number != 4 {
		t.Fatal(key, n, e.Key())
	}
	if _, queued := s.since[e]; !queued || len(s.since) != 5 {
		t.Fatal("queue times:", s.since)
	}
	for _, e := range slices.Collect(maps.Keys(s.since)) {
		s.waited(e)
	}
	if s.waited(e) != 0 || len(s.since) != 0 {
		t.Fatal("kept a started job's queue time")
	}
}

// A fork's PR is reviewed beside no other review of its repo, and none passes it while it waits; an answer may run.
func TestSchedulerForkAlone(t *testing.T) {
	mentions[""] = forge.MentionOf("bot")
	t.Cleanup(func() { delete(mentions, "") })
	s := newScheduler(4, 100)
	fork := ev("a", 2, "")
	fork.PullRequest.Head.Repo.ID = 7
	queued(s, ev("a", 1, ""), fork, ev("a", 3, ""))
	if a, none := started(s), started(s); a != "a#1" || none != "" {
		t.Fatal("beside the fork's, or past it:", a, none)
	}
	s.free("a")
	answer := ev("a", 3, "issue_comment")
	answer.Comment.Body = "@bot why?"
	queued(s, answer)
	if a, b, none := started(s), started(s), started(s); a != "a#3" || b != "a#2" || none != "" { // the answer, the fork's
		t.Fatal(a, b, none)
	}
	s.free("a")
	s.free("a" + job.AnswersUID)
	if a := started(s); a != "a#3" {
		t.Fatal(a)
	}
	s.free("a")
	// its own PR's answer runs: the fork's review waits for it, and the reviews behind it wait too
	asked := ev("a", 2, "issue_comment")
	asked.Comment.Body = "@bot why?"
	queued(s, asked)
	if a := started(s); a != "a#2" {
		t.Fatal(a)
	}
	again := ev("a", 2, "")
	again.PullRequest.Head.Repo.ID = 7
	queued(s, again, ev("a", 4, ""))
	if none := started(s); none != "" {
		t.Fatal("past the waiting fork's:", none)
	}
	s.free("a" + job.AnswersUID)
	if a, none := started(s), started(s); a != "a#2" || none != "" {
		t.Fatal(a, none)
	}
}

// With a limit of 2 a repo with a running review starts no second one: the other slot is an answer's.
func TestSchedulerRepoAtATime(t *testing.T) {
	s := newScheduler(2, 100)
	queued(s, ev("a", 1, ""), ev("a", 2, ""), ev("a", 1, "issue_comment"))
	if a := started(s); a != "a#1" {
		t.Fatal(a)
	}
	if none := started(s); none != "" {
		t.Fatal("a twice:", none)
	}
	s.free("a")
	if a := started(s); a != "a#1" { // the answer, before the review queued earlier
		t.Fatal(a)
	}
}

// A repo with many PRs doesn't hold up another: they take turns.
func TestSchedulerTurns(t *testing.T) {
	s := newScheduler(1, 100)
	for n := 1; n <= 10; n++ {
		queued(s, ev("a", n, ""))
	}
	queued(s, ev("b", 1, ""))
	var got []string
	for range 4 {
		got = append(got, started(s))
		s.free("a")
		s.free("b")
	}
	if want := []string{"a#1", "b#1", "a#2", "a#3"}; !slices.Equal(got, want) {
		t.Fatal(got)
	}
}

// Answers go before reviews within a repo, each in order; not before a close queued earlier: later comments don't
// hold up its delete.
func TestSchedulerAnswersFirst(t *testing.T) {
	s := newScheduler(1, 100)
	closed := ev("a", 3, "")
	closed.Action = "closed"
	queued(s, ev("a", 1, ""), ev("a", 1, "issue_comment"), closed, ev("a", 5, ""),
		ev("a", 2, "pull_request_review_comment"), ev("a", 4, "issue_comment"))
	var got []string
	for range 6 {
		_, _, e, _ := s.next()
		got = append(got, e.Kind+" "+e.Key())
		s.free("a")
	}
	want := []string{
		"issue_comment a#1", "pull_request a#1", "pull_request a#3", "pull_request_review_comment a#2",
		"issue_comment a#4", "pull_request a#5",
	}
	if !slices.Equal(got, want) {
		t.Fatal(got)
	}
}

// Repos of one name take turns, a recreated one and an event without the repo's id: they share what is keyed by name.
func TestSchedulerSameName(t *testing.T) {
	s := newScheduler(2, 100)
	s.add("github::1", ev("o/r", 1, ""))
	s.add("github::2", ev("o/r", 2, ""))
	s.add("o/r", ev("o/r", 3, ""))
	if started(s) != "o/r#1" || started(s) != "" {
		t.Fatal("ran beside one of its name")
	}
	s.free("github::1")
	if started(s) != "o/r#2" {
		t.Fatal("not next")
	}
}

// Past room waiting jobs the queue is full; a started job makes room. Running ones don't count.
func TestSchedulerFull(t *testing.T) {
	s := newScheduler(1, 2)
	if !s.add("a", ev("a", 1, "")) || !s.add("b", ev("b", 1, "")) || s.add("c", ev("c", 1, "")) {
		t.Fatal("room for 2")
	}
	started(s)
	if !s.add("c", ev("c", 1, "")) || s.add("c", ev("c", 2, "")) {
		t.Fatal("a start makes room for one")
	}
}

// A limit of 1 is one job at a time, whatever the repos, in the order they came.
func TestSchedulerOne(t *testing.T) {
	s := newScheduler(1, 100)
	queued(s, ev("a", 1, ""), ev("b", 1, ""), ev("c", 1, ""))
	for _, want := range []string{"a#1", "b#1", "c#1"} {
		if got := started(s); got != want {
			t.Fatal(got, want)
		}
		if none := started(s); none != "" {
			t.Fatal("two at once:", none)
		}
		s.free(want[:1])
	}
}

// A push's review takes the place of the PR's waiting one, also in a full queue; answers and others' reviews stay.
func TestSchedulerReplaces(t *testing.T) {
	s := newScheduler(1, 3)
	queued(s, ev("a", 1, ""), ev("b", 1, ""), ev("a", 1, "issue_comment"))
	if !s.add("a", ev("a", 1, "")) || s.add("c", ev("c", 1, "")) {
		t.Fatal("no replace, or room freed past it")
	}
	var got []string
	for e := started(s); e != ""; e = started(s) {
		got = append(got, e)
		s.free(e[:1])
	}
	if want := []string{"a#1", "b#1", "a#1"}; !slices.Equal(got, want) { // a's answer, b's review, a's newest review
		t.Fatal(got)
	}
	closed := ev("a", 2, "")
	closed.Action = "closed"
	queued(s, closed, ev("a", 2, ""))
	if started(s); started(s) != "" || len(s.waiting["a"]) != 1 {
		t.Fatal("a close was replaced")
	}
}

// An answer runs beside its repo's review, in its own lane, one at a time; not beside a job of its PR. A comment that
// asks for a review, or the ticked box, waits with the reviews.
func TestSchedulerAnswersBeside(t *testing.T) {
	mentions[""] = forge.MentionOf("bot")
	t.Cleanup(func() { delete(mentions, "") })
	say := func(n int, body string) *forge.Event {
		e := ev("a", n, "issue_comment")
		e.Comment.Body = body
		return e
	}
	s := newScheduler(2, 100)
	queued(s, ev("a", 1, ""))
	reviewLane, _, _, _ := s.next()
	tick := say(4, "")
	tick.Action = "edited"
	box := "- [ ] **1.** t <!-- diffharbor:ticket 1 -->" // a follow-up's: a ticket, no review
	ticket := say(5, strings.Replace(box, "[ ]", "[x]", 1))
	ticket.Action, ticket.Changes.Body.From = "edited", box
	queued(s, say(1, "@bot why?"), say(2, "@bot why?"), say(3, "@bot review all"), tick, ticket)
	answerLane, _, e, _ := s.next()
	if e.Key() != "a#2" || answerLane == reviewLane { // a#1's answer waits for a#1's review
		t.Fatal(answerLane, e.Key())
	}
	if none := started(s); none != "" {
		t.Fatal("two answers, or a review beside a review:", none)
	}
	s.free(answerLane)
	if a := started(s); a != "a#5" {
		t.Fatal(a)
	}
	s.free(answerLane)
	s.free(reviewLane)
	var got []string
	for e := started(s); e != ""; e = started(s) {
		got = append(got, e)
	}
	if !slices.Equal(got, []string{"a#3", "a#1"}) { // the review lane's command, the answer lane's a#1
		t.Fatal(got)
	}
	if !slices.Equal(slices.Sorted(maps.Keys(s.waiting)), []string{"a"}) || len(s.waiting["a"]) != 1 { // the box after a#3
		t.Fatal(s.waiting)
	}
}

// With one slot, a repo's answer still goes before its review queued earlier, as in one queue; not before a close.
func TestSchedulerAnswersFirstOneSlot(t *testing.T) {
	mentions[""] = forge.MentionOf("bot")
	t.Cleanup(func() { delete(mentions, "") })
	answer := ev("a", 2, "issue_comment")
	answer.Comment.Body = "@bot why?"
	closed := ev("a", 3, "")
	closed.Action = "closed"
	s := newScheduler(1, 100)
	queued(s, ev("b", 1, ""))
	other, _, _, _ := s.next()
	queued(s, ev("a", 1, ""), answer)
	s.free(other)
	if got := started(s); got != "a#2" {
		t.Fatal("review before the answer:", got)
	}
	s = newScheduler(1, 100)
	queued(s, closed, answer)
	if got := started(s); got != "a#3" {
		t.Fatal("answer before an earlier close:", got)
	}
}

// A job of another PR doesn't pass a close that waits for its PR's answer.
func TestSchedulerCloseBarrier(t *testing.T) {
	mentions[""] = forge.MentionOf("bot")
	t.Cleanup(func() { delete(mentions, "") })
	answer := ev("a", 1, "issue_comment")
	answer.Comment.Body = "@bot why?"
	closed := ev("a", 1, "")
	closed.Action = "closed"
	s := newScheduler(4, 100)
	queued(s, answer)
	answers, _, _, _ := s.next()
	queued(s, closed, ev("a", 2, ""))
	if got := started(s); got != "" {
		t.Fatal("passed the close:", got)
	}
	s.free(answers)
	if got := started(s); got != "a#1" {
		t.Fatal(got)
	}
}

// A job waits from its webhook, not from when it was queued: Parse's API calls count. One without a webhook's time
// (resumed, the CLI's) waits from when it was queued.
func TestSchedulerWaitedFromWebhook(t *testing.T) {
	s := newScheduler(2, 100)
	hook, none := ev("a", 1, ""), ev("b", 1, "")
	hook.Received = time.Now().Add(-90 * time.Second)
	queued(s, hook, none)
	if w := s.waited(hook); w < 90*time.Second || w > 100*time.Second {
		t.Error("from the webhook:", w)
	}
	if w := s.waited(none); w > 10*time.Second {
		t.Error("without one:", w)
	}
}
