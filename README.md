# tautan

Find broken links in your Markdown before your readers do.

tautan (Indonesian for "link") checks every link in a repository's Markdown: links to other files, links to headings (`#install`), and links to web pages. It is one small binary with no dependencies, quick enough to run on every push, and polite to the sites it checks.

```
$ tautan
docs/guide.md
  14:22    ✗ ../CONTRIBUTING.md#tests  no heading or anchor #tests in CONTRIBUTING.md
  31:9     ✗ https://example.org/old-page  404 Not Found
  52:40    ! https://example.org/moved  moved permanently, update the link → https://example.org/new

README.md
  8:15     ✗ docs/setup.md  file not found: docs/setup.md

Checked 214 links in 17 files: 3 broken, 1 warning. (6 skipped)
```

## What it checks

- **Files:** `[guide](docs/guide.md)`, images, and links from the repository root like `/docs/guide.md`. A link whose letter case differs from the file on disk is reported, because it works on macOS and Windows and then breaks on GitHub.
- **Headings:** `#getting-started` in the same file or another one, using the same slugs GitHub generates, including the `-1`, `-2` suffixes for repeated headings, and `id` or `name` anchors in inline HTML.
- **Web pages:** each URL once, however many files use it. `HEAD` first, then `GET` when a server answers `HEAD` wrongly, as many do. Redirects are followed.
- **Reference links:** `[text][label]` with no `[label]: ...` definition, which GitHub shows as plain brackets.

Everything in fenced code, inline code, HTML comments and front matter is left alone, so examples in your docs are never reported. `mailto:` links, `localhost`, private network addresses and reserved names like `.test` and `.example` are skipped.

### Being a good neighbour

Link checkers that run on every push can hammer the same sites. tautan sends at most 2 requests at a time to any one host (16 in total), waits as long as a `429` or `503` response asks in `Retry-After`, and can cache working links so repeated runs skip them. Its User-Agent says what it is.

## Install

```bash
go install github.com/ryanputraa/tautan/cmd/tautan@latest
```

Or build from a clone with `go build ./cmd/tautan`. Go 1.24 or newer.

## Usage

```bash
tautan                         # every .md, .markdown and .mdx file under the current directory
tautan README.md docs/         # just these
tautan -offline                # files and headings only, no network: fast enough for a pre-commit hook
tautan -warn-redirects         # also flag links that moved permanently
tautan -strict                 # fail on warnings too
tautan -format json -all > links.json
```

`.git`, `node_modules`, `vendor` and virtualenvs are never scanned.

The exit code is 0 when everything works, 1 when a link is broken (or, with `-strict`, when anything is reported), and 2 when the run itself fails, such as a bad flag or settings file.

### Broken or a warning?

| Finding | Result |
| --- | --- |
| Missing file, missing heading, undefined reference | broken |
| 404, 410 and other 4xx; 5xx after retries; unknown host; connection refused; timeout | broken |
| 401 or 403 (a login wall or a site that blocks bots) | warning |
| 429 after all retries | warning |
| Permanent redirect, with `-warn-redirects` | warning |
| Missing `#fragment` on a web page, with `-remote-anchors` | warning, since some pages build headings with JavaScript |

A site that blocks every automated request can be accepted with `-accept 403`, or left out with `-ignore`.

## Settings

Put settings in `.tautan.json` at the repository root; flags override them. Every field is optional, and a misspelled field is an error rather than being ignored.

```json
{
  "ignore": ["^https://www\\.linkedin\\.com/"],
  "exclude": ["CHANGELOG.md", "docs/archive/**"],
  "timeout": "10s",
  "concurrency": 16,
  "perHost": 2,
  "retries": 2,
  "maxRetryWait": "30s",
  "headers": {
    "api.github.com": { "Authorization": "Bearer ${GITHUB_TOKEN}" }
  },
  "accept": [429],
  "anchors": true,
  "remoteAnchors": false,
  "warnRedirects": true,
  "cache": ".cache/tautan.json",
  "cacheTTL": "24h"
}
```

- `ignore` holds regular expressions matched against the link as written.
- `exclude` holds globs of files: `*` stays within a folder, `**` crosses folders, and a pattern with no `/` matches that name anywhere, as in `.gitignore`.
- `headers` go to one host each. `${NAME}` is read from the environment, so tokens stay out of the file.
- `cache` keeps working web links for `cacheTTL`. Broken links are never cached, so a fix shows up on the next run.

[examples/sample.md](examples/sample.md) shows one of each problem, and [examples/.tautan.json](examples/.tautan.json) is a starting point for your own settings.

## GitHub Actions

```yaml
name: links
on:
  push:
  pull_request:
  schedule:
    - cron: "0 3 * * 1"   # weekly, to catch sites that disappear

jobs:
  links:
    runs-on: ubuntu-latest
    steps:
      - uses: actions/checkout@v4
      - uses: actions/cache@v4
        with:
          path: .cache/tautan.json
          key: tautan-${{ github.run_id }}
          restore-keys: tautan-
      - uses: ryanputraa/tautan@main
        with:
          args: -cache .cache/tautan.json
```

Inside Actions, tautan prints each problem as an annotation on the line it is on, so broken links show up in the pull request's diff, and writes a table of them to the job summary.

To use it without the action, install it with `go install` as above and run `tautan` in a step.

## How it compares

[lychee](https://github.com/lycheeverse/lychee) and [markdown-link-check](https://github.com/tcort/markdown-link-check) are mature and check more file types. tautan stays small and focused on Markdown repositories: it checks heading anchors across files with GitHub's slug rules, catches letter-case mistakes and undefined references, and has per-host limits and `Retry-After` handling on by default.

## Development

```bash
go test -race ./...
go vet ./...
go run ./cmd/tautan -offline .
```

The tests need no network. Web checks run against local test servers, including servers that reject `HEAD`, rate-limit, redirect in a loop and hang.

## License

MIT
