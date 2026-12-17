# Ferret

Find broken links in your Markdown before your readers do.

Ferret checks every link in a repository's Markdown (links to other files, links to headings like `#install`, and links to web pages) and ferrets out the broken ones. It is one small binary with no dependencies, fast enough to check thousands of files in a second offline, and polite to the sites it checks.

Documentation rots quietly. A file gets renamed, a heading gets reworded, a page moves, and the link that pointed at it keeps looking fine until someone clicks it. Most link checkers catch the dead web page. Fewer catch the `#instal` link that should be `#install`, or `docs/API.md`, which works on a Mac and breaks on GitHub because the file is `docs/api.md`. Ferret catches both and suggests the fix.

```console
$ ferret
README.md
  3:33     ✗ docs/getting-started.md#instal  no heading or anchor #instal in docs/getting-started.md (did you mean docs/getting-started.md#install?)
  4:17     ✗ docs/API.md  wrong letter case (did you mean docs/api.md?)
  4:47     ✗ faq  no definition for reference [faq]

docs/getting-started.md
  5:65     ✗ ../CONTRIBUTING.md  file not found: CONTRIBUTING.md

Checked 5 links in 3 files: 4 broken.
```

## Install

With Go 1.24 or newer:

```bash
go install github.com/ryanputraa/ferret/cmd/ferret@latest
```

