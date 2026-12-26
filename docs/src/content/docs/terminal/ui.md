---
title: The Terminal UI
description: Go through a review in your terminal, apply its fixes and change the keys to your own.
---

`diffharbor` opens the start page in your terminal, with your reviews, the server and the keys. A review opens there too:

```sh
diffharbor
```

The list on the left has the findings by file. On the right, you see the code, the fix as a diff and why it is a finding.

## Going Through Findings

The keys follow Vim, so `5j` goes down five findings.

| Key | What it does |
| --- | --- |
| `j` `k` | Next and previous finding. |
| `}` `{` | Next and previous file. |
| `Tab` | Next open finding. |
| `l` `h` | Into the text, and back to the list. |
| `/` `n` | Search, and the next match. |
| `a` | Writes the fix into the file. |
| `d` | Done: you took care of it. |
| `x` | Skip: it is wrong or not worth it. |
| `u` | Undo, which also takes an applied fix back out. |
| `e` | Opens the line in your `EDITOR`. |
| `y` `Y` | Copies one finding, or all open ones, as a prompt for your agent. |
| `R` | Reviews again what changed. |
| `?` | All keys. |

A fix goes into the file only where the code is still the one that was reviewed. Otherwise nothing is written, and the finding shows the fix to read.

`q` leaves the page you are on. During a review, it stops the review.

## The Command Line

`:` opens a command line, and `Tab` completes. `:q` closes a page and `:qa` quits. `:12` goes to the twelfth finding, `:review full` reads the whole branch again and `:stats` shows what the review cost.

## Changing Keys

Press `?`, pick an action and press `Enter`. Then press the new keys, one or several. On the command line, this does the same:

```text
:map skip s
```

Your keys are in `diffharbor/ui.json` in your config directory. The arrow keys, `Enter` and `Esc` always work.

## Icons and Motion

The icons need a [Nerd Font](https://www.nerdfonts.com/). Without one, use plain signs with `:set icons=plain`. To stop the lighthouse, use `:set motion=off`.
