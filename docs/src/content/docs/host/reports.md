---
title: Serving Reports
description: Turn on a page per PR, keep the pages private, and store them in S3 if you like.
---

A server makes [reports](/review/report/) when it knows its own address:

```ini
REPORT_URL=https://diffharbor.example.com
```

The walkthrough of a PR then links to its report under `/r/`.

## Who Can Open One

Whoever has the link can open the report. The link contains a random secret that is only in the PR's comment.

:::caution
A report contains the PR's code. Put `/r/` behind your company's sign-in as well, because links get forwarded and stay in browser histories.
:::

Leave `/reviewing.svg`, `/reviewing-light.svg` and `/reviewing-dark.svg` public. The walkthrough shows them while a review runs, and GitHub fetches them without a sign-in.

A link keeps working when the repo is renamed, but closing the PR deletes its reports.

## Storing Reports in S3

Reports are in the data directory, unless you name a bucket:

```ini
REPORT_S3_URL=https://s3.example.com/reports
REPORT_S3_ACCESS_KEY=...
REPORT_S3_SECRET_KEY=...
```

| Variable | Value |
| --- | --- |
| `REPORT_S3_URL` | `https://host/bucket`, with a prefix if you like. AWS, R2, MinIO, Garage and SeaweedFS work. |
| `REPORT_S3_ACCESS_KEY`, `REPORT_S3_SECRET_KEY` | They need `GetObject`, `PutObject` and `DeleteObject` on the objects, and `ListBucket` on the bucket. |
| `REPORT_S3_REGION` | The default is `us-east-1`. |

DiffHarbor still serves the pages itself, so keep the bucket private. Leave versioning off too, because the bucket would otherwise keep the code of deleted reports.

On the first start with S3, existing reports move into the bucket.

## Your Own S3

`compose.example.yml` has a SeaweedFS service to uncomment. Then set `REPORT_S3_URL=http://seaweedfs:8333/reports` with any key and secret, and the first report creates the bucket.

## What a Report Costs

A report adds up to 11 small calls of the [verify model](/host/models/) to the first review of a PR. Later reviews add fewer, because they explain only what changed. [Outcomes & Cost](/host/stats/#cost) shows what that comes to in your repos.
