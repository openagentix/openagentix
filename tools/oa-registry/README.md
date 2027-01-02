# oa-registry

Small command for the governed registry ([ADR 0033](../../docs/decisions/0033-governed-registry.md)).

```sh
make test                                   # go test ./... -race -count=1
make build                                  # bin/oa-registry
bin/oa-registry hash version.yaml           # sha256:<64 hex>
bin/oa-registry hash --canonical version.yaml   # the text that is hashed, then the hash
cat version.yaml | bin/oa-registry hash -
```

`hash` prints the content hash of a `ToolServerVersion` or `ToolProfileVersion`: the hash of its `spec` as the API server will store it. Use it to fill `subject.hash` of a `RegistryApproval` or a `hash` of a profile's server reference in Git, before you apply.

- A `null` value is dropped, as the API server drops it.
- A field that the schema does not know is refused (the API server would prune it, so it is not part of the hash). The error names the field.
- A value of the wrong type is refused. Write `codeMode: true`, not `yes`, and quote a version such as `"1.4"`.
- Exit code 0: done. 1: the object is refused. 2: the command line or the file cannot be used.

One source for the hash: the controller's package `services/control-plane/internal/registry/contenthash`. A Go package under another module's `internal` directory cannot be imported, and a `replace` that leaves the module would break the controller's image build, so `internal/contenthash` here is a byte copy, with the same fixed vectors. A test fails when the copy differs from the original: change the controller's file and copy it here in the same pull request.
