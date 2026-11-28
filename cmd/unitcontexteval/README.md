# unitcontexteval

`unitcontexteval` writes the tile review (baum.review/2), or with
`-staged` the staged review (baum.review/1), of real pull requests twice, without and with the review unit context a review reads
when its pull request is in a unit (`assemble.UnitContext`), so a person can
read the two on the desktop app's review page. It is developer tooling, not
part of the `baum` binary.

```sh
go run ./cmd/unitcontexteval -cases <set.json> -clone <clone> -out <dir> -prs 1364,1427 \
  [-linear <issues.json>] [-model <name>] [-max-cost-usd 10] [-db <app.sqlite>] [-staged]
```

Everything it reads is local, so it needs no GitHub token:

- each pull request's unit is the expected unit of the session scoper's
  labelled set (`scopeeval`) that holds it with another pull request;
- its code from the clone at the head and base its latest saved review
  read, and its title, description, author and branches from the app's
  database, opened read-only; checks, comments and review threads are left
  out;
- the siblings' titles and states from the app's database and their
  summaries from the clone's review store, as the review index gives them;
- Linear issues from `-linear`, a JSON object of issues by key (`key`,
  `title`, `state`, `url`, `Description`, `Project`), read through the
  Linear source in place of a connection; without it none is read.

It runs Claude Code with your sign-in, as the desktop app does, so run it on
the host. Each pull request gets version 1, written without the unit
context, and version 2, written with it, with the same prompt
(`review-v2-public-v4`, or `review-staged-public-v7`) and no reuse between
them. It stops starting reviews
once the priced cost reaches `-max-cost-usd`: the cap is checked before
each review, so the last one can pass it by its own cost. `-with-only` writes
only the review with the unit context, as version 1, to try a prompt change
that only it reads against an earlier run's review without.

The output directory is a dataset for the real-reviews fixture
(`oss/app/README.md`, "Real reviews"): `reviews/local/<repo>.versions.sqlite`,
`index/pulls.jsonl` and `state/local/app.sqlite` with the pull requests'
rows only. `work/` keeps each review's overview input
(`<number>-with.overview-input.txt`), where the unit context is; for a
staged review, the unit context the outline read, unmasked. Add the
repository's mirror, then take the pictures, from the repository root:

```sh
git clone --mirror <clone> <dir>/repos/<owner>-<name>.git
just real-review-screens <dir> tiles 'owner/name#1364@1,owner/name#1364@2'
```

Staged reviews take `full` in place of `tiles`. The page's version history
switches between the two. The directory holds
repository code, descriptions and Linear text: keep it out of version
control.
