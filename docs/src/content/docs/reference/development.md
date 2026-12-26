---
title: Contributing
description: Build and test DiffHarbor, change the report's styles or the docs, and open a pull request.
---

DiffHarbor is written in Go. Clone the repo and run the tests and the linter:

```sh
go test ./...
go run github.com/golangci/golangci-lint/v2/cmd/golangci-lint@v2.16.0 run ./...
```

`diffharbor dry` reviews `git diff HEAD` in the current folder and prints the findings as JSON, without a server or a forge.

## The Report's Styles

The report's CSS is compiled. After you change `internal/report/styles.css` or a class in a template, compile it again:

```sh
go generate ./internal/report
```

That needs [Tailwind's standalone CLI](https://github.com/tailwindlabs/tailwindcss/releases/tag/v4.3.4) 4.3.4 as `tailwindcss` in your `PATH`, not the npm package. The Docker build fails while `styles.gen.css` is out of date.

## The Report's Components

The page is made of shadcn/ui's components. `internal/report/shadcn.css` has their classes, and the templates combine them. To update them, run this and read the diff:

```sh
go run ./internal/report/shadcn
go generate ./internal/report
```

Our own variants are in `internal/report/ui.css`.

## The Docs

This site is in `docs/`, and `docs/STYLE.md` has the rules for its texts. This checks links, wording, commands and settings:

```sh
cd docs
bun install
bun run check
```

## Pull Requests

Pull requests are welcome. Before the first one is merged, you sign the [CLA](https://github.com/marcomaiermm/DiffHarbor/blob/main/CLA.md). [CONTRIBUTING.md](https://github.com/marcomaiermm/DiffHarbor/blob/main/CONTRIBUTING.md) says where bugs, questions and ideas go.
