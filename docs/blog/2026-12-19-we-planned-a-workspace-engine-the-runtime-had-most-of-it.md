---
slug: we-planned-a-workspace-engine-the-runtime-had-most-of-it
title: "We planned a workspace engine for coding agents. The runtime already had most of it"
description: How a design for a coding workspace, with two new kinds and its own engine, shrank after we read what the runtime already offers. Nothing is built yet, and the spike that decides it has not run.
authors: [openagentix]
tags: [design, runtime]
---

A coding agent is different from a chat agent. It clones a repository, edits files, runs tests, and in the next turn it expects the files to be where it left them. Our container agents cannot do that today. Their `/tmp` is lost on restart, and one process serves every conversation. So on 2026-12-09 we wrote a design for a coding workspace.

<!-- truncate -->

This post is the story of that design, and of what happened to it ten days later. Read it as a design story. Nothing in it is built.

## The question

Can a user run a coding agent, such as Claude Code, on OpenAgentix with a workspace that is made from a template and kept for one conversation, so each turn finds the files the last turn left?

## What we read in Google AX

What prompted the design was Google AX. We had measured it before. In [ADR 0005](/decisions/runtime-speed-kagent-vs-ax) we ran kagent and AX side by side, because an older record had made kagent look slow (12.2 s for a plain question). On a quiet node the median for a plain question was 2.8 s on kagent, 3.4 s on a minimal AX loop and 7.6 s on AX running Claude Code. The old figure had come from an overloaded node. We stayed on kagent.

For the workspace question we read the AX source at tag v0.4.0 on 2026-12-07. We read it. We did not run it. What we liked: a workspace is an immutable template, set up once and snapshotted; each task starts from a copy; the model key never enters the sandbox. What stopped us, as of that tag:

- The API is `v1alpha1`, "developer preview, no SLA", and the server API has no authentication.
- One server replica and one PostgreSQL, with no high availability test and no scale test.
- No queue: a resume with no free worker fails with `ResourceExhausted`.
- No A2A, and no output contract or token usage report.

Our rule for new designs is that they must hold with thousands of agents and several replicas. AX did not meet it, so we did not adopt it. The shape was still good, and we kept it.

## The first design

[ADR 0032](/decisions/coding-workspace) chose a new kind `WorkspaceTemplate`, one optional field on `AgentDefinition`, and a platform-written kind `Workspace`, one per conversation. The engine underneath was plain Kubernetes: a pod and a volume per workspace, scaled to zero when idle. It is boring on purpose. Every part is standard and runs with many replicas. What it loses is process state: after a resume the files are there and a running build is not.

The ADR was accepted as a design on 2026-12-10, with the build not scheduled. The same day it ran into [#348](https://github.com/openagentix/openagentix/issues/348): ADR 0032 said an egress proxy adds the agent's gateway key, and ADR 0020 had accepted a proxy that is a `CONNECT` tunnel, which cannot add a header. Two accepted records disagreed, and we found it only because we read them side by side.

## Then we read the runtime

On 2026-12-19 we read the runtime's own repository at tag v1.0.2, and v1.1.0 for one part. Our pin is 1.0.1, so everything below is *not verified* on our version. The runtime has `Harness` kinds `claude`, `codex` and `byo`. It lists a Claude harness with session resume between turns, files under `/data/workspace` that survive suspend and fork, idle suspend with a volume snapshot, and the model key injected on the gateway path and not placed in the sandbox.

```mermaid
flowchart LR
  subgraph first[First design, 2026-12-09]
    T[WorkspaceTemplate] --> W[Workspace per conversation] --> P[Pod and volume engine]
  end
  subgraph now[Proposed, 2026-12-19]
    D[A few fields on AgentDefinition] --> H[Runtime Harness and Session]
    P2[Pod and volume engine] -.fallback.-> D
  end
```

That is most of what we had planned to build. [Amendment 1](/decisions/coding-workspace#amendment-1-2026-12-19-the-runtime-s-own-coding-agent-harness-becomes-the-proposed-default-engine), merged in [#376](https://github.com/openagentix/openagentix/pull/376), puts the runtime's harness first and the pod engine second, as a fallback for clusters with no gVisor. The two new kinds are put on hold. The likely result of the spike is a few fields on `AgentDefinition` and no new kind.

## What it does not give

We wrote this part down with the same care, because it is where the platform still has to add things:

- Processes do not survive a suspend. Only files are kept. "Files are enough" is now our stated scope.
- A session is deleted after one idle time for the whole cluster, 7 days by default. There is no per-agent value.
- The Claude and Codex harnesses give no token usage report. The gateway must give the cost.
- The Claude harness cannot pick single tools of an MCP server, so the tool server must enforce a partial list.
- The prepared git workspace exists from v1.1.0 only, with one repository, no submodules and a three minute checkout. We know of no run of it.

What OpenAgentix adds stays the same: the gate and caller rules, admission policy and quotas, a per-agent key and budget at the model gateway, usage and cost, tool profiles and the console.

## What is and is not proven

The Claude harness was run by someone else, once, against a scripted model server. The Codex harness is documented only. We have run none of it. We have no record of a real model turn through the Claude harness, by anyone. We do not know if our model gateway can serve the Messages API it speaks, how long one turn may run, or what happens when no worker is free. The #348 conflict goes away on this engine only if two spike steps pass: the gateway step and the canary search for keys in the pod.

## The spike ahead

[#373](https://github.com/openagentix/openagentix/issues/373) lists ten steps on a throwaway kind cluster, scripted model first, on kagent 1.0.1, then 1.0.2, and 1.1.0 for the prepared repository. It includes the questions that can sink the idea: a real model through the gateway with a key and a budget, a file that survives a suspend, two contexts that do not see each other, a canary search for keys, and whether the runtime's own tool route can be reached around our gate. Each step gets a written pass or fail. A second amendment will confirm or reverse the default.

## What is still open

All of it. The default engine is confirmed only after the spike, and the build is not scheduled.

## What we would do differently

We would have read the runtime first. We had read AX closely, in its source, and the runtime we already run only by its behaviour. We designed a workspace engine before we asked what the engine under our own agents could already do. The cost was ten days and one ADR, which is cheap. The rule we take from it: before a design adds a kind, read what the layer below it already offers.
