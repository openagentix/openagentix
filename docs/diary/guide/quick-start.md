---
title: Quick start
sidebar_position: 3
description: Install OpenAgentix on a local kind cluster with one command, with no paid model key and no chat token, and ask a governed agent a question.
---

# Quick start

This page gets you from nothing to a governed agent on your own machine. It needs no paid model key and no chat token. A scripted stub model answers until you give it a real one.

## What you need

`docker`, `kind`, `kubectl`, `helm`, `jq`, the Python `yq`, `openssl`, `curl` and `python3`. Docker should have 4 CPU and 8 GB.

## Install

```sh
git clone https://github.com/openagentix/openagentix && cd openagentix
PROFILE=quickstart ./install.sh
```

The install ends with a summary: how long it took, which model is active, and the commands to ask the agent and open the console. In CI on a hosted runner, with nothing cached, the first answer came about 5 minutes after the start (301 to 320 seconds in three runs on kind). A laptop was not timed. Where the time goes, by phase, is in [how the quick start is measured](../features/quick-start.md).

## Ask the agent

```sh
hack/ask.sh quickstart "Look up known vulnerabilities of lodash 4.17.20 (npm)"
```

The question goes through the A2A gate, which checks the caller. The agent calls one tool, the OSV lookup, through its tool profile. It prints the answer and how long it took.

With the stub, the answer says it comes from the stub. The stub is a script, not a language model: it answers two kinds of prompt and nothing else. Use it to see the controls, not to get answers.

## Use a real model

Run the install again with a key or an OpenAI-compatible endpoint:

```sh
ANTHROPIC_API_KEY=sk-ant-... PROFILE=quickstart ./install.sh
```

`OPENAI_API_KEY` and `GOOGLE_API_KEY` work the same way. For an endpoint, set `MODEL_BASE_URL`, `MODEL_NAME` and, if needed, `MODEL_API_KEY`. A local Ollama path exists (`MODEL_PROVIDER=ollama`) but has not been run yet.

## Open the console

```sh
kubectl port-forward -n openagentix-system svc/openagentix-console 8080:8080
```

Then open `http://127.0.0.1:8080`. The sign-in token is in the Secret `openagentix-system/console-token`; the installer prints the command to read it.

## Walk through what it does

`hack/demo.sh` creates an agent, asks it, shows its gateway key and budget, reads the audit line, makes a call that is denied and checks the console. See the [demo walkthrough](./demo.md).

## Go further

[Onboard in an hour](./onboard.md) takes you on from here: the console, a real model, your own agent and tools, a budget and an upgrade.
## Install from a release (no build)

Run once live, with limits: in CI (workflow `e2e-release`, run 48119032295) the quick start installed from the images of `v0.3.0-rc.1` with nothing built and the smoke test passed 14 of 14. The packages were private, so the job logged in, pulled the four quick start images and loaded them into kind; a node pulling from ghcr.io without a login is not proven. The installer was a later checkout than the tag. The clone of that tag has no `RELEASE_VERSION` option (it was added after the tag), so use a later checkout until the next release candidate; the chart then has to match the images.

With `RELEASE_VERSION` the installer builds nothing. The nodes pull the release images `ghcr.io/openagentix/<name>:X.Y.Z`. They are signed at release; this installer does not check the signature (see [Verify a release](./verify-release.md)), so you need no Go or Node toolchain and no `docker build`. From the next release candidate on, clone the same tag, so that the chart matches the images (the images of `v0.3.0-rc.1` are used with a checkout of `main`, and the match is not guaranteed):

```sh
git clone https://github.com/openagentix/openagentix && cd openagentix
RELEASE_VERSION=v0.3.0-rc.1 PROFILE=quickstart ./install.sh
hack/ci/smoke.sh   # optional: checks the quick start end to end
```

It works on kind, k3d and `CLUSTER_TYPE=remote` (see [Install on GKE](./install-gke.md); no `IMAGE_REGISTRY` is needed or allowed). Limits: the images are pulled by tag, not by digest, so [verify them](./verify-release.md) first if that matters to you. They are linux/amd64 only, and the packages on ghcr.io must be public (the nodes pull without a login, and the chart has no image pull secret value; the packages of `v0.3.0-rc.1` were private at first, and a pull then answers 401). With private packages, copy the images to a registry your nodes can read and set the image values, or load them into the nodes yourself. `QUICKSTART_BYO=1` still builds the sample agent image with Docker on kind and k3d, and is refused on remote.

## Other clusters

The quick start also runs on k3s in Docker (`CLUSTER_TYPE=k3d`): see [Install on k3s](./install-k3s.md).

## One replica or two

The quick start runs one A2A gate and one console, because it targets one small node. The chart default is two of each (`governance.a2a.replicas` and `console.replicas`, [ADR 0024](https://github.com/openagentix/openagentix/blob/main/docs/decisions/0024-availability-defaults.md)), spread over nodes when there is more than one. On an existing remote cluster (`CLUSTER_TYPE=remote`) `PROFILE=quickstart` chooses two when at least two nodes are Ready and schedulable, one otherwise; a values file of your own (`VALUES_FILE`) wins. On a cluster with two or more nodes set both to 2 yourself. On a cluster with ONE node keep both at 1: with two replicas a drain of that node does not finish. With two gate pods, a changed key hash or route list is re-read by each pod 10 s after its kubelet has synced the file, which takes up to about two minutes (a 60 s sync and a 60 s cache), so the pods can differ for that time; to apply it everywhere at once, run `kubectl rollout restart deploy/a2a-gate -n openagentix-gateway`.

## Remove everything

```sh
kind delete cluster --name openagentix
```

## What you got

kagent and Agent Substrate for sandboxed agents, the model gateway with a virtual key and token budget per agent, the tool gateway with one tool server and one tool profile, the control plane, the console, the A2A gate, and a metrics store and Jaeger. The agent `quickstart` is built from an `AgentDefinition`. The Telegram bridge, channels, schedules, notify, the knowledge base and memory are off.

## Where to go next

- [How the quick start is built and measured](../features/quick-start.md)
- [What works](../what-works.md), to see what is proven and what is not
- [Concepts](./concepts.md), for the words used here
