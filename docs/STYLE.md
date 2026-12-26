# How we write the docs

We speak to someone competent, calmly, and say what happens. We don't sell, reassure or apologise.

`bun run check` finds what is marked with ✓. The rest is for review.

1. **Say "you", in the present tense.** DiffHarbor is the subject when DiffHarbor acts. "We" is only for what the project plans.
   > DiffHarbor reviews a PR when it opens and on every push.

2. **The first sentence says what the thing is or does.** No "This page explains", no welcome.
   > The CLI reviews your local changes before you push.

3. **Then the shortest example that works,** then the details, then the exceptions. A rare case comes last or gets its own page.

4. **One idea per sentence, about 15 words on average, 30 at most ✓.** Join cause and effect with because, so or which: a row of short sentences reads chopped. Two or three sentences per paragraph.
   > A malicious dependency runs nothing during the install, because its scripts are off.

5. **Say the consequence, not the mechanism.** How something is stored belongs in the text only where it helps to decide.
   > Links to old reports keep working after a rename.

6. **State a limit plainly, where the reader meets it:** what doesn't work, what is missing, what is lost.
   > A CI job answers no comments.

7. **Contractions are fine.** No jokes, no exclamation marks ✓.

8. **These words stay out ✓:** simply, just, easy, powerful, seamless, blazing, please, note that, unfortunately, currently. No em dashes ✓.

9. **A heading names the task or the thing,** in Title Case. It has 1 to 5 words ✓. A long guide ends with "Debugging". What a user meets first goes into `host/troubleshooting.md`.
   > Choosing a Profile

10. **A sentence with a colon introduces a code block.** Show real output where it helps, cut with `...`, and real names, not `foo`.

11. **Lists for parallel things, tables for options.** Every column of a table has a name. Numbers only for steps or an order.

12. **A new term is bold once,** explained in the same sentence, and called the same everywhere, as in the PR comments.
    > A **finding** is one defect or nit, with its place in the code.

13. **"See X" ends the paragraph that raises the question.** No list of links at the bottom of a page.

14. **No boxes for tips or notes.** What matters is a sentence in the text. Only data loss and security get a warning, as `:::caution`.

15. **The product is DiffHarbor ✓.** The command, the image, files and the commit status are `diffharbor`, as code.

16. **The bot is `@<bot>`** in commands, because its name depends on the forge. We say "PR" for GitLab's merge requests too, except on GitLab's own pages.

17. **No other review tool is named.**

## Code blocks

- `sh` for commands to copy. `console` for commands with their output: each command starts with `$ `, and copying takes only the commands.
- Every `diffharbor …` in either, and in the text, must exist in `cmd/diffharbor` with its options ✓. Nothing is run, so run a new example once yourself.

## A new page

Write it in `src/content/docs/` with a `title` and a `description`, and add it to `sidebar.mjs`. The description is what search engines and `llms.txt` show, so it says what the reader finds.

Links start at the site's root, such as `/host/github/`. The build adds the address the site is served at.

A page or section that moves gets an entry in `moved.mjs`: released versions of DiffHarbor and comments on PRs link to it.

Tabs are the only component. Another one fails the build until it has a Markdown form in `src/lib/markdown.ts`.

## A new setting

- A variable goes into `reference/environment.md` ✓ (what `compose.example.yml` lists is checked) and is explained on its Host page.
- A key of `review.json` goes into `public/review.schema.json` and `reference/review-json.md` ✓.

## Commands

```sh
bun run dev
bun run check             # tests, build, links, wording, commands, settings
sh scripts/pictures.sh    # takes the pictures of the report again
```

After a change to the colors, paste `scripts/contrast.js` into the browser's console on a page, in light and dark. It lists text that is hard to read.
