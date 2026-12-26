---
title: Tickets
description: Let the review check a PR against its issue, or its ticket in Linear or itsaplan.
---

DiffHarbor reads the ticket a PR names and reviews the change against it. That can be an issue of the repo, or a ticket in Linear or itsaplan. Other trackers aren't supported.

## Issues of the Repo

Issues need no setup. The PR's title or description has to say that it closes one:

```text
Fixes #12
Closes #4, #6
```

`Resolves owner/repo#12` and the issue's address work too, but `See #12` alone doesn't, and neither do issues of other repos. DiffHarbor never reads confidential issues on GitLab.

An issue or ticket that only a commit names appears in the [report](/review/report/), but the change isn't reviewed against it.

## Linear

Set a personal API key:

```ini
LINEAR_API_KEY=lin_api_...
```

Reading is enough for reviews. With write access, the bot can also open [issues](/review/out-of-scope/) there.

## itsaplan

Set the address and an API key:

```ini
ITSAPLAN_URL=https://plan.example.com
ITSAPLAN_API_KEY=...
```

Here too, reading is enough for reviews, and opening issues needs write access.

If you set up both trackers, the server starts only once you choose one with `TICKET_PROVIDER=linear` or `TICKET_PROVIDER=itsaplan`.

## Which Ticket Counts

Name the ticket in the title, the branch or the description, such as `ABC-12`. If the PR also closes an issue, the ticket in the tracker goes first.

Up to 3 others that the PR names go into the review as context. The [report](/review/report/) reads up to 20, with their state, due date and what blocks them.

It also reads the parts Outcome, Done when, Acceptance criteria and Notes of a ticket. Tickets below a heading `## Follow-ups` in the PR's description don't count as the PR's own.

If the tracker doesn't answer, the review runs without the ticket, and the report says which one it couldn't read.

## Limiting It per Repo

`tickets` in `review.json` names the projects a PR may refer to:

```json
{ "tickets": ["ABC"] }
```

An empty list turns tickets off, the repo's issues too.

## Forks

A PR from a fork never gets a ticket of your tracker. Issues are read for it on GitHub, and on Forgejo in public repos.
