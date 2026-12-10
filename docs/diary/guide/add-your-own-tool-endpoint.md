---
title: Add your own tool endpoint
sidebar_position: 9.74
description: How to put an MCP service that already runs into a tool profile with mcp.endpoints, in a tool group of its own with a header credential from a Secret. The values, the order, a check, the limits and the ADR.
---

# Add your own tool endpoint

Use this when you have an MCP service that runs as its own Deployment (a records service, an internal API with an MCP port) and an agent should call its tools. The service gets a **tool group of its own**, a header credential from a Secret you create, and a tool profile that lists only the tools you choose. It is off by default. With `mcp.endpoints` empty the default render does not change. The design is [ADR 0026](https://github.com/openagentix/openagentix/blob/main/docs/decisions/0026-use-case-wiring-contracts.md).

## Turn it on

The order matters, because the chart never creates a namespace it does not own and never renders a Secret.

1. Create the endpoint's namespace, Deployment and Service.
2. Create a Secret in the tools namespace (`mcp-tools` by default). Its key `value` holds the whole header value, for example `Bearer <token>`. The endpoint checks the same value. Create it from a file or standard input, never from a command argument.
3. Add the endpoint and a profile to your values file and install with the same `VALUES_FILE` list as every run.

```yaml
mcp:
  endpoints:
    - name: records                       # the tool prefix: records_get_case
      url: http://records.records-ns.svc.cluster.local:8080/mcp
      group: disputes                     # a tool group of its own (required)
      auth:
        header: {name: Authorization, secret: {name: records-mcp-auth, key: value}}
      ingress:
        podSelector: {app: records}       # the endpoint's pods; must not be empty
        port: 8080                        # the pod port
  profiles:
    - name: disputes
      codeMode: false
      tools:
        records: [get_case, list_open_cases]
        knowledge: [kb_search]            # the model sees knowledge-disputes_kb_search
```

`install.sh` stops before the chart when a header Secret is missing, finds `controlPlane.apiServerCIDRs` itself, and after the chart fails when a tool server of the group has a backend that is missing or not ready. ToolHive keeps such a tool server Ready with fewer tools, so a plain "Ready" says nothing. Put the profile on an agent with `agents[].toolProfile` (see the `bank` use case for a full example).

The render refuses an address literal, an internet URL, a platform namespace, the Kubernetes API service, an empty `podSelector`, a missing `port`, a header name such as `Host` or `Cookie`, a taken name, code mode, and an `egress.allow` entry that names the endpoint host. Each refusal is one sentence that names the value.

## Check that it works

```sh
kubectl get mcpgroup,mcpserverentry,virtualmcpserver -n mcp-tools
kubectl get networkpolicy -n records-ns | grep openagentix-endpoint-records
```

Then ask the agent a question that needs the tool and read the audit line of the profile's tool server. A call without the exact header value must get 401 from your endpoint.

## Limits

- The endpoint does not learn which agent called. The tool server does not forward the caller, so every call arrives as the platform. Per-agent rights are only what the profile filter gives.
- By default every tool server can read every Secret in the tools namespace through the API, so the header Secret is only as safe as that namespace. Turn on `mcp.virtual.ownServiceAccounts` to take that reach from the tool servers. See [Tool servers that cannot read Secrets](./tool-servers-without-secret-reach.md). It does not close the namespace.
- A profile that lists an endpoint tool stays out of the control plane catalog. Definitions and container agents cannot use it.
- Only the group mode with a credential exists. A shared group without a credential and internet endpoints are later slices.
- Proven on one kind cluster in CI. See [what works](../what-works.md).

More: [MCP endpoints](../features/mcp-endpoints.md), and the use cases `examples/use-cases/bank` and `examples/use-cases/equipment`.
