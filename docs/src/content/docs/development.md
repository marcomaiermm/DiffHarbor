---
title: Development
description: Tests, linting, contributing and license.
---

```sh
go test ./...
go run github.com/golangci/golangci-lint/v2/cmd/golangci-lint@v2.15.0 run ./...
```

- `diffharbor dry` in a checkout reviews `git diff HEAD` and prints the findings as JSON.
- The report's CSS is compiled. After changing `internal/report/styles.css` or a class in a template, run `go generate ./internal/report`. It needs [Tailwind's standalone CLI](https://github.com/tailwindlabs/tailwindcss/releases/tag/v4.3.4) 4.3.4 as `tailwindcss` on the `PATH`. The npm package resolves `tailwindcss` from whatever `node_modules` is nearby. The Docker build fails while `styles.gen.css` is stale.
- The page's components are shadcn/ui's. `internal/report/shadcn.css` holds their classes, one utility per part (`cn-card`, `cn-card-header`, `cn-card-title`), and the templates compose the parts. To update them, run `go run ./internal/report/shadcn` and then `go generate ./internal/report`, and read the diff. The parts that need more than one utility, and our own variants, are in `internal/report/ui.css`.

## Contributing

Pull requests are welcome. Before the first one is merged, you sign the [CLA](https://github.com/marcomaiermm/DiffHarbor/blob/main/CLA.md). Where bugs, questions, ideas and pull requests go: [CONTRIBUTING.md](https://github.com/marcomaiermm/DiffHarbor/blob/main/CONTRIBUTING.md).

## License

Community Edition under the [Functional Source License, FSL-1.1-ALv2](https://github.com/marcomaiermm/DiffHarbor/blob/main/LICENSE.md): use it, change it, run it for your company. You may not offer it as a competing commercial product or service. Each version becomes Apache-2.0 two years after its release.
