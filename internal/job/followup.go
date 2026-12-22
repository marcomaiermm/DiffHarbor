// Follow-ups: what is real but out of a PR's scope gets an issue of its own. A maintainer asks for it (the
// walkthrough's box, `@bot issue 1`, or a sentence in a thread), chat writes it in the repo's template and opens it: in
// the tracker, where that fails in the repo, and where that fails too it hands it over to copy.

package job

import (
	"context"
	"diffharbor/internal/forge"
	"diffharbor/internal/review"
	"diffharbor/internal/text"
	"diffharbor/internal/ticket"
	"errors"
	"fmt"
	"log"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// ticketPrompt goes under chat's system prompt when the comment may ask for a ticket, the templates under it.
const ticketPrompt = `

## An issue
If the last message asks you to open or write an issue (a ticket, a follow-up), add "ticket":{"title":"<the task, a verb first (\"Fix …\", \"Add …\"), at most 10 words>","body":"<markdown>"} to the JSON. The host opens it and adds its link: "reply" doesn't say it is open, and is "" if there is nothing else to say.
No "ticket" when the message only mentions one, or when the code at HEAD shows there is nothing left to do: say that in "reply".
It is read without this PR and this conversation: who hits what, one concrete case with its values, the place as path:line, what holds when it is done. Only what the code shows; a part of the template you can't fill says so.
Keep the template's headings and their order, replace its hints and comments, write in its language. Front matter is not part of the body, but a "title" in it starts yours. An issue form (YAML): "### <label>" and its content for each field. Of several templates take the one that fits.
`

// ownTemplate is for a repo without one: a task as Linear recommends it, short and with a clear outcome, no user story
// (linear.app/method/write-issues-not-user-stories). ticket reads its Outcome, Notes and Done when back once a PR names
// the ticket, so the headings stay English.
const ownTemplate = `(the repo has none; this one, its text in the last message's language, its headings as they are. A task for an engineer, no user story: only what it takes to do it. Leave out a section with nothing to say.)

## Problem

<what happens now and to whom, one or two sentences>

## Reproduction

1. <only for a defect: the steps with their values, the last one what you see>

## Outcome

<what is true once this is done, one sentence>

## Notes

- <where it is in the code, the likely cause, what must stay as it is>

## Done when

- [ ] <a check someone can run or see: the case above, an edge case that must not break, the test for it>`

var (
	// ticketCommand is `@bot issue 2`, for the walkthrough's follow-up 2.
	ticketCommand = regexp.MustCompile(`^(?:open |create |file )?(?:an? )?(?:ticket|issue|follow-?up)s?(?: for| create)? *#?(\d{1,3})$`)
	// asksTicket is a comment that may ask for an issue: the model decides. "issue" in a sentence is any problem, so it
	// takes a verb with it (German has it last, too), or stands alone as the reply chat offers.
	asksTicket = regexp.MustCompile(`(?im)\b(?:tickets?|follow-?ups?)\b|\b(?:open|create|file|raise|write|mach|erstell|leg|schreib)\w*\b[^.\n]{0,60}\bissues?\b|` +
		`\bissues?\b[^.\n]{0,60}(?:\b(?:mach|aufmach|erstell|anleg|anzuleg|schreib)|öffne)|^\W*(?:@\S+\s+)?issues?(?: create)?\W*$`)
)

// ticketTo is where a follow-up's issue goes: a tracker's project, the repo's own issues when there is none or it doesn't
// take it, else only to copy.
type ticketTo struct {
	Project string
	Issues  bool
}

// ticketsTo picks it: the project of the PR's own ticket f, else the only one review.json's tickets lists. Neither the
// project nor the repo when review.json wants no issue opened.
func ticketsTo(cfg review.Settings, f ticket.Found) ticketTo {
	if cfg.FollowUps == "text" || cfg.Tickets != nil && len(cfg.Tickets) == 0 {
		return ticketTo{}
	}
	to := ticketTo{Issues: true}
	if provider, err := ticket.Active(); err == nil && provider != "" {
		if project, _, ok := strings.Cut(f.ID, "-"); ok { // not an issue, "#12"
			to.Project = project
		} else if len(cfg.Tickets) == 1 {
			to.Project = strings.ToUpper(cfg.Tickets[0])
		}
	}
	return to
}

// offer is what the walkthrough says a ticked box does.
func (t ticketTo) offer(bot string) string {
	do := "write it for you to copy"
	switch {
	case t.Project != "":
		do = "open it in " + t.Project
	case t.Issues:
		do = "open it here"
	}
	return fmt.Sprintf("Tick one and I %s, or comment `@%s issue 1`.", do, bot)
}

// ticketText is a ticket as chat writes it.
type ticketText struct{ Title, Body string }

// open opens w with a line on where it comes from. link is the issue opened, "" when that failed everywhere; why is what
// went wrong on the way, "" = nothing; said is for the answer: the link, or w to copy, and why.
func (t ticketTo) open(ctx context.Context, p forge.PR, key string, w ticketText, from string) (link, why, said string) {
	title := text.OneLine(forge.Redact(w.Title), 150)
	body := text.Truncate(strings.TrimSpace(forge.Redact(w.Body)), 20_000) + "\n\nFrom the review of " + from
	var whys []string
	failed := func(err error, s string) { // the comment names no host: the tracker's may be internal, the PR public
		log.Println(key, "opening an issue:", err)
		whys = append(whys, s)
	}
	if t.Project != "" {
		id, url, err := ticket.Open(ctx, t.Project, title, body)
		switch {
		case errors.Is(err, ticket.ErrRefused):
			failed(err, "my key may not open one in "+t.Project)
		case err != nil:
			failed(err, "I couldn't open it in "+t.Project)
		case url != "":
			link = "[" + id + "](" + url + ")"
		default:
			link = "**" + id + "**"
		}
	}
	if link == "" && t.Issues {
		if url, err := p.OpenIssue(title, body); err != nil {
			failed(err, "I couldn't open an issue here, I may lack the permission")
		} else {
			link = "[#" + path.Base(url) + "](" + url + ")"
		}
	}
	why = strings.Join(whys, "; ")
	said = "🎫 **Issue to copy**"
	if link != "" {
		said = "🎫 Opened " + link + ": " + title
	}
	if why != "" {
		said += " · " + why
	}
	if link == "" {
		said += "\n\n" + forge.CopyTicket(title, body)
	}
	return link, why, said
}

// templatePlaces are where the forges look for issue templates: a dir's files, or the one file.
var templatePlaces = func() (ps []string) {
	for _, d := range []string{".github/", ".gitea/", ".forgejo/", "docs/", ""} {
		for _, n := range []string{"ISSUE_TEMPLATE", "issue_template"} {
			ps = append(ps, d+n+"/", d+n+".md", d+n+".yml", d+n+".yaml")
		}
	}
	return append(ps, ".gitlab/issue_templates/")
}()

var defectTemplate = regexp.MustCompile(`(?i)bug|defect|fehler|fix|incident`)

// ticketTemplates is the repo's issue templates at the base for ticketPrompt: review.json's issue_template, else those
// where the forges look, up to 4, the ones for a defect first; ownTemplate without any.
func ticketTemplates(b baseFiles, cfg review.Settings) string {
	if n := cfg.IssueTemplate; n != "" {
		if s := b.File(n); s != "" {
			return template(n, s)
		}
		log.Printf("issue_template %q: not in the base", n)
	}
	es, err := review.Entries(b.ctx, b.sb, b.sha, templatePlaces...)
	if err != nil {
		log.Println("issue templates:", err)
	}
	var names []string
	for n, e := range es {
		stem := strings.TrimSuffix(path.Base(n), path.Ext(n))
		if regular(e.Mode) && slices.Contains([]string{".md", ".yml", ".yaml"}, strings.ToLower(path.Ext(n))) && stem != "config" && !strings.EqualFold(stem, "readme") {
			names = append(names, n)
		}
	}
	slices.SortFunc(names, func(x, y string) int {
		if dx, dy := defectTemplate.MatchString(path.Base(x)), defectTemplate.MatchString(path.Base(y)); dx != dy {
			if dx {
				return -1
			}
			return 1
		}
		return strings.Compare(x, y)
	})
	var out strings.Builder
	for _, n := range names[:min(len(names), 4)] {
		if s, err := review.Blob(b.ctx, b.sb, es[n].ID, b.token); err != nil {
			log.Println("issue template", n+":", err)
		} else if strings.TrimSpace(s) != "" {
			out.WriteString(template(n, s))
		}
	}
	if out.Len() == 0 {
		return template("", ownTemplate)
	}
	return out.String()
}

func template(name, s string) string {
	if name != "" {
		name = " " + name
	}
	return "\n### Template" + name + "\n\n" + review.Fence(text.Truncate(strings.TrimSpace(s), 5000)) + "\n"
}

// followUpAsked is the follow-up of the walkthrough the comment asks a ticket for, by its box or its number, and the
// walkthrough; 0 with what to answer ("" = nothing) when there is none to open one for.
func followUpAsked(p forge.PR, e *forge.Event, bare string) (n int, s *forge.Sticky, say string, err error) {
	s, err = forge.LoadSticky(p)
	if err != nil {
		return 0, nil, "", err
	}
	if e.Action == "edited" {
		return s.Ticked(e.Changes.Body.From, e.Comment.Body), s, "", nil
	}
	n, _ = strconv.Atoi(ticketCommand.FindStringSubmatch(bare)[1])
	fs := s.State.FollowUps
	if n < 1 || n > len(fs) {
		return 0, s, fmt.Sprintf("The walkthrough lists no follow-up %d.", n), nil
	}
	if t := fs[n-1].Ticket; t != "" {
		return 0, s, fmt.Sprintf("Follow-up %d has its issue: %s", n, t), nil
	}
	ok, err := p.CanWrite(e.Comment.User.Login)
	if err == nil && !ok {
		return 0, s, "I open issues only for people with write access.", nil
	}
	return n, s, "", err
}
