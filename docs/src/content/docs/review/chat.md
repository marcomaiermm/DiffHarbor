---
title: Talking to the Bot
description: What to do with a finding, how to ask for a review, and the commands the bot knows.
---

You talk to DiffHarbor in the PR's comments. Reply in the thread of a finding to discuss it:

```text
This can't be nil here, the middleware checks it.
```

The bot reads the code again. It then answers, checks the fix you claim, or agrees with you and resolves the thread.

This needs the server, because a [CI job](/ci/overview/) answers no comments.

## When You Get a Finding

- **You agree.** Commit the suggested fix from the PR, or push your own. The next review sees that the problem is gone and resolves the thread.
- **You disagree.** Reply with the reason. When you are right, the bot resolves the thread, and it can remember the point as a [learning](/review/learnings/).
- **It belongs in another PR.** Reply "out of scope, open an issue". See [Out of Scope](/review/out-of-scope/).
- **You use a coding agent.** Each finding has a "Prompt for AI Agents" to copy, and each review has one for all of its findings.

A 👍 or 👎 on the finding tells the team later how useful the reviews are. With a 👎 from someone who can push, the bot also doesn't report the point again. See [Declined Findings](/review/learnings/#declined-findings).

Open findings don't block the merge, unless your team made that a rule. See [The Commit Status](/review/findings/#the-commit-status).

## Commands

| Comment | What happens |
| --- | --- |
| `@<bot> review` | A full review of the PR. |
| `@<bot> review all` | A large PR, reviewed in parts. |
| `@<bot> review quiet` | A full review with another profile: `quiet`, `chill` or `assertive`. It goes after `all`, too. |
| `@<bot> issue 1` | Opens an issue for number 1 under [Out of Scope](/review/out-of-scope/). |
| `@<bot> learnings` | Lists what the bot has saved for the repo and its owner. |
| `@<bot> forget <text>` | Drops the learnings and declined findings that contain the text. |

Anything else after the bot's name is a question about the PR:

```text
@<bot> why is this a race?
```

## The Bot's Name

| Forge | Name |
| --- | --- |
| GitHub | The App's slug, as in its address. |
| GitLab | The username of the token's user. |
| Forgejo | The login of the token's user. |

## Reviewing Again

The walkthrough ends with a box, **Review again**. Tick it to get a full review, as with `@<bot> review`.

On GitHub and Forgejo, everyone with write access can tick it. On GitLab, only maintainers and owners can, so everyone else asks in a comment.

## Who Gets an Answer

The bot answers people who belong to the repo or its organization. It ignores everyone else without a reply. Only owners and members can drop the learnings of an owner.

On GitLab, maintainers count as members and developers as collaborators. On Forgejo, the bot needs to be an admin of the repo to see who belongs to it. See [Forgejo](/host/forgejo/).
