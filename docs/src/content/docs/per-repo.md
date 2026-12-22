---
title: Per-repo settings
description: Configure reviews per repository with .review/ and review.json.
---

Everything lives under `.review/`. `review.json` can change the paths.

| File | |
|---|---|
| `.review/rules.md` | Rules in prose for the prompt: what to report, which risks you accept. The root `AGENTS.md` (else `CLAUDE.md`) follows it. Without a rules file it stands alone. |
| `.review/skills/` | Review skills in the [Agent Skills format](https://agentskills.io/specification). On GitHub, skills in `<owner>/.github` under `.review/skills/` apply to all of the owner's repos. |
| `.review/checks.sh` | Your own checks from the base branch, run in the PR checkout with the changed files after `--`. Their output (120 lines each) goes into the prompt. The exit code doesn't count. |
| `review.json` | Settings, in the repo root. All keys are optional. |

## `review.json` reference

```json
{
  "ignore": ["drizzle/meta", "locales/*.json", "**/*.fixture.ts"],
  "profile": "chill",
  "tests": true,
  "review_model": "openai/gpt-6.1-sol",
  "verify_model": "anthropic/claude-haiku-5-5:low",
  "model_inversion": true,
  "large_pr": "all",
  "max_parts": 4,
  "passes": [{}, {"max_lines": 1500}],
  "report": "auto",
  "suggest_split": {"lines": 300, "files": 20},
  "tickets": ["ABC"],
  "knowledge": {"**": ["docs"]},
  "install_scripts": false,
  "base_branches": ["develop", "release/*"],
  "drafts": "manual",
  "learnings": {"max": 30, "max_age_days": 180, "outcomes": true},
  "gitlab_findings": "review",
  "allow_failure": true,
  "checks": [".review/checks.sh"],
  "packages": {
    "apps/web": {"min_severity": "major", "profile": "quiet"},
    "services/*": {"tests": false}
  }
}
```

| Key | |
|---|---|
| `ignore` | Globs. A path without one takes its folder. `!glob` takes paths back in: `["src/ui", "!src/ui/{chip,toast}.tsx"]`. Neither the model nor a check sees these files. |
| `profile` | `quiet`, `chill` (default) or `assertive`: which findings go inline and which fold into the review's summary. See [Review profiles](#review-profiles). |
| `min_severity` | `minor`, `major` or `critical`: findings below are dropped before verification, nowhere posted. `minor` drops the nits. |
| `tests` | Run the tests of changed packages. Unset, they run only when no CI workflow does. The same switch allows the proof test (run against the base versions of the code files, with Go, vitest, jest, `bun test` or `node --test`, and proofs and repros under `bun test` need bun on the server, the image has none) and the verifier's repro tests for major and critical findings (3 per review, one at a time, Go `-timeout=30s` inside a 60 s limit and the JS runners the 60 s limit, deleted after the run). |
| `review_model`, `verify_model` | Apply where the server sets none. The provider's key must be on the server. |
| `model_inversion` | `true` switches to another provider's model when at least as many commits say the review model's provider's AI wrote them as any other AI (Claude Code, Codex, Gemini trailers, commits that name none don't count). `false` doesn't. Default: the server's `MODEL_INVERSION`, off. A pinned `review_model` never switches. The other provider's key must be on the server. |
| `large_pr`, `max_parts` | See [Large PRs](#large-prs). |
| `passes` | Finders per part, at most 3. See [Passes](#passes). |
| `report` | `auto` (from 10 changed files), `always` or `off`. |
| `suggest_split` | See [Split suggestion](#split-suggestion). |
| `tickets` | The itsaplan or Linear projects (team keys) a PR may name. `[]` turns tickets off, the repo's own issues too. |
| `follow_ups` | Real findings [out of the PR's scope](../how-it-works/#out-of-scope). Unset: the walkthrough lists them and opens an issue on request. `text`: it only writes the issue for you to copy. `off`: none are reported. |
| `issue_template` | The template of such an issue, a file of the base branch, e.g. `docs/issue.md`. Unset: the repo's issue templates. |
| `knowledge`, `knowledge_public` | Reference docs for the review. See [Reference docs](../configuration/#reference-docs). |
| `install_scripts` | `true` runs lifecycle scripts (`postinstall`, native builds) in the checks' installs. Off by default: a dependency's script would run next to the PR's code. |
| `base_branches` | Globs of base branches whose PRs get reviewed, besides the default branch. A PR into any other (`main` → `prod`) is skipped with a green status. `@<bot> review` still reviews it. |
| `authors` | Logins whose PRs get reviewed without asking, e.g. `["alice", "bob"]`, in any case. Anyone else's PR, a fork's too, is skipped with a green status and none of its code runs. `@<bot> review` from a maintainer still reviews it. Unset: everyone's; `[]`: nobody's. The server's [`REVIEW_AUTHORS`](../configuration/#forges) holds too: a login must be in both. A `review.json` the server can't read or load counts as unset, so for a hard limit use `REVIEW_AUTHORS`. Logins here need no forge prefix: the repo is on one forge. |
| `drafts` | `manual` (default): a draft PR gets a review on `@<bot> review`, then once marked ready. `opt_in`: once someone asked with `@<bot> review`, every later push of the draft gets one too, like any PR. `off`: never, and `@<bot> review` says so. |
| `learnings` | `max`: how many of the newest learnings of the repo and of the owner a review and the chat follow, each. `0` is none, at most 100, default 30. `max_age_days`: older ones are left out. Default: any age. A learning saved before dates were kept never ages. Both only hide, nothing is deleted. `outcomes`: when a PR closes, a finding a maintainer declined (👎 by someone who can push, a resolve alone says nothing) is kept as a declined finding, and so is one a maintainer's reply decided as intended, unlikely or wrong. Those are apart from the learnings, the newest 20 per repo, shown to reviews (`max_age_days` applies, `max` does not, except that `0` hides them too). `false` only counts them. Default `true`. |
| `gitlab_findings` | `review`: the findings and the answers to fixed threads are one review, one email, after the summary as a note of its own (in the review GitLab would make it a thread to resolve). A suggestion GitLab can't place goes into the summary as code. `discussions`: each on its own, an email each. A refused suggestion is retried as plain code on its line. Default: the server's `GITLAB_FINDINGS`. |
| `allow_failure` | `true` (default): where the `diffharbor` commit status would fail (a failed or stopped review, a conflict with the base branch, tests or a build that failed) it posts success, its text unchanged, such as "Blocked · conflict with main" or "Review failed". GitLab counts the status as a job of the pipeline, so it never turns a pipeline red. `false`: it fails. Both forges. |
| `rules`, `skills`, `checks` | Other paths for the files above. `rules` takes a list too, up to 8 files, e.g. `["docs/conventions.md", "CONTRIBUTING.md"]`: all go into the prompt, about 8000 characters together. |
| `syntax_theme` | The report's code colors: `{"light": "…", "dark": "…"}`, [Shiki theme](https://shiki.style/themes) names. |
| `packages` | Overrides per monorepo part. The longest glob wins. |

- For validation and completion in your editor, add `"$schema": "https://marcomaiermm.github.io/DiffHarbor/review.schema.json"` as the first key. The server ignores it.
- A broken `review.json` falls back to the defaults and says so in the review footer.


## Review profiles

Reviews report defects (critical, major, minor) and nits. The profile decides what goes inline as a thread and what folds into the review's summary.

| `profile` | Inline | Folded into the summary |
|---|---|---|
| `quiet` | critical, major | minor, nits |
| `chill` (default) | critical, major, minor | nits |
| `assertive` | everything, nits too | |

- **Nits:** naming, readability, a dead branch, an idiom of the codebase the change ignores. At most 5 per pass and never in place of a defect.
- **Inline** means on a diff line. A finding outside the diff goes into the summary whatever the profile.
- **Folded** findings stay in the summary, and the prompt for AI agents still has them. They have no thread: a later review of the file may report one again, and an incremental review that finds only folded ones posts nothing.
- **`min_severity`** drops findings before any of this, `minor` the nits.
- **`design`** places the [design findings](../how-it-works/#verification) whatever the profile: `inline`, `summary` or `off`. Unset, they go like any minor finding. Per package too. On a push `inline` still folds unless the profile is `assertive`.

Folded under every profile:

- A kept defect for which the verifier names nothing that reaches it in normal operation, `assertive` too, unless it is major or critical.
- On a push, minor findings under `chill` too. Most of a push fixes earlier findings, and the edge cases of each fix would open the next round of threads.
- What goes beyond 5 inline findings per run. Critical and major ones all stay inline, the most severe others fill what is left.

### Merge risk

Below the walkthrough, its comment shows a score from 0 to 5, computed from what is still open, not by the model.

| Score | Open | Colour |
|---|---|---|
| 0 | nothing | green |
| 1 | only nits, folded ones too | green |
| 2 | a minor finding | yellow |
| 3 | one major | yellow |
| 4 | two majors or failing tests | red |
| 5 | any critical | red |

- Findings from earlier reviews that are still open count by their severity, a minor if unknown.
- The `diffharbor` commit status adds the score when the text fits GitHub's 140 characters. A PR that gets a report page takes the page's merge status instead: failure only when a failed run or a conflict blocks the merge (success under `allow_failure`, the default), otherwise success, with the short form, such as "Waits · 3 open items", as its text. Files a review part failed to read are the gap in the review there, an open item, not a failure.

### Who sets the profile

The first that sets a profile wins:

1. `@<bot> review quiet` (also `review all assertive`): this review only.
2. The PR description: a line `review: quiet`, typed by hand or a ticked box of the PR template. Unticked boxes and HTML comments don't count, so a template can offer all three:

   ```markdown
   - [ ] review: quiet
   - [x] review: chill
   - [ ] review: assertive
   ```

3. `packages` in `review.json`, by path.
4. `profile` in `review.json`.

The review footer names a profile set by the comment or the description.

## Large PRs

A diff over 60k characters can be reviewed in parts. Each part costs about one normal review.

- The files of a folder stay together.
- A file over 60k is cut at its hunks, a hunk over 60k at its lines.
- Each part gets its own review and verify pass. The findings are merged, most severe first.
- When the code graph indexed the repo, each part's prompt lists the declarations it changes that other parts' files use, and the uses in its files of declarations other parts change, up to 30 each way. The reviewer is asked to report a break across parts on the line that causes it. Without an index the list is left out.

| `large_pr` | |
|---|---|
| `all` (default) | Always in parts. |
| `ask` | Code up to 60k first. On GitHub the walkthrough offers a checkbox to review all files in parts. On both forges `@<bot> review all` does the same. Later pushes keep reviewing in parts. |
| `off` | Never. |

`max_parts`: default 4, at most 8, or `"auto"`. Files past the last part are left out of the review.

`"auto"` reviews as many parts as the diff needs, up to 32. It costs more tokens and time: about one normal review per part, and parts run 2 at a time. A 1 MB diff is about 17 parts, so about 17 reviews' worth of tokens. While it runs, other reviews and answers in the same repo wait. 32 parts are sized to fit the server's 9-hour job limit, which still cancels a review that runs longer. They hold at most about 1.9 MB of diff, less when files don't pack well: whatever doesn't fit is left out.

## Passes

Each pass is a finder with tools, followed by its second look. One verify pass checks the findings of all of them. Without `passes` there is one, the review model's.

```json
"passes": [{}, {"max_lines": 1500}]
```

| Key | |
|---|---|
| `model` | Unset: the second model of the review model's provider, e.g. `openai/gpt-6-luna:high`. A server that sets `REVIEW_MODEL` sets this one too. |
| `again` | `false`: no second look. |
| `min_lines`, `max_lines` | Run only on PRs with that many changed lines in the reviewed files. |
| `paths` | Globs of changed files the pass runs for, e.g. `["**/auth/**", "migrations/**"]`. With a size too, the pass runs when either holds. |
| `focus` | What the pass looks for first: `security`, `data` (races, resources, state), `contracts` (callers, API shapes, docs) or `design`. Unset: everything. |
| `when` | `risky`: run only on a PR the server rates risky from its diff (migrations, auth or permission code, destructive SQL, SQL built from values, hard-coded secrets, removed checks). The other gates still hold. The rating ignores `ignore`. |

- The first entry is the review model's and always runs. It takes `again` only.
- A pass for big PRs and risky paths: `{"min_lines": 400, "paths": ["**/auth/**"]}`.
- A security pass for risky PRs only: `{"when": "risky", "focus": "security"}`.
- A further pass reads the files in reverse order.
- The verify pass drops a finding that another pass reported too.

Measured on four PRs of this repo with 41 known defects, per run:

| Second pass | More defects found | More cost |
|---|---|---|
| `openai/gpt-6-luna:high` | about 1.5 | 14% |
| `openai/gpt-6.1-terra:medium` | about 3 | 80% |

Mostly they find the same defects the first pass found.

## Split suggestion

The AI suggests splitting a big PR into PRs that could each merge on their own. Off by default.

```json
"suggest_split": {"lines": 300, "files": 20}
```

| Key | |
|---|---|
| `lines` | Changed lines from which it suggests. |
| `files` | Changed files from which it suggests. |
| `count` | Which files count, by class: `code`, `test`, `data` (JSON, YAML, TOML, CSV, XML), `bulk` (stylesheets, notebooks, translations, seeds), `doc`. Default `["code"]`. |
| `skip` | Globs, like `ignore`, of files that don't count. `"!glob"` counts a file whatever its class. |

- **Either one is enough**: 400 lines in 3 files or 25 files with 100 lines both get a suggestion.
- **Only code counts by default**: thorough tests, fixtures or docs are no reason to split.
- Lockfiles, generated, ignored and deleted files never count.

```json
"suggest_split": {"lines": 300, "count": ["code", "test"], "skip": ["migrations/**", "!deploy/**/*.yaml"]}
```

## Monorepos

- Checks run per package: the nearest `package.json` or `go.mod`, at most 5 packages. They install once per lockfile.
- The `AGENTS.md` (else `CLAUDE.md`) files in the folders above the changed files are added to the rules, at most 5.
