# Changelog fragments

A pull request that a user can see adds one small file here instead of editing `CHANGELOG.md`. Two pull requests then never touch the same lines.

## The file

Name: `<issue-or-slug>.<kind>.md`, for example `194-console-flake.fixed.md` or `blog.docs.md`.

- The slug is letters, digits, `-` and `_`, with no dot and no space.
- `kind` is one of `added`, `changed`, `fixed`, `security`, `docs`. `docs` entries go under Changed and start with `Docs: `.
- The text is the entry, in the same style as the entries in `CHANGELOG.md`: short sentences, no em dashes, the issue number in the text, the limits named.
- Several lines are one entry. A file whose first line starts with `- ` is written as it is, so it can hold several bullets.
- No heading lines (`#`).

Example `194-console-flake.fixed.md`:

```
**Console: a streamed turn is counted as closed only after its session slot is free** (issue #194). What changed, who sees it, and what the limits are.
```

## Nobody can see the change

For a test, CI or an internal refactor, write a line `No changelog: <reason>` in the pull request description (or add the label `no-changelog`) and rerun the `changelog` job.

## Tools

```sh
hack/changelog.sh check origin/main HEAD      # what CI runs
hack/changelog.sh collect --unreleased        # print the next release section; changes nothing
hack/changelog.sh collect X.Y.Z YYYY-MM-DD    # at release: write the section into CHANGELOG.md and delete the fragments
```

`collect` also takes in any text still written by hand under `[Unreleased]`, so nothing is lost while both ways are accepted. The release workflow reads the `## [X.Y.Z]` section of `CHANGELOG.md` as before, and refuses a release while fragments are waiting here. See "Releases" in [docs/contributing/workflow.md](../docs/contributing/workflow.md).
