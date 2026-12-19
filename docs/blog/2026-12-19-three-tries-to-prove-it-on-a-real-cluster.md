---
slug: three-tries-to-prove-it-on-a-real-cluster
title: "Three tries to prove it on a real cluster"
description: What happened when we ran OpenAgentix on a three-node GKE cluster. Sixteen installs from a laptop did not finish, one bug showed that kind could never show, and a coding agent kept its first file across a suspend. Everything was measured once.
authors: [openagentix]
tags: [testing, runtime]
---

Imagine you have a car that has passed every test on your own street. Then you drive it on a real road for the first time, and on the first corner you find out the brakes need a rule nobody told you about. That was our day on 2026-12-19.

<!-- truncate -->

Until then, almost everything we had proven was proven on kind, a small cluster that runs inside Docker on one machine. It is a good test bed. But it is one node, and its network plugin does not enforce network policy. So we booked a real cluster on Google Cloud: GKE, three Spot nodes, with a network plugin that does enforce policy. Spot means cheap machines that the cloud can take back, so a short, time-boxed run was the right size.

## First try: sixteen installs from a laptop, none finished

We started the installer from a laptop. It never got to the end. We kept the log of each try, and there are sixteen of them. The causes were a mix: Helm 4 timing out while it read the cluster's answers, a slow link between the laptop and the cluster's API, and releases left half done by an earlier try, so the installer rightly refused to go on. One run stopped because it could not tell what the live release looked like. That is a safe stop, but still a stop.

We did not fix the link. We moved the installer instead. We made a small virtual machine inside the same cloud project and ran the installer there. The same install, started from next to the cluster, finished in 318 seconds. We wrote the laptop problem down as [#388](https://github.com/openagentix/openagentix/issues/388), together with two small things the VM showed: the budget in `hack/gke/up.sh` is created seconds after its API is enabled and is refused once, so it needs a retry, and `hack/gke/install.sh` needs docker on the path and one more API for its label check.

## Second try: the bug kind could never show

The install was done, so we ran the smoke test. It passed 24 checks and failed 3. The Playground route of the console answered 502.

The console could not look up names. Our chart limits what each pod may reach, and one rule lets a pod ask for DNS, but only from pods labelled `kube-dns`. GKE with NodeLocal DNSCache sends the lookups to a different pod, `node-local-dns`. So the lookups were dropped. On kind nothing enforces egress, so CI could never have seen this.

We added one DNS rule per restricted workload by hand, and the smoke test passed 32 of 32. The chart itself is not fixed. That is [#387](https://github.com/openagentix/openagentix/issues/387), and it is open. We also fixed our own record: the 2026-11-26 GKE run had passed with 13 checks that did not cover this route, so that row now says so.

With that rule in place we went through the things a platform team would ask:

- Two gate pods on two nodes. A second turn sent to the other pod, with the conversation id from the first turn, was answered, and the audit lines of both pods showed the same user hash. A different user with the same id was refused with 403.
- The console's builder API created an agent that was Ready after 200 seconds, updated it, and deleted it. We used the API, not the browser.
- A pod in the `default` namespace got no answer from the runtime controller on four URLs. So the gate cannot be walked around from there.

One thing is still wrong. The `ToolsAvailable` condition said `Unknown` for agents whose tool worked fine ([#389](https://github.com/openagentix/openagentix/issues/389)).

## Third try: a coding agent, and its first file

The last part was a spike for [#373](https://github.com/openagentix/openagentix/issues/373): can a coding agent run on the runtime's own Claude harness? We applied the objects to the runtime directly. We did not go through our controller or our gate, so this is a spike and not a feature.

The first turns failed with "401 authentication failed", after about three minutes each. Claude Code sends its key in the `x-api-key` header, and our model gateway read only `Authorization: Bearer`. We changed the gateway's rule by hand so that it takes either. After that, turn 1 created a file in `/data/workspace`. The runtime then suspended the session. Six minutes later, turn 3 printed the file with both lines and knew how many messages had come before. A new conversation of another user saw an empty directory.

That is the part we were hoping for, and we saw it once.

## What is still open

We measured each thing once, in one zone, on Spot nodes, and with a scripted model for the install. The gateway rule is not in the chart. We did not check whether the key reaches the sandbox. We did not test tools, git, egress, budgets, expiry or processes across a suspend. A separate run of the unmerged access-rule branch gave plain results too, and its rows say they come from a branch that is not merged and not reviewed.

The plain record is in the [what works](/what-works) page. Look at the rows "Two replicas of the gate and the console on a three-node GKE cluster (2026-12-19)" and "Coding agent on the runtime's Claude harness: spike (issue #373)". The design consequences are in [ADR 0032](/decisions/coding-workspace). If you want to try the same thing, start with the [Install on GKE](/guide/install-gke) guide, and run the installer from inside the cloud project.
