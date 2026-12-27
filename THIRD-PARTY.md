# Third-party components

OpenAgentix installs, references or compiles in the components below. This repository does not copy their source code (see [NOTICE](NOTICE)). Each keeps its own licence.

Read on 2026-11-25 with the GitHub API (`gh api repos/<owner>/<repo>/license?ref=<tag>` and the `LICENSE` file at the pinned tag), or the Hugging Face model API for model weights. "Verified" means I read the licence file or the licence metadata at the version in the "Pinned" column. "Unverified" means I did not, and it says why. Nothing is guessed. Re-check before each release. This is not legal advice.

Status of the licences:

- **Permissive and verified**: Apache-2.0, MIT, BSD-2-Clause, BSD-3-Clause, ISC, PostgreSQL licence.
- **Flagged** items are listed again in "Flags" at the end.

## Installed by `install.sh` (runtime platform)

| Component | Pinned in this repo | Licence | Source | How verified |
|---|---|---|---|---|
| kagent (controller, UI, `golang-adk` harness image) | 1.1.1 (`components/runtime/versions.sh`; harness image by digest in `values.yaml`) | Apache-2.0 | https://github.com/kagent-dev/kagent | `LICENSE` at tag `v1.1.1`, read 2026-12-24 |
| Agent Substrate (control plane, `kubectl-ate`, gVisor worker image `ateworker-gvisor`) | 1.1.0 (`components/runtime/versions.sh`, `values/kagent.yaml`). Its router and egress gateway run a pre-release `agentgateway` build (see the next row) | Apache-2.0 | https://github.com/kagent-dev/substrate | `LICENSE` at tag `v1.1.0`, read 2026-12-24 |
| agentgateway | v1.8.1 (`components/model-gateway/install.sh`) | Apache-2.0 | https://github.com/agentgateway/agentgateway | `LICENSE` at tag `v1.8.1`, read 2026-12-27 |
| Gateway API CRDs | 1.6.3 (`components/model-gateway/install.sh`) | Apache-2.0 | https://github.com/kubernetes-sigs/gateway-api | `LICENSE` at tag `v1.6.3` |
| ToolHive (operator, vMCP) | 0.67.1 (`components/tools/install.sh`) | Apache-2.0 | https://github.com/stacklok/toolhive | `LICENSE` at tag `v0.67.1` |
| ToolHive MCP server `gofetch` (image) | 2.0.1 (`values.yaml`, `mcp.servers`) | Apache-2.0 | https://github.com/StacklokLabs/gofetch | `LICENSE` at tag `v2.0.1`; the image is pinned by tag only, and I did not check that the image was built from that tag |
| ToolHive MCP server `osv-mcp` (image) | 0.2.1 (`values.yaml`, `mcp.servers`) | Apache-2.0 | https://github.com/StacklokLabs/osv-mcp | `LICENSE` at tag `v0.2.1`; same note as above |
| Agent Kourier (chart and image) | 0.6.0 (`components/channels/kourier.sh`) | Apache-2.0 | https://github.com/agentkourier/agent-kourier | `LICENSE` at tag `v0.6.0`; the installer also verifies the chart and image with `cosign` when it is installed |
| kind and the node image `kindest/node` | kind 0.33+ (README), node `v1.37.0` (`hack/kind-config.yaml`) | Apache-2.0 (kind and Kubernetes) | https://github.com/kubernetes-sigs/kind, https://github.com/kubernetes/kubernetes | `LICENSE` at kind `v0.33.0` and Kubernetes `v1.37.0`. The node image also holds an operating system and container runtime, which I did not check |

## Pulled by the chart (observability, knowledge, memory)