Or download a binary for Linux, macOS or Windows (amd64 or arm64) from the [releases page](https://github.com/ryanputraa/ferret/releases), or build from a clone with `go build ./cmd/ferret`.

## Quick start

Run it at the root of a repository:

```bash
ferret             # every .md, .markdown and .mdx file here and below, web links included
ferret -offline    # files and headings only: no network, fast enough for a pre-commit hook
```

[examples/sample.md](examples/sample.md) has one of each problem Ferret finds. In a clone of this repository:

```console
$ ferret -offline examples/sample.md
examples/sample.md
  17:45    ✗ setup.md  file not found: examples/setup.md
  18:48    ✗ #faq  no heading or anchor #faq in examples/sample.md
  19:63    ✗ ../README.md#faq  no heading or anchor #faq in README.md
  20:35    ✗ spec-link  no definition for reference [spec-link]
  21:74    ✗ ../Readme.md  wrong letter case (did you mean ../README.md?)

Checked 8 links in 1 file: 5 broken.
```

Each line gives the line and column of the link, the link as written, and what is wrong with it.

## What it checks

| Finding | What Ferret says | Result |
| --- | --- | --- |
| A file or folder that does not exist | `file not found: docs/setup.md` | broken |
| A path whose letter case differs from the file on disk | `wrong letter case (did you mean docs/api.md?)` | broken |
| A heading that does not exist | `no heading or anchor #instal in docs/guide.md (did you mean docs/guide.md#install?)` | broken |
| A reference link with no definition | `no definition for reference [faq]` | broken |
| A web page that is gone | `404 Not Found`; also `410` and other 4xx and 5xx, an unknown host, a refused connection or a timeout, with a `503` and network errors retried first | broken |
| A web page behind a login or a bot wall | `401` or `403` | warning |
| A host still rate limiting after every retry | `429` | warning |
| A page that moved permanently, with `-warn-redirects` | `moved permanently, update the link → NEW-URL` | warning |
| A missing `#fragment` on a web page, with `-remote-anchors` | `no anchor #FRAGMENT on the page` | warning |

More on each kind of link:

- **Files:** `[guide](docs/guide.md)`, images, folders, and links from the repository root like `/docs/guide.md` (set the root with `-root`). Every part of the path is checked for letter case, because macOS and Windows ignore case and GitHub does not.
- **Headings:** `#getting-started` in the same file or another one, using the slugs GitHub generates: punctuation and most emoji are dropped, and repeated headings get `-1`, `-2` suffixes. Headings in block quotes, setext headings (underlined with `===`) and `<h1>` to `<h6>` elements count. So do `id` and `name` anchors in HTML, GitHub's `user-content-` prefix, and line links like `#L10-L20`.
- **References:** `[text][label]` and `[label][]` with no `[label]: ...` definition, which GitHub shows as plain brackets. A lone `[label]` is left alone, since square brackets are common in prose.
- **Web pages:** each URL is fetched once, however many files use it. Ferret sends `HEAD` first, falls back to `GET` when a server mishandles `HEAD`, as many do, and follows redirects.

Links in fenced code, indented code, inline code, HTML comments and front matter are left alone, so examples in your docs are never reported. So are link titles, link text and image alt text. Links that are not `http` or `https`, like `mailto:`, are skipped, as are `localhost`, private network addresses, `example.com` and its siblings, and reserved names under `.test`, `.example`, `.invalid` and `.localhost`.

### Being a good neighbour

Link checkers that run on every push can hammer the same sites. Ferret sends at most 2 requests at a time to any one host and 16 in total. When a host answers `429` or `503` with `Retry-After`, it pauses every request to that host for as long as asked. It can also cache working links, so repeated runs skip them. Its User-Agent says what it is.

## Usage

```bash
ferret README.md docs/                     # just these files and folders
ferret -warn-redirects                     # also flag links that moved permanently
ferret -strict                             # fail on warnings too
ferret -ignore '^https://twitter\.com/'    # don't check links that match a regular expression
ferret -exclude 'docs/archive/**'          # don't scan these files
ferret -format json -all > links.json      # every link and its result, for other tools
```

`ferret -h` lists every flag. Flags may come before or after the paths.

`.git`, `node_modules`, `vendor`, virtualenvs and other dependency folders are never scanned. A file you name on the command line is always checked, even if an `exclude` pattern matches it.

### Output formats

`-format` picks one. The default is `github` inside GitHub Actions and `text` everywhere else.

- `text`: grouped by file, as above. Colors are off when the output is not a terminal, with `-no-color`, or when `NO_COLOR` is set.
- `github`: one annotation per problem, so broken links show on the right line of a pull request's diff.

  ```text
  ::error file=README.md,line=4,col=17,title=Broken link::docs/API.md: wrong letter case (did you mean docs/api.md?)
  ```

- `markdown`: a table, for a job summary or a pull request comment. Inside GitHub Actions the table is also added to the job summary with any other format; with `-format markdown`, redirect it there yourself (`>> "$GITHUB_STEP_SUMMARY"`), so it is not added twice.
- `json`: a summary and the findings, each with a `fix` when Ferret has a suggestion. Add `-all` to list working and skipped links too.

  ```json
  {
    "file": "README.md",
    "line": 4,
    "col": 17,
    "link": "docs/API.md",
    "kind": "inline",
    "result": {
      "status": "broken",
      "reason": "wrong letter case",
      "fix": "docs/api.md"
    }
  }
  ```

### Exit status

| Code | Meaning |
| --- | --- |
| 0 | No broken links. Warnings alone pass unless `-strict` is given. |
| 1 | At least one broken link, or with `-strict`, at least one warning. |
| 2 | The run itself failed: a bad flag, path or settings file, or the run was interrupted before every link was checked. |

## Settings

Put settings in `.ferret.json` at the repository root, or name a file with `-config`. Flags override them. Every field is optional. A misspelled field, an invalid regular expression or an out-of-range number is an error rather than being ignored.

```json
{
  "ignore": ["^https://www\\.linkedin\\.com/"],
  "exclude": ["CHANGELOG.md", "docs/archive/**"],
  "root": ".",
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
  "cache": ".cache/ferret.json",
  "cacheTTL": "24h"
}
```

| Field | Flag | Default | Meaning |
| --- | --- | --- | --- |
| `ignore` | `-ignore` | none | Regular expressions matched against each link as written. Matching links are skipped. |
| `exclude` | `-exclude` | none | Globs of files not to scan. `*` stays within a folder, `**` crosses folders, and a pattern with no `/` matches that name anywhere, as in `.gitignore`. |
| `root` | `-root` | `.` | The folder that links starting with `/` are resolved from. |
| `timeout` | `-timeout` | `15s` | Time limit for each web request. |
| `concurrency` | `-concurrency` | `16` | Web requests in flight in total. |
| `perHost` | `-per-host` | `2` | Web requests in flight to one host. |
| `retries` | `-retries` | `2` | Extra tries after a `429`, a `503` or a network error. |
| `maxRetryWait` | | `30s` | The longest `Retry-After` Ferret will wait for. |
| `headers` | | none | Extra headers for each host. `${NAME}` is read from the environment, so tokens stay out of the file. |
| `accept` | `-accept` | none | HTTP status codes that count as working, such as `403` for a site that blocks every bot. |
| `anchors` | `-no-anchors` | `true` | Check `#fragments` in links to local files. |
| `remoteAnchors` | `-remote-anchors` | `false` | Fetch web pages to check `#fragments` in links to them. |
| `warnRedirects` | `-warn-redirects` | `false` | Warn about permanent redirects, so links can be updated. |
| `cache` | `-cache` | none | A file that remembers working web links between runs. Broken links are never cached, so a fix shows up on the next run. |
| `cacheTTL` | `-cache-ttl` | `24h` | How long a cached link counts as working. |
| `userAgent` | `-user-agent` | `ferret/VERSION (link checker; +https://github.com/ryanputraa/ferret)` | The User-Agent header to send. |

[examples/.ferret.json](examples/.ferret.json) is a starting point for your own settings.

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
          path: .cache/ferret.json
          key: ferret-${{ github.run_id }}
          restore-keys: ferret-
      - uses: ryanputraa/ferret@v0.1.0
        with:
          args: -cache .cache/ferret.json
```

| Input | Default | Meaning |
| --- | --- | --- |
| `args` | `.` | Flags and paths for Ferret, split on spaces, like `-offline docs`. |
| `version` | the action's own version | The Ferret release to run, like `v0.1.0`, or `latest`. |

At a release tag, the action downloads that release's binary and checks it against the release's checksums, so it needs no Go toolchain. Used at a branch or a commit instead, it builds Ferret from that commit's source.

Inside Actions, Ferret prints each problem as an annotation on its line, so broken links show in the pull request's diff, and writes a table of them to the job summary.

To use Ferret without the action, install it with `go install` or download a release binary, and run `ferret` in a step.

## FAQ and limitations

**A link works on GitHub, but Ferret says it is broken.** Ferret reads Markdown with a fast scanner that follows CommonMark and GitHub's rules closely, but it is not a full renderer, so unusual HTML blocks and deeply nested containers can come out differently. Please open an issue with the Markdown that tripped it up. Until it is fixed, `-ignore` skips the link.

**A link to a heading on a web page is reported missing, but the heading is there.** Some sites build their headings with JavaScript after the page loads. That is why missing fragments on web pages are only ever warnings, and why they are not checked at all unless you pass `-remote-anchors`. Fragments that a page's scripts handle, like `#/route` or GitHub's `#L10` line links, are skipped.

**A site answers 403 to every request.** Some sites block anything that is not a browser, so Ferret reports `401` and `403` as warnings. Use `-accept 403` to count them as working, or `-ignore` to skip the site.

**Why are links to `example.com` not checked?** Those domains are reserved for examples, so a link to one is almost always a placeholder. The same goes for `localhost`, private addresses and reserved names like `.test`.

**Does it read `.gitignore`?** No. Ferret skips `.git`, `node_modules`, `vendor` and other dependency folders on its own. Use `exclude` for build output or anything else you don't want scanned.

**Does it check HTML, reStructuredText or AsciiDoc files?** No, only Markdown (`.md`, `.markdown` and `.mdx`). A link from Markdown to any other kind of file is checked to exist, and a link into another Markdown file is checked down to the heading.

**Does it handle wiki links or MDX components?** No. `[[Page]]` and JSX are left alone. Links written in Markdown or HTML inside an `.mdx` file are checked.

## How it compares

[lychee](https://github.com/lycheeverse/lychee) is a fast, mature checker for many file types, and [markdown-link-check](https://github.com/tcort/markdown-link-check) fits neatly into Node projects. Ferret is narrower: it focuses on Markdown repositories, checks heading links across files with GitHub's slug rules, catches letter-case mistakes and undefined references, suggests fixes, and has per-host limits and `Retry-After` handling on by default.

## Development

```bash
go test -race ./...
go vet ./...
golangci-lint run
go run ./cmd/ferret -offline .
```

The tests need no network. Web checks run against local test servers, including servers that reject `HEAD`, rate-limit, redirect in a loop and hang. The Markdown scanner is fuzzed with `go test -fuzz FuzzParse ./internal/markdown`.

To release, add the version's section to [CHANGELOG.md](CHANGELOG.md) and push a tag like `v0.1.0`. The release workflow runs the tests, builds the binaries and publishes them with that section as the release notes.

## License

MIT. See [LICENSE](LICENSE).
