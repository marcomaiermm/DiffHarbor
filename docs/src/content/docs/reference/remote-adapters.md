---
title: Knowledge Source API
description: The HTTP contract for a service of your own that gives the review sections of your docs.
---

You can write an HTTP service that finds sections of your docs for the review. You allow it on the server, as [Knowledge Sources](/host/knowledge/) shows. This contract is experimental and can still change.

## The Request

DiffHarbor sends the names a PR changes:

```text
POST <url>
Authorization: Bearer <token>
Content-Type: application/json

{"version": 1, "repo": "acme/api", "refs": ["https://wiki.corp/p/12", "page-12"],
 "entities": [{"name": "RefundOrder", "kind": "symbol", "hop": 0}], "max_chars": 2000}
```

| Field | Meaning |
| --- | --- |
| `version` | The version of the contract. Answer `400` to one you don't know. |
| `refs` | Links the PR names, and pages the repo's `review.json` names for this source. |
| `entities` | The names, each of the kind `symbol`, `path` or `config`. `hop` is the distance from the diff, and `0` is the diff itself. |
| `max_chars` | How long the text of a section may be. |

`refs` and `entities` are always lists, but can be empty.

:::caution
Never open a ref as an address, because it comes from the text of a PR. Take the page's id out of it, and only for hosts you own.
:::

## The Answer

Return the sections that mention one of the names:

```json
{"sections": [{"id": "page-12#window", "title": "Refunds", "url": "https://wiki.corp/p/12#window",
               "updated": "2026-05-01T12:00:00Z", "text": "markdown"}]}
```

| Field | Meaning |
| --- | --- |
| `id` | Required. A section without one is skipped. |
| `url` | The page's link with `#` and an anchor. A link to the page then finds all its sections. |
| `updated` | Optional, in RFC 3339. |
| `text` | Markdown, at most 2,000 characters. |

Answer within 10 seconds, with at most 1 MB and without a redirect. The same request should give the same sections.

You can ignore a ref or a name you can't resolve. DiffHarbor checks every section itself, so one that doesn't fit does no harm.

Ignore fields you don't know, because new ones can appear at any time. A change that breaks something raises `version`.

## An Example in Go

Run it with `ADAPTER_TOKEN` set, and put your own search in the loop:

```go
// A remote adapter: run it with ADAPTER_TOKEN set, list it as "acme acmewiki https://<host>/lookup <token>".
package main

import (
	"crypto/sha256"
	"crypto/subtle"
	"encoding/json"
	"log"
	"net/http"
	"os"
)

// Request and Section are the contract's JSON (version 1). Unknown fields are ignored.
type Request struct {
	Version  int      `json:"version"`
	Refs     []string `json:"refs"`
	Entities []struct {
		Name string `json:"name"`
		Kind string `json:"kind"`
	} `json:"entities"`
}

type Section struct {
	ID      string `json:"id"`
	Title   string `json:"title"`
	URL     string `json:"url"`
	Updated string `json:"updated,omitempty"`
	Text    string `json:"text"`
}

func main() {
	token := os.Getenv("ADAPTER_TOKEN")
	if token == "" { // else "Bearer " alone would pass
		log.Fatal("ADAPTER_TOKEN is not set")
	}
	want := sha256.Sum256([]byte("Bearer " + token))
	http.HandleFunc("POST /lookup", func(w http.ResponseWriter, r *http.Request) {
		got := sha256.Sum256([]byte(r.Header.Get("Authorization")))
		var req Request
		if subtle.ConstantTimeCompare(got[:], want[:]) != 1 ||
			json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&req) != nil || req.Version != 1 {
			http.Error(w, "no", http.StatusBadRequest)
			return
		}
		ss := []Section{}
		for _, e := range req.Entities { // your source goes here: the sections that name e.Name
			ss = append(ss, Section{ID: "wiki-" + e.Name, Title: "About " + e.Name, URL: "https://wiki.example/" + e.Name, Text: "How " + e.Name + " works"})
		}
		json.NewEncoder(w).Encode(map[string]any{"sections": ss})
	})
	log.Fatal(http.ListenAndServe(":8080", nil))
}
```
