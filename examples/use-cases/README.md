# Sample use cases

Three worked examples of governed agents on OpenAgentix. All data is synthetic. Each has its own README with the install, the demo, the evaluation set, what is proven and what is not.

| Folder | What it is | Needs |
|---|---|---|
| [`bank/`](bank/README.md) | A dispute and fraud-claim case agent for a fictional bank. It stops at an approval that an approver with the right role gives in the records service. | The records service (`records/`), `mcp.endpoints` |
| [`equipment/`](equipment/README.md) | A service event agent for a fictional machinery dealer network: warranty, parts and claims, with the order queued only after a manager approves. | The records service (`records/`), `mcp.endpoints` |
| [`software-org/`](software-org/README.md) | A pod root-cause agent that reads pods, events and logs through the read-only `cluster-read` tools. | `diagnostics` (ADR 0025) |
| [`records/`](records/README.md) | The small system of record the bank and equipment use cases call: REST, an MCP endpoint, an approval queue and an audit log. One domain per install. | none |

Things to know before you run one:

- Overview page: [Sample use cases](../../docs/diary/guide/sample-use-cases.md).
- They run with the stub model in CI, so those runs are scripted and are not the behaviour of a model. A few runs on a real model were done by hand, in small samples. The numbers are in [what works](../../docs/diary/what-works.md) and in each README.
- Each installer has safety checks: it refuses the default cluster name unless you say `--beside-full-demo`, and it takes care not to drop the values of the platform install.
- Pass the same values files on every platform run. See [Compose values files and the installer guards](../../docs/diary/guide/compose-values-and-installer-guards.md).
- The evaluation tool is `tools/oa-eval`. See [Write an evaluation set](../../docs/diary/guide/write-an-evaluation-set.md). `hack/use-case-eval.sh` runs a set several times on a real model, on a kind cluster only.
- Approval stays in the records service, not in the platform: [Approval at the system of record](../../docs/diary/guide/approval-at-the-system-of-record.md).
