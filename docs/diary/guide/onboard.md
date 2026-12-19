---
title: Onboard in an hour
sidebar_position: 3.1
description: One path for a platform engineer, from an empty laptop or cluster to a governed agent, the console, your own agent and tools, a budget and an upgrade. Each step has the command, what to see and where it was proven.
---

# Onboard in an hour

This page is for a platform engineer who wants to try OpenAgentix on a laptop or a cluster. It goes in order. Each step gives the command, what you should see, and where it was proven. Where nothing is proven, the step says so and links to a page. Read [what works](../what-works.md) for the strict record.

## 1. What you need, and two ways to install

Tools: `docker`, `kind`, `kubectl`, `helm` 3, `jq`, the Python `yq` (`pip install yq==3.4.3`, not the Go one), `openssl`, `curl` and `python3`. Docker needs 4 CPU and 8 GB. A cluster of your own needs the same room and Kubernetes 1.37 or newer.

**From source** (proven: the `e2e` CI job, about 5 minutes on a hosted runner, stub model):

```sh
git clone https://github.com/openagentix/openagentix && cd openagentix
PROFILE=quickstart ./install.sh
```

**From a release, without building images:**

```sh
RELEASE_VERSION=vX.Y.Z PROFILE=quickstart ./install.sh
```

Use a real tag from the [releases page](https://github.com/openagentix/openagentix/releases). The installer pulls the signed images from `ghcr.io/openagentix` and builds nothing. Use the checkout of the same tag as the version (`git clone --branch vX.Y.Z`). The newest tag today is the pre-release `v0.3.0-rc.2`; `v0.3.0-rc.1` has no release page and is linux/amd64 only. Limits: it is by tag, not digest. The ghcr packages are public; for a private mirror your cluster needs a pull secret (the installer does not create one). The sample container agent still builds locally. Proven: the `e2e-release` workflow installed the quick start from the `v0.3.0-rc.2` images with no build and no login, and the smoke test passed 27 of 27, on a linux/amd64 runner (run 48275751603) and on a linux/arm64 runner (run 48276845527), on kind with the stub model. Not proven: the full demo from release images, and Apple silicon. Check the images first with [Verify a release](./verify-release.md).

You should see a summary at the end: the time taken, the model in use, and the commands in steps 2 and 3.

## 2. First answer, with no key

```sh
hack/ask.sh quickstart "Look up known vulnerabilities of lodash 4.17.20 (npm)"
hack/demo.sh
```

You should see an answer that names the tool `osv_query_vulnerability`. With the stub model it says the answer is from the stub. The stub is a script, not a language model. `hack/demo.sh` then creates an agent, shows its gateway key and budget, reads the audit line and shows a refused call. Proven: `hack/ci/smoke.sh` and the demo in the `e2e` job. See [the demo walkthrough](./demo.md) for real output.

## 3. Open the console and use the Playground

```sh
kubectl port-forward -n openagentix-system svc/openagentix-console 8080:8080
```

Open `http://127.0.0.1:8080` and sign in with the token in the Secret `openagentix-system/console-token`. The installer prints the command to read it. Open Agents and see `quickstart`. Open Playground, choose `quickstart`, send a message. You should see the answer, the tools used and the duration. Proven: the Playground route in `hack/ci/smoke.sh` check 5b (`e2e` job). Limits: the browser screens were run against the real cluster only in part; the Playground shows no cost, and one console token is one user id. See [Console](../features/console.md).

## 4. Use a real model

Run the installer again with a key. It replaces the stub.

```sh
ANTHROPIC_API_KEY=sk-ant-... PROFILE=quickstart ./install.sh
```

`OPENAI_API_KEY` and `GOOGLE_API_KEY` work the same way. For an OpenAI-compatible endpoint set `MODEL_BASE_URL`, `MODEL_NAME` and, if needed, `MODEL_API_KEY`. Never put a key in a file or a pull request. Proven: a real Anthropic model answered through the gateway in earlier runs (see the "Model gateway" row of what works). Not proven in CI: the quick start with a real key, and the local Ollama path.

## 5. Create your own agent

By YAML. This is the quick start agent with a new name; the control plane builds the agent from it:

```yaml
apiVersion: openagentix.io/v1alpha1
kind: AgentDefinition
metadata:
  name: my-lookup
  namespace: kagent
spec:
  description: Looks up known vulnerabilities of a package
  model: quickstart-model
  instructions: |
    Look up known vulnerabilities with the tool you have. Say which tool you used.
  toolProfile: lookup
  tools: [osv_query_vulnerability]
```

```sh
kubectl apply -f my-lookup.yaml
kubectl get agentdefinition my-lookup -n kagent -w
hack/ask.sh my-lookup "Is lodash 4.17.20 vulnerable?"
```

You should see `Ready` become `True` in about 13 to 31 seconds. The last command is refused with 403, because the caller `hack/ask.sh` may reach `quickstart` only. Give your caller a gate rule, or use the Playground (it reaches `quickstart` only on the quick start). The quick start policy allows three definitions in all.

By the console: Agents, then New agent. The builder offers only the models, profiles and tools the policy allows, and has a YAML view. Proven: creating an agent through the console API (Ready in 25 s). Not proven: the builder in a browser against a real cluster, only in demo mode.

What a refusal looks like. Ask for a model or a tool the policy does not allow, for example `model: other-model`. Nothing is created. The definition shows `Accepted=False` and one sentence per broken rule:

```sh
kubectl get agentdefinition my-lookup -n kagent -o jsonpath='{.status.violations}'
```

A sentence reads like `model "other-model" is not in the platform catalog (quickstart-model)`. The wording is from the code (`services/control-plane/internal/policy`); this exact line was not captured on a live cluster. All the rules are in [AgentDefinition reference](../reference/agentdefinition.md) and [Control plane](../features/control-plane.md). Proven: a refused definition created nothing (what works, "Agent control plane").

## 6. Give it tools

An agent can use only the tools of its tool profile. The quick start has one profile with one tool. The agent in the demo is refused a fetch tool, because the profile has none. To add your own MCP service (a records API, an internal tool), follow [Add your own tool endpoint](./add-your-own-tool-endpoint.md): a tool group of its own, a header credential from a Secret, a profile that lists the tools you choose. Proven on one kind cluster in CI. Limit: the endpoint does not learn which agent called.

## 7. Bring your own A2A agent

Build a container that speaks A2A 1.0, pin it by digest, and run it under the platform's key, budget, gate and audit. Follow [Bring your own agent](./bring-your-own-agent.md). A sample runs in the `e2e` job with `QUICKSTART_BYO=1 PROFILE=quickstart ./install.sh`. Proven: the Go sample and the conformance checker. Not proven: an agent built with another framework.

## 8. Set a budget, read the audit, see cost and traces

Every agent has its own gateway key and a token budget (1,000,000 tokens an hour by default). A key over budget gets HTTP 429. To give some agents a different limit, see [Give an agent a token budget](./give-an-agent-a-token-budget.md). The limit is soft and counts tokens, not money.

The A2A gate writes one audit line per call, with no message text:

```sh
kubectl logs -n openagentix-gateway -l app=a2a-gate --tail=400 | grep '"audit"' | tail -3
```

Look for `agent`, `status`, `rpc` and a hashed `user_id`. Proven: the demo, step 4. In the console, Costs and Traces need the bundled observability (metrics store and Jaeger). The quick start turns it on. Proven: the pages in demo mode and the traces route in CI; costs are tokens per agent, not money. See [Observability](../features/observability.md).

## 9. More, one line each

- Knowledge and isolation per collection: [Isolate knowledge](./isolate-knowledge-and-set-a-graph-schema.md). Off in the quick start.
- Start an agent from an event (signed webhook, event callers): [Start an agent from an event](./start-an-agent-from-an-event.md). Stub model only in CI.
- Schedules: [Schedules](../features/schedules.md).
- Approvals at the system of record: [Approval at the system of record](./approval-at-the-system-of-record.md).
- Read-only cluster diagnostics for agents: [Cluster diagnostics](./read-only-cluster-diagnostics.md).
- Sample use cases with evaluation sets: [Use cases](./use-cases.md).

## 10. Install on a real cluster

- k3s in Docker (`CLUSTER_TYPE=k3d`): [Install on k3s](./install-k3s.md). Proven in the `e2e-k3s` job.
- GKE: [Install on GKE](./install-gke.md). Run once, by hand, with images built by hand.
- Any existing cluster: `CLUSTER_TYPE=remote KUBE_CONTEXT=<context>`, with your own registry in `IMAGE_REGISTRY` for images you build. Run `KUBE_CONTEXT=<context> hack/preflight.sh` first; it reads the cluster and changes nothing. The installer's registry mode is tested with fakes only.
- OpenShift: [OpenShift](./openshift.md).

Not proven: EKS, AKS, load, high availability (a drain, a rolling restart and a node loss ran on a three-node kind cluster in CI; a request still running when its pod stops was not tested), and a network plugin that enforces egress (run `CHECK_NETPOL=1 ./install.sh` to test yours). Check [what works](../what-works.md) before you promise anything to your own users.

## 11. Upgrade, uninstall, help

Upgrade: run `./install.sh` again from the new checkout (or with a new `RELEASE_VERSION`) with the same `VALUES_FILE` list and environment. Helm replaces the values on every run, and the installer stops when a run would drop something. Proven for 0.2.0 to main on kind (`hack/ci/upgrade-test.sh`); the README says what to know. With `diagnostics.clusterRead` on, the installer first applies the guard policies that are already stored and waits until the API server enforces them (`hack/guard-first.sh`), so one run is enough. With Helm only, give `helm template` to `hack/guard-first.sh` (with `RELEASE` and `RELEASE_NS` set) before `helm upgrade`, or run `helm upgrade` again after the first failure.

Uninstall:

```sh
./uninstall.sh
```

It removes the `openagentix` release and leaves the cluster, the upstream parts, namespaces and Secrets. `PURGE_SECRETS=1` and `PURGE_DATA=1` remove more. On kind, `kind delete cluster --name openagentix` removes everything.

Help: [Discussions](https://github.com/openagentix/openagentix/discussions) for questions and [issues](https://github.com/openagentix/openagentix/issues) for bugs. The [FAQ](./faq.md) may answer first. Do not post secrets or logs with tokens.

Security: do not open a public issue. Use private vulnerability reporting on the Security tab of the repository. See [SECURITY.md](https://github.com/openagentix/openagentix/blob/main/SECURITY.md).
