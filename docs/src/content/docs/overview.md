---
title: What's DiffHarbor
description: DiffHarbor is an AI code review for GitHub, GitLab and Forgejo that you host yourself. It runs your checks and verifies every finding.
---

DiffHarbor reviews pull requests on GitHub, GitLab and Forgejo. You host it yourself, and a second model checks every finding against the code before it is posted.

![The report of a pull request: it is blocked by a failed test, and a map shows the parts it changes](/pictures/report.webp)

## What You Get

- **Findings** are comments on the lines they are about, often with a fix you can commit from the PR.
- **The walkthrough** is one comment that sums up the PR and lists what is still open.
- **The commit status** `diffharbor` shows the result next to your other checks.
- **The report** is an optional page per PR, with a reading order, a map of the change and what blocks the merge.

This is the middle part of a walkthrough:

> **Merge Risk:** 🟡 3/5 · 1 major, 1 minor open · up to `abc1234`
>
> **Open: 2**
>
> - **🟠 Major** · `itemDbFetch` waits without a timeout · `api/items.go:88` · new
> - **🟡 Minor** · Retry loop never backs off · `api/retry.go:41`

After a push, DiffHarbor reviews only what changed and resolves the threads of findings you fixed. A rebase starts no new review.

If you got a finding and wonder what to do with it, see [When You Get a Finding](/review/chat/#when-you-get-a-finding).

## Your Checks

DiffHarbor runs your repo's type check, linter and tests, and adds tools of its own for the changed files. Their output goes into the review. See [Checks](/repo/checks/).

## Your Rules

You write in prose what to report and what to leave alone. When you correct the bot in a thread, it remembers that for the next review. See [Rules & Skills](/repo/rules/) and [Learnings](/review/learnings/).

## Three Ways to Run It

| Way | Where it runs | Good for |
| --- | --- | --- |
| [Server](/quick-start/) | One container on your machine | A team. It answers comments and learns. |
| [CI job](/ci/overview/) | In the PR's own pipeline | A single repo without a server. |
| [CLI](/terminal/cli/) | In your terminal, on a DiffHarbor server | Reviewing before you push, also by a coding agent. |

There is no hosted service. The image is for x86-64 only.

## Where Your Code Goes

Your code goes to your server and to the model provider you choose. That can be OpenAI, Anthropic, DeepSeek, AWS Bedrock, Azure OpenAI or a gateway of your own. For the rest of the traffic, see [What Leaves the Server](/host/security/#what-leaves-the-server).

:::caution
The checks and the agent run the PR's code. Install DiffHarbor only on repos whose PR authors you trust, or list those authors. See [Security](/host/security/).
:::

## License

DiffHarbor is under the [Functional Source License, FSL-1.1-ALv2](https://github.com/marcomaiermm/DiffHarbor/blob/main/LICENSE.md). You can use it, change it and run it for your company, but you can't offer it as a competing product or service. Each version becomes Apache-2.0 two years after its release.
