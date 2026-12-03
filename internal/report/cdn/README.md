`jsdelivr/` holds the files the report page loads from cdn.jsdelivr.net, by their path there: the styles, fonts and
modules of the templates, Shiki's grammars of `report.Langs` and its themes. The image's build fetches them before
`go build` embeds them:

    go run ./internal/report/fetch

`report.Offline` inlines them into a CI job's report, which is read without the server. A checkout has none
(`.gitignore`): its CI reports load them from the CDN.
