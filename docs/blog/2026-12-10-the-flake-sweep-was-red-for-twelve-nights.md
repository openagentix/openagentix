---
slug: the-flake-sweep-was-red-for-twelve-nights
title: "The flake sweep was red for twelve nights, and nothing was flaky"
description: A nightly job that hunts flaky tests failed twelve nights in a row. The cause was slow tests, not flaky ones, and fixing it showed two real flakes.
authors: [openagentix]
tags: [testing, measurement]
---

Between 2026-11-25 and 2026-11-26, five different flaky tests turned `main` red. Each one was found only after it had failed somebody's merge. So we wrote issue [#194](https://github.com/openagentix/openagentix/issues/194): a nightly job that runs every Go module's tests 20 times with the race detector, and names any test that fails even once.

<!-- truncate -->

The job ran for the first time on 2026-11-27. It was red. It was red the next night, and the next. By 2026-12-09 there were 12 scheduled runs and none was green.

## What we first believed

We believed we had a lot of flaky tests. That is what the red job seemed to say. We even wrote the claim down carefully in our record of what works: "there is no green sweep yet, so the code is not shown to be free of flaky tests". That sentence was right, but the next one in the row was the useful one: "two modules time out at 30 minutes, which may mean a slow test and not a flaky one".

When we finally opened the logs of the last run, two of the 13 module jobs had failed. `services/diagnostics` and `examples/use-cases/records` had both run to the 30 minute limit of `go test`. No test had failed by assertion. The goroutine dump showed a test that was simply still running.

## The arithmetic

The sweep runs `go test -race -count=20 -timeout 30m`. If one repetition of a package takes five minutes under `-race`, then 20 of them cannot fit into 30 minutes. We measured one repetition locally, before the change ([#357](https://github.com/openagentix/openagentix/pull/357)):

| Package | One run | Times 20 |
|---|---|---|
| `diagnostics/internal/clusterread` | 337 s | 112 min |
| `records/replay` | 296 s | 99 min |
| `records/internal/equipment` | 193 s | 64 min |
| `records/internal/bank` | 78 s | 26 min |

Nothing was hanging. The job was asking the impossible.

## Where the time went

We took CPU profiles and found two causes. Neither was in product code.

**The oversized-result tests in `clusterread`.** They built strings of 400 identical letters. Our redactor looks at any run of 16 or more letters as possible base64, decodes it and scans the result again with every rule. That costs about 25 ms per string under `-race`. One test took 78 seconds. The fixtures were pathological. We made them only as large as needed to pass the 192 KB limit, with no long run of one letter. The tests still check the refusal, the truncation and the audit outcome.

**The records tests.** Nearly every test seeded its own store: about 14,000 inserts, 5 to 10 seconds each under `-race`. The equipment package made 37 such calls. A new helper, `internal/testseed`, seeds a store once per test binary and gives each test a file copy.

The dates fit. The records tests began to fail the sweep on the night after the use case seeds were merged (2026-11-28). The diagnostics tests began on 2026-12-03, when [#297](https://github.com/openagentix/openagentix/pull/297) added the large-result tests. The sweep of 2026-12-01 had passed diagnostics in 13 minutes.

We did not touch the sweep script or its 30 minute limit. A test that fails 1 time in 10 must still be named with its package, and a real hang must still end in a timeout with a goroutine dump. We made the tests cheap, not the check weaker.

## After

We started the sweep by hand on the branch. Every module finished. The slow ones took, from job start to end, 18 minutes for diagnostics and 11 minutes for records, for all 20 repetitions together with the build. And now that the sweep could finish, it did what it was built for. Two modules failed, each in 1 of 20 repetitions:

- `TestPerSessionCapOnStreamedTurns` in the console, a test of the streaming work from [another post](/blog/live-progress-of-an-agent-turn).
- `TestBridge_AllowlistIgnoresOtherChats` in the Telegram bridge. This one had been reported on 2026-12-09, when it failed once on a pull request that touched only a shell script. It was later fixed ([#360](https://github.com/openagentix/openagentix/pull/360)): the test raced its own cancel.

Those are two real flakes, found by the job in one afternoon. We have not recorded a fix of the console test yet.

The scheduled runs after the change were green from 2026-12-10 on, with one red night, 2026-12-14, in the Telegram module. We have not read the cause of that night.

## What is still open

- The sweep is a report, not a required check. A red night does not block a merge.
- A few green nights do not show that the code is free of flaky tests. They show that these tests, with this seed, did not fail in 20 tries.
- Issue #194 asks for seven nights in a row green. We have not had that yet: four green nights from 2026-12-10, the red night of 2026-12-14, then four more.

## What we would do differently

We would have read the log of the first red night. Twelve nights is a long time to carry a wrong belief. A job that fails by timeout and a job that fails by assertion are two different stories, and a job that ends at its limit names no test, so nothing in our summary told them apart. We would also add the measured time of each package to the job summary, so that a slow test shows up as a number before it shows up as a red night.
