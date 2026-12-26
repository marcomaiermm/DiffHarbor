---
title: Checks
description: Which linters, type checks and tests DiffHarbor runs on a PR, and how to add your own.
---

DiffHarbor runs your repo's type check, linter and tests, and adds tools of its own for the changed files. You don't configure them.

These come from your repo, with its versions and settings:

| For | Checks |
| --- | --- |
| JavaScript, TypeScript | tsc, Biome or ESLint, and the tests in Vitest or Jest |
| Go | `go test` |

These come with DiffHarbor and run when a PR changes files they fit:

| For | Checks |
| --- | --- |
| JavaScript, TypeScript | Oxlint, Fallow |
| Go | gofmt, vet, Staticcheck, golangci-lint, deadcode |
| Shell, Lua, SQL | ShellCheck, Luacheck, Squawk for Postgres |
| CI workflows | actionlint, zizmor |
| Secrets, dependencies | Gitleaks, OSV-Scanner |

golangci-lint and Luacheck use your repo's config if it has one.

Code in other languages is reviewed too, but has no checks of its own. Add them with a script. The image has Go and Node, and the script has to bring anything else.

## Adding Your Own

Write a script to `.review/checks.sh`. It runs in the checkout of the PR, with the changed files after `--`:

```sh
#!/bin/sh
shift # the --
./scripts/check-translations "$@"
```

The review reads the first 120 lines of its output, and the exit code doesn't count. The script comes from the base branch.

To run several scripts, or one in another place, list them:

```json
{ "checks": [".review/checks.sh", "scripts/lint.sh"] }
```

## Tests

`tests` decides whether tests run:

| `tests` | When tests run |
| --- | --- |
| unset | Only when no CI workflow runs them already. |
| `true` | Always. |
| `false` | Never. That also turns off the tests of the [verification](/review/verification/). |

Tests that need Docker, such as with Testcontainers, need the `dind` service. See [Running the Server](/host/server/).

## Installing Dependencies

The checks install the PR's dependencies first, without lifecycle scripts such as `postinstall`. A malicious dependency therefore runs nothing during the install.

If your checks need those scripts, for a native build for example, turn them on:

```json
{ "install_scripts": true }
```

A dependency's script then runs next to the PR's code. For private packages, see [npm Registries](/host/npm-registries/).

## Monorepos

Checks run per package, which is the nearest folder with a `package.json` or `go.mod`. At most 5 packages with a `package.json` and 5 with a `go.mod` are checked per review. Dependencies are installed once per lockfile.
