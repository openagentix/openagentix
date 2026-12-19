---
slug: a-check-that-every-public-claim-has-a-record
title: "A check that every public claim has a record behind it"
description: We read every public page against our record of what works. What we softened, what we strengthened, what we could not back, and the test that then broke main for a wrong reason.
authors: [openagentix]
tags: [docs, testing]
---

One rule of this project is easy to write and hard to keep: a public claim must have a row in `docs/diary/what-works.md` behind it, with its limits. A page that says "proven on a cluster" must point at a run. A page that says "not run" must not be stale. Over three weeks of fast work, pages and record had drifted apart. On 2026-12-10 we read all of them side by side.

<!-- truncate -->

The task was issue [#209](https://github.com/openagentix/openagentix/issues/209), done in [#351](https://github.com/openagentix/openagentix/pull/351). One thing to say first, so nobody is misled by the title: this check was a careful read by hand, with a table. It is not a tool that runs in CI. The table is in the pull request, one line per claim.

## The method

For each page we listed the claim, the row of the record that backs it, and one action:

- **ok**: the page matches the record.
- **fixed**: the page was changed to match the record.
- **record**: the record itself was stale, so the record changed.
- **soft**: the claim was weakened.
- **open**: we could not back it, and we left it as it was.

The record wins every dispute. When the record itself was stale, we fixed it with evidence, for example `gh run list` for the nightly runs, the release run of `v0.3.0-rc.2`, and the Dockerfiles.

## What we strengthened

Some pages were too modest, because the work had moved on:

- The release pages said the SBOM step "has not run on a real tag". It had, on `v0.3.0-rc.2`. The page now says that, and that we did not check the signatures outside the workflow.
- The README said the streamed Playground was not proven on a cluster. It had been, with limits (see [the post on live progress](/blog/live-progress-of-an-agent-turn)).
- The README said the gate runs one replica. It runs two by default since 2026-12-09.
- The record had new rows to add: the nightly `e2e`, `e2e-k3s`, `lifecycle` and `upgrade` runs (all 13, 13, 12 and 12 scheduled runs green at that time) and the flake sweep (red on all 12 scheduled runs).

## What we softened

- "The release install works on k3d and remote clusters" became a claim about kind only, since the record has only kind.
- "kindnet enforces NetworkPolicy" became "ingress only".
- "The default render is byte-identical" now names the one recorded exception: PodDisruptionBudgets are on by default ([ADR 0024](/decisions/availability-defaults)).
- In `SECURITY.md`, the gVisor isolation sentence was cut to what the record shows.

## What we could not back

Several numbers had no row behind them: install footprints, a "23 minute" full demo install, prompt caching figures, the bank's tokens per case, a count of pinned images, and the number of k3s runs. A follow-up ([#359](https://github.com/openagentix/openagentix/pull/359)) dated and sourced each one or removed it. The bank figure per case was removed, because only tokens per run were measured. One contradiction was settled with the weaker claim: one page said the dashboard queries had been run live, 14 of 14. No record had that. Both pages now say the queries are not shown to have run live.

The follow-up also read the licence of every Go module the repository compiles in, with a script that fails when the list drifts. Result: Apache-2.0, MIT, BSD-3-Clause and ISC only.

## The test that then turned main red

While we ticked checklist items in the bank use case README, `main` went red. The bank test said the live-proof checklist needs "at least 8" unchecked items. The README had 6, because the real-model runs had proven the others and we had ticked them.

The test was wrong, not the README. What the test wanted to protect was this: a proof we have not done must stay an unchecked box. It had encoded that as a count, 8, and a count ages the moment the work moves. [#362](https://github.com/openagentix/openagentix/pull/362) changed the bound to 3 and the wording. The rule is still there: unproven items must stay unchecked. A tick no longer fails the build.

We note the lesson plainly. A test that fixes a number which should shrink as the project succeeds will fail on success. Test the rule, not the count.

## What is still open

- Claims stay in sync only while someone does this read again. No automation compares a page with a row. We think a small script that checks "every `what-works` link and phrase named in a page still exists" is possible, but we have not built it.
- Some spike notes in `docs/diary/features/` still hold numbers with no row (for example a memory figure and a cache hit rate). They are dated as spike notes, and we left them.
- Public claims in other places than the pages we read, such as issue and pull request texts, were not part of this check.

## What we would do differently

We would add the row to the record in the same pull request that changes the claim, every time, so the read-through is not a rescue. That habit is now in our contributing guide.
