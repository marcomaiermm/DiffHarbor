---
title: Branding Reports
description: Give the reports your logo, your colors and your own templates.
---

You can put your logo and colors on the [reports](/review/report/). Mount a folder into the container and name it:

```yaml
    environment:
      TEMPLATE_DIR: /branding
    volumes:
      - ./branding:/branding:ro
```

## Your Logo

These files replace ours:

- `logo.png`, 64 pixels wide
- `favicon.svg`
- `favicon-32x32.png`

The page shows a logo only when a template asks for it, so add a file `brand.html`:

```html
{{define "logo"}}{{logo}}{{end}}
```

It then stands at the left of the top bar.

## Your Colors

Define `theme` in `brand.html`. Your version replaces all of ours, so start from [`theme.html`](https://github.com/marcomaiermm/DiffHarbor/blob/main/internal/report/templates/theme.html) and change what you need:

```html
{{define "theme"}}<style>:root { --acc: #0b5fff; /* and the other tokens of theme.html */ }</style>{{end}}
{{define "footer"}}<footer class="py-6 text-center text-xs text-muted-foreground">Acme Engineering</footer>{{end}}
```

| Token | Colors |
| --- | --- |
| `--acc` | The focus and the current item. |
| `--major` | What to fix. |
| `--verified` | What is shown without a model. |

## Other Parts

These templates are meant to be replaced: `theme`, `logo`, `head`, `top` and `footer`. `head` adds to the page's `<head>`, and `top` is the bar above the page.

You can replace the others in [`internal/report/templates`](https://github.com/marcomaiermm/DiffHarbor/tree/main/internal/report/templates) too. They depend on the page's data, though, which can change with any version.

A file named like one of ours, such as `page.html`, replaces all of it. Files are read in the order of their names, and the last definition wins.

## Debugging

DiffHarbor checks the templates at its start and doesn't start with a broken one. Reports that already exist keep their look.
