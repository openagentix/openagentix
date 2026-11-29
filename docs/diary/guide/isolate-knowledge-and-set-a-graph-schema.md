---
title: Isolate knowledge and set a graph schema
sidebar_position: 9.72
description: How to let each tool group read only its own knowledge base collections, and how to give a collection a graph schema. The values, the commands, a check, the limits and the ADR.
---

# Isolate knowledge and set a graph schema

Two opt-in features of the knowledge base, both from [ADR 0030](https://github.com/openagentix/openagentix/blob/main/docs/decisions/0030-knowledge-base-isolation-and-graph-schema.md). Both are off by default, and with them off the render and the behaviour are as before.

Without isolation, every tool group reads every collection, and the only fence is what a prompt says.

## Isolate collections per tool group

**What it is for.** Two use cases share one knowledge base. The bank agent must not read the equipment collection, and the other way round.

**Turn it on.** Each group that is to be fenced needs a tool group of its own (for example an `mcp.endpoints` entry with `group:`, see [Add your own tool endpoint](./add-your-own-tool-endpoint.md)) and a profile on it. Then list the collections:

```yaml
knowledge:
  access:
    mode: report                      # "" (default, no check), report, then enforce
    sharedGroupCollections: [company-policies]   # what the shared group and every profile without a group of its own read
mcp:
  profiles:
    - name: disputes                  # on the group `disputes`
      knowledgeCollections: [bank-rules]
      tools:
        records: [get_case]
        knowledge: [kb_search, kb_get_document, kb_list_collections]
```

Profiles on one group must agree on `knowledgeCollections`. The knowledge base tells groups apart, not profiles.

**Steps.**

1. Install with `mode: report`. `install.sh` makes one random value for each group (never printed) and stores it in the Secrets `kb-callers` (knowledge namespace) and `kb-caller-<group>` (tools namespace). Nothing is refused.
2. Read the knowledge base log. A call that `enforce` would refuse or filter has `outside_list: true`.
3. Install again with `mode: enforce`. A call without a known value gets 401. Each group reads only its collections. A collection outside the list answers like one that does not exist.

Pass the same `VALUES_FILE` list every time (Helm replaces values). `install.sh` refuses a run that would turn `enforce` off unless `ALLOW_KB_ACCESS_OFF=1`. To rotate a value, delete its key from `kb-callers` and the Secret `kb-caller-<group>` and run `install.sh` again.

**Check it works.** `kb_list_collections` through the profile of one group lists only its collections. The opt-in `kb_access` input of the `e2e` workflow (`hack/ci/kb-access-live.sh`) does this with the stub model.

**Limits.**

- A tool server of another group can read `kb-caller-<group>` through the API unless `mcp.virtual.ownServiceAccounts` is on. With it off, isolation against a compromised tool server is **not** claimed. See [Tool servers that cannot read Secrets](./tool-servers-without-secret-reach.md).
- Two profiles or agents on one group share one list. Collections are not separated at rest.
- Writes stay with the admin token. A group's value cannot write.

## Set a graph schema for a collection

**What it is for.** A collection whose ids have a known form (a case id, a part number) should refuse facts that do not fit.

**Turn it on.** The graph must be on.

```yaml
knowledge:
  kb:
    graph:
      enabled: true
      schemas:
        enabled: true
```

**Set the schema before you load the documents.** The file has an integer `version`, `entityTypes` (name, optional `key` pattern in RE2, optional description) and `relationTypes` (name, `from` and `to` lists of entity types):

```sh
hack/kb-graph-schema.sh my-collection schema.yaml
```

The script goes through `kubectl port-forward` and reads the admin token from the cluster into a shell variable, never into an argument. It needs `jq` and the Python `yq` for a YAML file. `KB_GRAPH_SCHEMA_DRY_RUN=1` converts the file and counts, and contacts nothing.

**What it does.** A fact set that does not fit is refused with 422 and the first 20 violations by place and rule. A collection with a schema gets no extraction from documents, only curated facts. The tool `kb_graph_schema` shows the schema to an agent. The same file again changes nothing. A changed file needs a higher `version`, and a change that breaks a stored fact is refused with 409: add the new type, reload, then remove the old one.

**Limits.** Setting the flag back to false stops the check but keeps the stored schemas. A collection that already has extracted facts must be emptied and loaded again to get a schema.

More: [Knowledge base](../features/knowledge-base.md), [Knowledge graph](../features/knowledge-graph.md), [what works](../what-works.md).