| Component | Pinned in this repo | Licence | Source | How verified |
|---|---|---|---|---|
| VictoriaMetrics (single-node image) | v1.156.0, by digest (`values.yaml`) | Apache-2.0 | https://github.com/VictoriaMetrics/VictoriaMetrics | `LICENSE` at tag `v1.156.0` |
| Jaeger (image) | 2.23.0, by digest (`values.yaml`) | Apache-2.0 | https://github.com/jaegertracing/jaeger | `LICENSE` at tag `v2.23.0` |
| PostgreSQL (in image `pgvector/pgvector:pg17`) | 17, by digest (`values.yaml`) | PostgreSQL licence | https://github.com/postgres/postgres | `COPYRIGHT` on branch `REL_17_STABLE`; I did not read it at the exact minor version in the digest |
| pgvector (extension, in the same image) | the version inside the pinned digest is not recorded here; I read `v0.8.0` | PostgreSQL licence | https://github.com/pgvector/pgvector | `LICENSE` at tag `v0.8.0`. **Version in the digest: unverified** |
| llama.cpp server (image) | `server-b10088`, by digest (`values.yaml`) | MIT | https://github.com/ggml-org/llama.cpp | `LICENSE` at tag `b10088`. The image also holds an operating system layer I did not check |
| Embedding model `bge-small-en-v1.5` (GGUF, Q8_0, via `CompendiumLabs/bge-small-en-v1.5-gguf`) | repo and quantisation, **no revision pinned** (`values.yaml`, `knowledge.embeddings.model.hf`) | MIT | https://huggingface.co/BAAI/bge-small-en-v1.5, https://huggingface.co/CompendiumLabs/bge-small-en-v1.5-gguf | model card metadata through the Hugging Face API (`license: mit` for both repositories). I did not read a licence file |
| Embedding model `bge-base-en-v1.5` (GGUF, Q8_0, via `CompendiumLabs/bge-base-en-v1.5-gguf`) | same, no revision pinned (`memory.embeddings.model.hf`) | MIT | https://huggingface.co/BAAI/bge-base-en-v1.5, https://huggingface.co/CompendiumLabs/bge-base-en-v1.5-gguf | model card metadata, as above |
| rustfs (object store used by Agent Substrate) | set by the Substrate chart 1.1.0 (`rustfs/rustfs:1.0.3` in its render of 2026-12-24), **not pinned here** | Apache-2.0 | https://github.com/rustfs/rustfs | licence metadata of the default branch only. **Version: unverified** |
| agentgateway build inside Agent Substrate (`atenet-router` and `atenet-egress`) | `cr.agentgateway.dev/agentgateway:v0.0.0-alpha.9dcde506@sha256:73f8032edd52b7c9776e032f3e6663a74806eaf4974a9a193d034c85ea05d1e9`, set by the Substrate chart 1.1.0 (1.0.1 used v1.7.0). A pre-release build, **not our `agentgateway` pin above** | Apache-2.0 (the project's licence) | https://github.com/agentgateway/agentgateway | licence of the default branch only. **Version: unverified**; the commit behind the tag was not read |
| gVisor (sandbox runtime, delivered with Substrate's worker image) | SandboxConfig release `gvisor-default` v9, gVisor release 20261207.3 (Substrate chart 1.1.0 `sandboxconfig-gvisor.yaml`; v7 and v8 are disabled in it; `components/runtime/NOTES.md`); the gVisor version inside the image is **not recorded here** | Apache-2.0 | https://github.com/google/gvisor | licence metadata of the default branch only. **Version: unverified** |

## Container images of our own services and tools

| Component | Pinned in this repo | Licence | Source | How verified |
|---|---|---|---|---|
| distroless `static:nonroot` (final image of every Go service) | `nonroot` at `sha256:8ce6dd87e9823c5b48dcfb2c8604714ccb351ce59607327bcc4957448da279b5` in each `Dockerfile` | Apache-2.0 for the build files; the image holds Debian packages (base files, CA certificates, tzdata) with their own licences | https://github.com/GoogleContainerTools/distroless | `LICENSE` on the default branch. **Image contents: unverified** |
| Go toolchain image `golang:1.25` (build stage only, not shipped) | `1.25` at `sha256:699337d620559a59b4a2bb298ad59611e535d2ee755a34cf2d2a98f37578dc80` | BSD-3-Clause (Go); the image also holds Debian packages | https://github.com/golang/go | **Unverified** (not shipped in any final image) |
| crane (`gcr.io/go-containerregistry/crane`, used by `install.sh` to push the example skill) | `latest` (`install.sh`, `components/tools/install.sh`), **not pinned** | Apache-2.0 | https://github.com/google/go-containerregistry | `LICENSE` on the default branch. **Version: not pinned** |
| curl (`curlimages/curl:8.10.1`, README test commands only) | 8.10.1 | curl licence (MIT-style) | https://github.com/curl/curl | `COPYING` at tag `curl-8_10_1` |

## Compiled into our Go modules

Read on 2026-12-10 with `hack/third-party.sh`. For each Go module in this repository it lists the modules that `go list -deps -test ./...` compiles in (what the build and the tests use), with the version from `go.mod` and the licence found in the `LICENSE` or `COPYING` file of the module in the Go module cache. The script matches known phrases in the file text (Apache-2.0, MIT, BSD-2-Clause, BSD-3-Clause, ISC, MPL-2.0). It prints "not determined" when no phrase matches. None of the rows below is "not determined". It did not read nested licence files in sub-directories of a module. `AND` means that the root licence files hold the text of both licences. `hack/third-party.sh --check` fails when this file does not name a module and version that the script prints.

Not in the lists: `bridges/telegram`, `examples/agents/echo-a2a`, `services/a2a-gate`, `services/control-plane`, `services/stub-model`, `tools/a2a-call` and `tools/a2a-conform` compile in only the Go standard library. The standard library is BSD-3-Clause (Go). `hack/ci/guardtest` is a test tool and is not shipped in any image. The web app in `console/` uses npm packages that are not in this table (the release has a lockfile SBOM for them). Test-only modules appear because the script includes test packages.

Result: Apache-2.0, MIT, BSD-3-Clause and ISC only (ISC: `github.com/davecgh/go-spew`, in `hack/ci/guardtest` and `services/diagnostics`). No copyleft licence and no MPL-2.0 module was found in the compiled sets.

### `examples/use-cases/records`

| Module | Version | Licence (SPDX) |
|---|---|---|
| github.com/dustin/go-humanize | v1.0.1 | MIT |
| github.com/google/jsonschema-go | v0.4.3 | MIT |
| github.com/google/uuid | v1.6.0 | BSD-3-Clause |
| github.com/mattn/go-isatty | v0.0.20 | MIT |
| github.com/modelcontextprotocol/go-sdk | v1.8.0 | Apache-2.0 AND MIT |
| github.com/ncruces/go-strftime | v1.0.0 | MIT |
| github.com/remyoudompheng/bigfft | v0.0.0-20230129092748-24d4a6f8daec | BSD-3-Clause |
| github.com/segmentio/asm | v1.1.3 | MIT |
| github.com/segmentio/encoding | v0.5.4 | MIT |
| github.com/yosida95/uritemplate/v3 | v3.0.2 | BSD-3-Clause |
| golang.org/x/oauth2 | v0.35.0 | BSD-3-Clause |
| golang.org/x/sync | v0.20.0 | BSD-3-Clause |
| golang.org/x/sys | v0.42.0 | BSD-3-Clause |
| golang.org/x/time | v0.15.0 | BSD-3-Clause |
| modernc.org/libc | v1.70.0 | BSD-3-Clause AND MIT |
| modernc.org/mathutil | v1.7.1 | BSD-3-Clause |
| modernc.org/memory | v1.11.0 | BSD-3-Clause |
| modernc.org/sqlite | v1.46.2 | BSD-3-Clause |

### `hack/ci/guardtest`

| Module | Version | Licence (SPDX) |
|---|---|---|
| cel.dev/expr | v0.25.2 | Apache-2.0 |
| github.com/antlr4-go/antlr/v4 | v4.13.1 | BSD-3-Clause |
| github.com/beorn7/perks | v1.0.1 | MIT |
| github.com/blang/semver/v4 | v4.0.0 | MIT |
| github.com/cenkalti/backoff/v5 | v5.0.3 | MIT |
| github.com/cespare/xxhash/v2 | v2.3.0 | MIT |
| github.com/davecgh/go-spew | v1.1.2-0.20180830191138-d8f796af33cc | ISC |
| github.com/emicklei/go-restful/v3 | v3.13.0 | MIT |
| github.com/felixge/httpsnoop | v1.1.0 | MIT |
| github.com/fsnotify/fsnotify | v1.9.0 | BSD-3-Clause |
| github.com/fxamacker/cbor/v2 | v2.9.1 | MIT |
| github.com/go-logr/logr | v1.4.4 | Apache-2.0 |
| github.com/go-logr/stdr | v1.2.2 | Apache-2.0 |
| github.com/go-openapi/jsonpointer | v1.0.0 | Apache-2.0 |
| github.com/go-openapi/jsonreference | v1.0.0 | Apache-2.0 |
| github.com/go-openapi/swag | v0.28.0 | Apache-2.0 |
| github.com/go-openapi/swag/cmdutils | v0.28.0 | Apache-2.0 |
| github.com/go-openapi/swag/conv | v0.28.0 | Apache-2.0 |
| github.com/go-openapi/swag/fileutils | v0.28.0 | Apache-2.0 |
| github.com/go-openapi/swag/jsonutils | v0.28.0 | Apache-2.0 |
| github.com/go-openapi/swag/loading | v0.28.0 | Apache-2.0 |
| github.com/go-openapi/swag/mangling | v0.28.0 | Apache-2.0 |
| github.com/go-openapi/swag/netutils | v0.28.0 | Apache-2.0 |
| github.com/go-openapi/swag/pools | v0.28.0 | Apache-2.0 |
| github.com/go-openapi/swag/stringutils | v0.28.0 | Apache-2.0 |
| github.com/go-openapi/swag/typeutils | v0.28.0 | Apache-2.0 |
| github.com/go-openapi/swag/yamlutils | v0.28.0 | Apache-2.0 |
| github.com/google/cel-go | v0.29.2 | Apache-2.0 AND BSD-3-Clause |
| github.com/google/gnostic-models | v0.7.0 | Apache-2.0 |
| github.com/google/uuid | v1.6.0 | BSD-3-Clause |
| github.com/grpc-ecosystem/grpc-gateway/v2 | v2.30.0 | BSD-3-Clause |
| github.com/json-iterator/go | v1.1.12 | MIT |
| github.com/modern-go/concurrent | v0.0.0-20180306012644-bacd9c7ef1dd | Apache-2.0 |
| github.com/modern-go/reflect2 | v1.0.3-0.20250322232337-35a7c28c31ee | Apache-2.0 |
| github.com/munnerz/goautoneg | v0.0.0-20191010083416-a7dc8b61c822 | BSD-3-Clause |
| github.com/pmezard/go-difflib | v1.0.1-0.20181226105442-5d4384ee4fb2 | BSD-3-Clause |
| github.com/prometheus/client_golang | v1.24.0 | Apache-2.0 |
| github.com/prometheus/client_model | v0.6.2 | Apache-2.0 |
| github.com/prometheus/common | v0.70.0 | Apache-2.0 |
| github.com/prometheus/procfs | v0.21.1 | Apache-2.0 |
| github.com/spf13/cobra | v1.10.2 | Apache-2.0 |
| github.com/spf13/pflag | v1.0.10 | BSD-3-Clause |
| github.com/x448/float16 | v0.8.4 | MIT |
| go.opentelemetry.io/auto/sdk | v1.2.1 | Apache-2.0 |
| go.opentelemetry.io/contrib/instrumentation/net/http/otelhttp | v0.70.0 | Apache-2.0 AND BSD-3-Clause |
| go.opentelemetry.io/otel | v1.47.0 | Apache-2.0 AND BSD-3-Clause |
| go.opentelemetry.io/otel/exporters/otlp/otlptrace | v1.47.0 | Apache-2.0 AND BSD-3-Clause |
| go.opentelemetry.io/otel/exporters/otlp/otlptrace/otlptracegrpc | v1.47.0 | Apache-2.0 AND BSD-3-Clause |
| go.opentelemetry.io/otel/log | v1.47.0 | Apache-2.0 AND BSD-3-Clause |
| go.opentelemetry.io/otel/metric | v1.47.0 | Apache-2.0 AND BSD-3-Clause |
| go.opentelemetry.io/otel/sdk | v1.47.0 | Apache-2.0 AND BSD-3-Clause |
| go.opentelemetry.io/otel/trace | v1.47.0 | Apache-2.0 AND BSD-3-Clause |
| go.opentelemetry.io/proto/otlp | v1.11.0 | Apache-2.0 |
| go.yaml.in/yaml/v2 | v2.4.4 | Apache-2.0 AND MIT |
| go.yaml.in/yaml/v3 | v3.0.5 | Apache-2.0 AND MIT |
| golang.org/x/exp | v0.0.0-20260410095643-746e56fc9e2f | BSD-3-Clause |
| golang.org/x/net | v0.59.0 | BSD-3-Clause |
| golang.org/x/oauth2 | v0.36.0 | BSD-3-Clause |
| golang.org/x/sync | v0.23.0 | BSD-3-Clause |
| golang.org/x/sys | v0.48.0 | BSD-3-Clause |
| golang.org/x/term | v0.46.0 | BSD-3-Clause |
| golang.org/x/text | v0.42.0 | BSD-3-Clause |
| golang.org/x/time | v0.15.0 | BSD-3-Clause |
| google.golang.org/genproto/googleapis/api | v0.0.0-20260928230214-8a89bd6388cc | Apache-2.0 |
| google.golang.org/genproto/googleapis/rpc | v0.0.0-20260928230214-8a89bd6388cc | Apache-2.0 |
| google.golang.org/grpc | v1.83.2 | Apache-2.0 |
| google.golang.org/protobuf | v1.36.12 | BSD-3-Clause |
| gopkg.in/evanphx/json-patch.v4 | v4.13.0 | BSD-3-Clause |
| gopkg.in/inf.v0 | v0.9.1 | BSD-3-Clause |
| k8s.io/api | v0.37.3 | Apache-2.0 |
| k8s.io/apimachinery | v0.37.3 | Apache-2.0 |
| k8s.io/apiserver | v0.37.3 | Apache-2.0 |
| k8s.io/client-go | v0.37.3 | Apache-2.0 |
| k8s.io/component-base | v0.37.3 | Apache-2.0 |
| k8s.io/klog/v2 | v2.140.0 | Apache-2.0 |
| k8s.io/kube-openapi | v0.0.0-20260721132016-d427ff9ee9ad | Apache-2.0 |
| k8s.io/utils | v0.0.0-20260626114624-be93311217bd | Apache-2.0 |
| sigs.k8s.io/apiserver-network-proxy/konnectivity-client | v0.36.0 | Apache-2.0 |
| sigs.k8s.io/json | v0.0.0-20250730193827-2d320260d730 | Apache-2.0 AND BSD-3-Clause |
| sigs.k8s.io/randfill | v1.0.0 | Apache-2.0 |
| sigs.k8s.io/structured-merge-diff/v6 | v6.4.2 | Apache-2.0 |
| sigs.k8s.io/yaml | v1.6.0 | Apache-2.0 AND MIT AND BSD-3-Clause |

### `services/console`

| Module | Version | Licence (SPDX) |
|---|---|---|
| gopkg.in/yaml.v3 | v3.0.1 | Apache-2.0 AND MIT |

### `services/diagnostics`

| Module | Version | Licence (SPDX) |
|---|---|---|
| github.com/davecgh/go-spew | v1.1.1 | ISC |
| github.com/emicklei/go-restful/v3 | v3.12.2 | MIT |
| github.com/fxamacker/cbor/v2 | v2.9.0 | MIT |
| github.com/go-logr/logr | v1.4.3 | Apache-2.0 |
| github.com/go-openapi/jsonpointer | v0.21.0 | Apache-2.0 |
| github.com/go-openapi/jsonreference | v0.20.2 | Apache-2.0 |
| github.com/go-openapi/swag | v0.23.0 | Apache-2.0 |
| github.com/google/gnostic-models | v0.7.0 | Apache-2.0 |
| github.com/google/jsonschema-go | v0.4.3 | MIT |
| github.com/google/uuid | v1.6.0 | BSD-3-Clause |
| github.com/josharian/intern | v1.0.0 | MIT |
| github.com/json-iterator/go | v1.1.12 | MIT |
| github.com/mailru/easyjson | v0.7.7 | MIT |
| github.com/modelcontextprotocol/go-sdk | v1.8.0 | Apache-2.0 AND MIT |
| github.com/modern-go/concurrent | v0.0.0-20180306012644-bacd9c7ef1dd | Apache-2.0 |
| github.com/modern-go/reflect2 | v1.0.3-0.20250322232337-35a7c28c31ee | Apache-2.0 |
| github.com/munnerz/goautoneg | v0.0.0-20191010083416-a7dc8b61c822 | BSD-3-Clause |
| github.com/segmentio/asm | v1.1.3 | MIT |
| github.com/segmentio/encoding | v0.5.4 | MIT |
| github.com/spf13/pflag | v1.0.9 | BSD-3-Clause |
| github.com/x448/float16 | v0.8.4 | MIT |
| github.com/yosida95/uritemplate/v3 | v3.0.2 | BSD-3-Clause |
| go.yaml.in/yaml/v2 | v2.4.3 | Apache-2.0 AND MIT |
| go.yaml.in/yaml/v3 | v3.0.4 | Apache-2.0 AND MIT |
| golang.org/x/net | v0.55.0 | BSD-3-Clause |
| golang.org/x/oauth2 | v0.35.0 | BSD-3-Clause |
| golang.org/x/sync | v0.20.0 | BSD-3-Clause |
| golang.org/x/sys | v0.45.0 | BSD-3-Clause |
| golang.org/x/term | v0.43.0 | BSD-3-Clause |
| golang.org/x/text | v0.37.0 | BSD-3-Clause |
| golang.org/x/time | v0.15.0 | BSD-3-Clause |
| google.golang.org/protobuf | v1.36.8 | BSD-3-Clause |
| gopkg.in/evanphx/json-patch.v4 | v4.13.0 | BSD-3-Clause |
| gopkg.in/inf.v0 | v0.9.1 | BSD-3-Clause |
| gopkg.in/yaml.v3 | v3.0.1 | Apache-2.0 AND MIT |
| k8s.io/api | v0.35.0 | Apache-2.0 |
| k8s.io/apimachinery | v0.35.0 | Apache-2.0 |
| k8s.io/client-go | v0.35.0 | Apache-2.0 |
| k8s.io/klog/v2 | v2.130.1 | Apache-2.0 |
| k8s.io/kube-openapi | v0.0.0-20250910181357-589584f1c912 | Apache-2.0 |
| k8s.io/utils | v0.0.0-20251002143259-bc988d571ff4 | Apache-2.0 |
| sigs.k8s.io/json | v0.0.0-20250730193827-2d320260d730 | Apache-2.0 AND BSD-3-Clause |
| sigs.k8s.io/randfill | v1.0.0 | Apache-2.0 |
| sigs.k8s.io/structured-merge-diff/v6 | v6.3.0 | Apache-2.0 |
| sigs.k8s.io/yaml | v1.6.0 | Apache-2.0 AND MIT AND BSD-3-Clause |

### `services/kb`

| Module | Version | Licence (SPDX) |
|---|---|---|
| github.com/google/jsonschema-go | v0.4.3 | MIT |
| github.com/jackc/pgpassfile | v1.0.0 | MIT |
| github.com/jackc/pgservicefile | v0.0.0-20240606120523-5a60cdf6a761 | MIT |
| github.com/jackc/pgx/v5 | v5.13.0 | MIT |
| github.com/jackc/puddle/v2 | v2.2.3 | MIT |
| github.com/modelcontextprotocol/go-sdk | v1.9.0 | Apache-2.0 AND MIT |
| github.com/segmentio/asm | v1.1.3 | MIT |
| github.com/segmentio/encoding | v0.5.4 | MIT |
| github.com/yosida95/uritemplate/v3 | v3.0.2 | BSD-3-Clause |
| golang.org/x/oauth2 | v0.35.0 | BSD-3-Clause |
| golang.org/x/sync | v0.22.0 | BSD-3-Clause |
| golang.org/x/sys | v0.41.0 | BSD-3-Clause |
| golang.org/x/text | v0.41.0 | BSD-3-Clause |
| golang.org/x/time | v0.15.0 | BSD-3-Clause |

### `services/notify`

| Module | Version | Licence (SPDX) |
|---|---|---|
| github.com/google/jsonschema-go | v0.4.3 | MIT |
| github.com/modelcontextprotocol/go-sdk | v1.9.0 | Apache-2.0 AND MIT |
| github.com/segmentio/asm | v1.1.3 | MIT |
| github.com/segmentio/encoding | v0.5.4 | MIT |
| github.com/yosida95/uritemplate/v3 | v3.0.2 | BSD-3-Clause |
| golang.org/x/oauth2 | v0.35.0 | BSD-3-Clause |
| golang.org/x/sync | v0.22.0 | BSD-3-Clause |
| golang.org/x/sys | v0.47.0 | BSD-3-Clause |
| golang.org/x/time | v0.15.0 | BSD-3-Clause |
| gopkg.in/yaml.v3 | v3.0.1 | Apache-2.0 AND MIT |

### `tools/oa-eval`

| Module | Version | Licence (SPDX) |
|---|---|---|
| gopkg.in/yaml.v3 | v3.0.1 | Apache-2.0 AND MIT |

### `bridges/ax-adapter`

This module has a `replace` to a local checkout outside this repository, so the script cannot list it. These rows were read by hand on 2026-11-25 and are not checked by the script. The module cache could not resolve the `replace`, so nothing here was re-read on 2026-12-10.

| Module | Version | Used by | Licence | How verified |
|---|---|---|---|---|
| github.com/google/ax | `v0.0.0` replaced by a local path (`bridges/ax-adapter/go.mod`) | ax-adapter (benchmark bridge, not installed by default) | Apache-2.0 | licence metadata of the default branch only. **Pinned version: unverified** |
| go.ate.dev/substrate | v1.0.0 | ax-adapter | probably the same as Agent Substrate (Apache-2.0); the module path matches `kagent-dev/substrate` `go.mod` | **Unverified at v1.0.0** |
| google.golang.org/grpc | v1.83.2 | ax-adapter | Apache-2.0 | licence metadata at tag |
| google.golang.org/protobuf | v1.36.12 | ax-adapter | BSD-3-Clause | `LICENSE` at tag (text "Copyright 2018 The Go Authors", BSD wording); no SPDX id reported |
| golang.org/x/net | v0.60.0 | ax-adapter | BSD-3-Clause | `LICENSE` at tag, as above |
| google.golang.org/genproto/googleapis/rpc | v0.0.0-20260803160001-6ac0973c030d | ax-adapter | Apache-2.0 | licence metadata of the default branch only |

## Documentation site (not part of the platform)

| Component | Pinned in this repo | Licence | Source | How verified |
|---|---|---|---|---|
| Docusaurus (`@docusaurus/core`, `preset-classic`, `theme-mermaid`) | 3.10.2 (`website/package.json`) | MIT | https://github.com/facebook/docusaurus | `LICENSE` at tag `v3.10.2` |
| Other npm packages in `website/package-lock.json` | see lockfile | not scanned | | **Unverified.** Not shipped in the platform |

## Used as a service, not installed

The Anthropic API and the Telegram Bot API are used from your own accounts and are not bundled. Their terms are yours to read. OpenAgentix does not redistribute them.

## Flags

1. **Not pinned, so the licence read may not match what runs:** crane (`latest`), the embedding model weights (no revision), rustfs and the gVisor build inside Substrate's images, and the pgvector version inside its image digest.
2. **Unverified:** the licence of the rest of each container image's operating system layers (Debian or Ubuntu packages, with a mix of licences including copyleft ones, as in any such image; they are pulled at run time and not redistributed by this repository), the version-specific licence of `go.ate.dev/substrate` v1.0.0, `google/ax`, gVisor and rustfs, and the npm tree of the documentation site.
3. **Mixed licence:** `modelcontextprotocol/go-sdk` (v1.8.0 and v1.9.0) is partly MIT and partly Apache-2.0 per its `LICENSE`. Both are permissive. `gopkg.in/yaml.v3` is MIT and Apache-2.0.
4. **Not clearly "permissive" by SPDX tooling:** several repositories showed `NOASSERTION` in the GitHub API even though the text is permissive (PostgreSQL licence, curl, Go modules, protobuf-go, yaml.v3, go-sdk). A scanner such as ScanCode or FOSSA would help to confirm it. I read the texts above. I found no copyleft or non-commercial licence among the components I could read.
5. **Model weights** are licensed per their model cards (MIT). A model card is not a legal licence file, and the training data is not covered by that statement.
6. **SBOM and this table.** From release 0.3 each release image has an SPDX SBOM (made by syft from the pushed image, attached as a signed cosign attestation and published with the release, see [Verify a release](docs/diary/guide/verify-release.md)). The SBOM lists the packages syft finds inside our images: the Go modules compiled in and the Debian packages of the base image. It does not cover the upstream components that `install.sh` installs (kagent, agentgateway, ToolHive and the others above), and its licence fields come from package metadata, not from reading the licence files. This table stays the licence record for those. A licence scan is still not in CI. The SBOM step ran on the real tag `v0.3.0-rc.2` (a pre-release, 2026-12-09), which has one SBOM per image and platform as release files. Nobody has yet checked the SBOMs outside the release workflow.
