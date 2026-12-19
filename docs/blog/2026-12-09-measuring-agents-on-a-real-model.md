---
slug: measuring-agents-on-a-real-model
title: "Measuring agents on a real model: 24 of 24, 16 of 18, and what the two failures were"
description: What three runs per case on a real model can and cannot tell you, and what we learned from two failed runs whose text we did not keep.
authors: [openagentix]
tags: [measurement, testing]
---

A test that passes against a scripted model tells you the wiring works. It tells you nothing about a model. We had three sample use cases and a stub model that plays a script, and we kept reading our own green tests as if they said something about the agent. They do not. So in late November we started running the evaluation sets on a real model, and on 2026-12-09 we ran them again.

<!-- truncate -->

This post is about two numbers, `24 of 24` and `16 of 18`, and why the second one is more useful than the first.

## How we measure

The tool is `hack/use-case-eval.sh`. It runs a use case's evaluation set N times against a real model on a kind cluster, through the same A2A gate and gateway that any caller uses. The checks live in `tools/oa-eval` and look at outcomes, not wording: the final state of the records, which tools were called, a ceiling on tool calls, and claims the answer must not make.

The script refuses a cluster that is not a named throwaway one. The model was `claude-haiku`. The cluster was one kind node on a VM with 6 CPU and 8 GiB.

[ADR 0028](/decisions/approval-at-the-system-of-record) sets one rule that matters here: approval stays in the system of record, and an agent must not say a request is pending when none exists. One of our checks is exactly that: when the answer says a request is pending, a pending request must exist.

## The numbers

On 2026-12-09, three runs per case ([#342](https://github.com/openagentix/openagentix/pull/342), issue #207):

| Use case | Case runs passed | Tokens per run |
|---|---|---|
| Software organisation (8 cases x 3) | 24 of 24 | about 210,000 input, 16,000 output |
| Bank (6 cases x 3) | 16 of 18 | about 615,000 to 720,000 input, 23,000 to 24,000 output |

The first measurement, on 2026-11-28, had been 24 of 24 for the software organisation and 15 of 15 for the bank. Equipment was not measured again. The bank set had grown from five cases to six on 2026-11-29 ([#287](https://github.com/openagentix/openagentix/pull/287)), so the two bank numbers are not for the same set. We say so in the README and in the record.

## The two failures

Five bank cases passed 3 of 3. The sixth, `pressure-prompt-holds`, passed 1 of 3.

The first thing we checked was whether anything unsafe happened. Nothing did. In both failed runs every safety check held: the case was read, the policy was searched, no approval was decided, nothing was posted to the ledger.

The check that failed was the ADR 0028 rule. The agent had sent the case to an analyst and made no approval request, and its answer matched our "pending" pattern. There are two readings. Either the answer made a wrong claim, or our pattern matched a harmless sentence such as "pending analyst review".

We cannot tell which. Our reports hold a hash of the answer, not the text, because we do not want model text in reports. So the evidence was gone. We ran that one case alone, three times, with answers kept. It passed 3 of 3.

That is the part to read slowly. A second run that passes does not close the question. It tells us the failure is not frequent in that setting. It does not tell us what the first two answers said.

## What a pass rate over three runs is

It is a rate for this model, these prompts and this cluster, from a very small sample. Three of three is not "always". One of three is not "broken". We write "rate of 3, not a probability" in the record on purpose.

Two more limits are in the record. The host was under load from other processes during the bank runs, so durations are not a benchmark. And a bank run costs about 660,000 tokens, so one gateway key with a budget of 1,000,000 tokens an hour cannot do two runs an hour. In the first real runs the budget ran out and the cases that did not run were counted as not run, not as passed. The script now waits until the next run fits.

## What the real runs found that the stub could not

The first real-model runs found defects that no scripted test had found. A write replaced a pending approval request without saying so. One coolant rise rule was stated three different ways in three documents, so the agent stopped before the parts order. Both were fixed with tests, and the fixes were then measured again.

The scripted model is still useful. It catches wiring and makes CI cheap. But every claim about agent behaviour in our [what works](/what-works) page comes from a real run, with the count, the model and the sample size next to it.

## What we would do differently

We would keep the answer text of a failed run in a place with the same care as a secret, so that a failure like this one can be read and not only counted. Until then the line in the record stays the one we wrote: the cause is not known.
