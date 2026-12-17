# Changelog

All notable changes to Ferret are listed here. The format follows
[Keep a Changelog](https://keepachangelog.com/en/1.1.0/), and versions follow
[Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [Unreleased]

### Changed

- Renamed the project from tautan to Ferret: the command is now `ferret`, the Go module is
  `github.com/ryanputraa/ferret` (`cmd/ferret`), the action is `ryanputraa/ferret`, the settings
  file is `.ferret.json`, the suggested cache file is `.cache/ferret.json`, and release binaries
  are named `ferret_<os>_<arch>`.

### Fixed

- Headers from `headers` are no longer sent to another host when their host redirects there.
  Go's HTTP client only drops `Authorization` and cookies on such a redirect, so a token in a
  header like `PRIVATE-TOKEN` followed the redirect. Host names in `headers` now match in any
  letter case.
- A long line of inline links that never close, like `[a](b[a](b...`, or of titles or `<...>`
  destinations that never close, is read in linear time again instead of quadratic time.
- An unknown `-format` is reported before any link is checked, instead of after every web
  link has been requested.
- The action passes patterns in `args`, like `-exclude docs/archive/**`, to Ferret as written.
  The shell used to expand them into the files they matched, so all but the first of those
  files were checked as if named on the command line.
- Links to one host written in different letter case, like `Docs.Site.dev` and `docs.site.dev`,
  share that host's request limit and `Retry-After` pause instead of each getting their own.
- A directory named on the command line that is a symbolic link is checked. It used to be
  skipped, so the run passed with no files checked.
- `accept` works for `429` and `503`, as in the settings example: those were retried and
  reported whatever `accept` said.
- Links to different `#fragments` of one web page are one request unless `-remote-anchors` is
  on, instead of one request for each fragment.

## [0.1.0] - 2026-12-16

The first release.

### Checks

- Links to files and folders, including links from the repository root like `/docs/guide.md`,
  with every part of the path checked for letter case so links that only work on macOS and
  Windows are caught.
- Links to headings, in the same file or another one, with GitHub's slug rules: repeated
  headings get `-1`, `-2` suffixes, and headings in block quotes, setext headings and `<h1>` to
  `<h6>` elements count, as do `id` and `name` anchors in HTML and `#L10-L20` line links.
- Reference links with no definition.
- Web links: each URL once, `HEAD` first and `GET` when a server mishandles `HEAD`, with
  per-host limits, `Retry-After` handling that pauses the whole host, retries and an optional
  cache of working links.
- A suggestion for most broken local links, such as `did you mean docs/api.md?` or
  `did you mean #install?`.

### Reading Markdown

- Links in fenced and indented code, inline code, HTML comments and YAML or TOML front matter
  are ignored, including code inside list items and block quotes.
- Link titles, link text and image alt text are not mistaken for links.
- Linear time on any input, so a hostile or generated file cannot stall a run.

### Using it

- Text, GitHub annotations, Markdown (for job summaries) and JSON output.
- Exit status 0 when every link works, 1 when one is broken, 2 when the run itself fails or is
  interrupted.
- `.ferret.json` settings, validated when read, with flags that override them.
- Links to `example.com`, `localhost`, private addresses and reserved names are skipped.
- A GitHub Action that downloads the release binary for its version, and release binaries for
  Linux, macOS and Windows on amd64 and arm64.

[Unreleased]: https://github.com/ryanputraa/ferret/compare/v0.1.0...HEAD
[0.1.0]: https://github.com/ryanputraa/ferret/releases/tag/v0.1.0
