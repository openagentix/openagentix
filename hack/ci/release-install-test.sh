#!/usr/bin/env bash
# Offline tests of RELEASE_VERSION in install.sh (ADR 0018 Amendment 1, issue #207): install the signed release images, build nothing.
# Fake kubectl, docker, kind, k3d and helm record every call; the fake helm renders the same arguments with the real helm, so the test sees
# the images the cluster would get. No cluster, no Docker, no network. Needs: bash, jq, yq (the Python wrapper), helm, openssl, shasum.
set -u
cd "$(dirname "$0")/../.." || exit 1
ROOT=$PWD
F=0; N=0
eq(){ N=$((N+1)); if [ "$2" = "$3" ]; then echo "  ok   $1"; else echo "  FAIL $1 (got '$2', want '$3')"; F=1; fi; }
for c in helm jq yq openssl shasum; do command -v "$c" >/dev/null || { echo "ERROR: $c is required" >&2; exit 2; }; done
G=/usr/bin/grep
RT=$(mktemp -d); trap 'rm -rf "$RT"' EXIT
mkdir -p "$RT/bin" "$RT/kbin"
for c in jq yq openssl shasum; do ln -s "$(command -v "$c")" "$RT/bin/$c"; done
REAL_HELM=$(command -v helm)

echo "# release_check (hack/images.sh): what is accepted and what is refused"
chk(){ ( env -i PATH="$PATH" "$@" bash -c '. hack/images.sh; if release_check 2>"$0"; then echo ok; else head -1 "$0"; fi' "$RT/err" ); }
eq "not set: ok, nothing checked" "$(chk CLUSTER_TYPE=kind)" ok
eq "not set, with IMAGE_REGISTRY: still ok here (images_check owns that case)" "$(chk IMAGE_REGISTRY=reg.example/p)" ok
for v in v0.3.0 v0.3.0-rc.1 v1.0.0 v10.20.30 v0.3.0-rc.1.2; do eq "$v is accepted" "$(chk RELEASE_VERSION=$v)" ok; done
for v in 0.3.0 v0.3 v1 vv0.3.0 v01.2.3 v0.3.0+build latest main v0.3.0- 'v0.3.0 x' dev; do eq "'$v' is refused: not a semantic version tag" "$(chk "RELEASE_VERSION=$v" | $G -c 'must be a semantic version tag')" 1; done
eq "with IMAGE_REGISTRY: refused" "$(chk RELEASE_VERSION=v0.3.0 IMAGE_REGISTRY=reg.example/p | $G -c 'do not go together')" 1
eq "with ghcr.io/openagentix as IMAGE_REGISTRY: refused too" "$(chk RELEASE_VERSION=v0.3.0 IMAGE_REGISTRY=ghcr.io/openagentix | $G -c 'IMAGE_REGISTRY do not go together')" 1
eq "with IMAGE_PLATFORM: refused" "$(chk RELEASE_VERSION=v0.3.0 IMAGE_PLATFORM=linux/arm64 | $G -c 'IMAGE_PLATFORM do not go together')" 1
eq "with IMAGE_REBUILD=1: refused" "$(chk RELEASE_VERSION=v0.3.0 IMAGE_REBUILD=1 | $G -c 'IMAGE_REBUILD=1 do not go together')" 1
eq "remote with QUICKSTART_BYO=1: refused" "$(chk RELEASE_VERSION=v0.3.0 CLUSTER_TYPE=remote QUICKSTART_BYO=1 | $G -c 'sample container agent is not a release image')" 1
eq "kind with QUICKSTART_BYO=1: ok (the sample is built locally)" "$(chk RELEASE_VERSION=v0.3.0 CLUSTER_TYPE=kind QUICKSTART_BYO=1)" ok
eq "release_repo and release_tag" "$(RELEASE_VERSION=v0.3.0-rc.1 bash -c '. hack/images.sh; echo "$(release_repo kb) $(release_tag)"')" "ghcr.io/openagentix/kb 0.3.0-rc.1"

echo "# install.sh with RELEASE_VERSION: fake tools record every call"
cat > "$RT/bin/kubectl" <<EOS
#!/usr/bin/env bash
echo "kubectl \$*" >> "$RT/calls"
case "\$*" in *"get --raw /version"*) echo '{}';; *"get secret"*"-o jsonpath"*) echo ZmFrZQ==;; *"get secret"*"-o json") echo '{"data":{"key":"ZmFrZQ=="}}';; *"get secret"*) exit 1;; *"get validatingadmissionpolicy"*) echo '{"metadata":{"annotations":{"meta.helm.sh/release-name":"openagentix","meta.helm.sh/release-namespace":"openagentix-system"}}}';; *"get clustertrustbundle"*) echo FAKE-PUBLIC-CA;; esac
exit 0
EOS
cat > "$RT/bin/docker" <<EOS
#!/usr/bin/env bash
echo "docker \$*" >> "$RT/calls"
exit 0
EOS
# fake helm: template, lint, version are the real helm; upgrade records its arguments, renders the same arguments with the real helm and fails (the install stops there)
cat > "$RT/bin/helm" <<EOS
#!/usr/bin/env bash
case "\$1" in template|lint|version) exec "$REAL_HELM" "\$@";; esac
echo "helm \$*" >> "$RT/calls"
if [ "\$1" = upgrade ]; then
  a=(); skip=0; for x in "\${@:3}"; do [ \$skip = 1 ] && { skip=0; continue; }; case "\$x" in --wait|--create-namespace) ;; --timeout) skip=1;; *) a+=("\$x");; esac; done
  "$REAL_HELM" template "\${a[@]}" | yq -r 'select(.!=null)|(.spec.template.spec.containers[]?.image, .spec.jobTemplate.spec.template.spec.containers[]?.image)' | sort -u > "$RT/rendered-images"
  exit 1
fi
[ "\$1" = status ] && [ -n "\${FAKE_RELEASE:-}" ] && exit 0
[ "\$1 \$2" = "get values" ] && { echo "Error: release: not found" >&2; exit 1; }
exit 1
EOS
printf '#!/usr/bin/env bash\necho "kind $*" >> "%s/calls"\n[ "$1 $2" = "get clusters" ] && echo openagentix\nexit 0\n' "$RT" > "$RT/kbin/kind"
printf '#!/usr/bin/env bash\necho "k3d $*" >> "%s/calls"\n[ "$1 $2" = "cluster list" ] && echo %s\nexit 0\n' "$RT" "'[{\"name\":\"openagentix\"}]'" > "$RT/kbin/k3d"
chmod +x "$RT/bin/kubectl" "$RT/bin/docker" "$RT/bin/helm" "$RT/kbin/kind" "$RT/kbin/k3d"
RPATH="$RT/bin:/usr/bin:/bin"
if PATH="$RPATH" command -v kind >/dev/null || PATH="$RPATH" command -v k3d >/dev/null; then
  echo "  skip the install.sh cases: kind or k3d is in /usr/bin or /bin"; echo "checks=$N failed=$F (install cases skipped)"; exit "$F"
fi
inst(){ : > "$RT/calls"; rm -f "$RT/rendered-images"; local p=$RPATH; case " $* " in *" CLUSTER_TYPE=remote "*) ;; *) p="$RT/kbin:$RPATH";; esac
  env -i PATH="$p" HOME="$HOME" SKIP_PREREQS=1 SKIP_PREFLIGHT=1 CONTROL_PLANE_APISERVER_CIDRS=10.0.0.1/32 CONSOLE_APISERVER_CIDRS=10.0.0.1/32 DIAGNOSTICS_APISERVER_CIDRS=10.0.0.1/32 "$@" bash "$ROOT/install.sh" 2>&1; echo "exit=$?"; }
UPG(){ $G '^helm upgrade' "$RT/calls"; }
# TEST_DEBUG=1 prints what the last install rendered, said and called (to read a failure)
dbg(){ [ -z "${TEST_DEBUG:-}" ] || { echo "--- rendered images"; cat "$RT/rendered-images" 2>/dev/null; echo "--- output tail"; tail -12 <<<"$OUT"; echo "--- calls"; cut -c1-200 "$RT/calls" | tail -4; }; }
V=v0.3.0-rc.1; T=0.3.0-rc.1; GH=ghcr.io/openagentix

for ty in kind k3d; do
  OUT=$(inst CLUSTER_TYPE=$ty PROFILE=quickstart RELEASE_VERSION=$V)
  eq "$ty: the install reaches helm upgrade" "$(UPG | $G -c 'helm upgrade --install openagentix')" 1
  eq "$ty: no docker build, buildx, image, push or tag, no kind load, no k3d image import (nothing is built or loaded)" "$($G -cE '^docker (build|buildx|image|push|tag|load|save)|^kind load|^k3d image' "$RT/calls")" 0
  eq "$ty: it says so" "$($G -c "RELEASE_VERSION=$V: the platform images are ghcr.io/openagentix/<name>:$T" <<<"$OUT")" 1
  for pn in "gateway.stubModel stub-model" "controlPlane control-plane" "console console"; do
    set -- $pn
    eq "$ty: $1 gets $GH/$2 and the tag $T" "$(UPG | $G -c -- "--set-string $1.image.repository=$GH/$2 --set-string $1.image.tag=$T ")" 1
  done
  eq "$ty: no digest and no sourceHash is passed" "$(UPG | $G -cE 'image\.digest=|sourceHash=')" 0
  eq "$ty: every platform image the chart renders is ghcr.io/openagentix/<name>:$T (four; the rest is third party)" "$($G -c "^$GH/[a-z0-9-]*:$T\$" "$RT/rendered-images")/$($G -c 'openagentix' "$RT/rendered-images")" 4/4
  eq "$ty: none is left on openagentix/<name>:dev" "$($G -c '^openagentix/' "$RT/rendered-images")" 0
done

OUT=$(inst CLUSTER_TYPE=remote KUBE_CONTEXT=gke_p_z_c PROFILE=quickstart RELEASE_VERSION=$V)
dbg
eq "remote: no IMAGE_REGISTRY needed, the install reaches helm upgrade" "$(UPG | $G -c 'helm upgrade --install openagentix')" 1
eq "remote: no docker call (not even buildx), no kind, no k3d" "$($G -cE '^docker |^kind|^k3d' "$RT/calls")" 0
eq "remote: the four platform images are from ghcr.io by tag" "$($G -c "^$GH/[a-z0-9-]*:$T\$" "$RT/rendered-images")/$($G -c 'openagentix' "$RT/rendered-images")" 4/4
eq "remote: the render check only warns that the images are by tag (no refusal)" "$($G -c 'cannot be used on a remote cluster' <<<"$OUT")/$($G -c "WARN: .* runs $GH/" <<<"$OUT" | awk '{print ($1>0)?"warned":"none"}')" 0/warned

# the arm64 warning: only the one release that is amd64 only (v0.3.0-rc.1) warns; since v0.3.0-rc.2 every release image is an index with linux/arm64 as well
printf '#!/usr/bin/env bash\n[ "$1" = -m ] && [ -n "${FAKE_UNAME_M:-}" ] && { echo "$FAKE_UNAME_M"; exit 0; }\nexec /usr/bin/uname "$@"\n' > "$RT/bin/uname"; chmod +x "$RT/bin/uname"
warned(){ $G -c 'WARN: the release images' <<<"$1" | awk '{print ($1>0)?"warned":"none"}'; }
OUT=$(inst CLUSTER_TYPE=kind PROFILE=quickstart RELEASE_VERSION=v0.3.0-rc.2 FAKE_UNAME_M=arm64);   eq "arm64 + v0.3.0-rc.2: no amd64 warning" "$(warned "$OUT")" none
OUT=$(inst CLUSTER_TYPE=kind PROFILE=quickstart RELEASE_VERSION=v0.3.0 FAKE_UNAME_M=aarch64);      eq "aarch64 + v0.3.0: no amd64 warning" "$(warned "$OUT")" none
OUT=$(inst CLUSTER_TYPE=kind PROFILE=quickstart RELEASE_VERSION=v0.3.0-rc.1 FAKE_UNAME_M=arm64);   eq "arm64 + v0.3.0-rc.1 (amd64 only): the warning" "$(warned "$OUT")" warned
OUT=$(inst CLUSTER_TYPE=kind PROFILE=quickstart RELEASE_VERSION=v0.3.0-rc.1 FAKE_UNAME_M=x86_64); eq "x86_64 + v0.3.0-rc.1: no amd64 warning" "$(warned "$OUT")" none
OUT=$(inst CLUSTER_TYPE=remote KUBE_CONTEXT=gke_p_z_c PROFILE=quickstart RELEASE_VERSION=v0.3.0-rc.1 FAKE_UNAME_M=arm64); eq "arm64 + v0.3.0-rc.1 on remote: no amd64 warning (the nodes decide)" "$(warned "$OUT")" none

# every platform image path: the full demo values (as in components/quickstart/tests/run.sh), plus the diagnostics server
printf 'gateway: {stubModel: {enabled: true}}\nskills:\n  openagentix-canary:\n    oci: reg.example/skills/openagentix-canary@sha256:%s\ndiagnostics:\n  enabled: true\n  cluster: {enabled: true, logNamespaces: [diag-x], statusNamespaces: [diag-y]}\n' "$(printf 'c%.0s' $(seq 64))" > "$RT/all.yaml"
ALLV="$RT/all.yaml"; for f in schedules/demo-values.yaml notify/demo-values.yaml governance/demo-values.yaml governance/profiles-demo-values.yaml control-plane/demo-values.yaml console/demo-values.yaml; do ALLV="$ALLV $ROOT/components/$f"; done
OUT=$(inst CLUSTER_TYPE=remote KUBE_CONTEXT=gke_p_z_c RELEASE_VERSION=$V KOURIER_APISERVER_CIDRS=10.0.0.1/32 SKIP_SKILL=1 ANTHROPIC_API_KEY=x TELEGRAM_BOT_TOKEN=y TELEGRAM_ALLOWED_CHAT_IDS=1 VALUES_FILE="$ALLV")
dbg
eq "all images: the install reaches helm upgrade, no docker build or buildx" "$(UPG | $G -c 'helm upgrade --install openagentix')/$($G -cE '^docker (build|buildx)' "$RT/calls")" 1/0
for pn in "bridge telegram" "scheduling a2a-call" "gateway.stubModel stub-model" "knowledge.kb kb" "notify notify" "governance.a2a a2a-gate" "controlPlane control-plane" "console console" "diagnostics diagnostics"; do
  set -- $pn
  eq "all images: $1 gets $GH/$2 and the tag $T" "$(UPG | $G -c -- "--set-string $1.image.repository=$GH/$2 --set-string $1.image.tag=$T ")" 1
done
eq "all images: the chart renders nine images, each ghcr.io/openagentix/<name>:$T" "$($G -c "^$GH/[a-z0-9-]*:$T\$" "$RT/rendered-images")/$($G -c '^openagentix/' "$RT/rendered-images")" 9/0
eq "all images: nothing is hashed from the local source" "$(UPG | $G -c 'sourceHash=')" 0
# the names are the ones the release workflow publishes (hack/ci/dockerfiles.sh minus the samples under examples/)
PUB=$(hack/ci/dockerfiles.sh --json | jq -r '.include[]|select(.dir|startswith("examples/")|not)|.name' | sort)
USED=$($G -o "^$GH/[a-z0-9-]*" "$RT/rendered-images" | sed "s#^$GH/##" | sort)
eq "every image the installer uses is one the release publishes" "$(comm -23 <(printf '%s\n' "$USED") <(printf '%s\n' "$PUB") | tr -d '\n')" ""

# QUICKSTART_BYO=1 on kind: the sample is not a release image and is still built and loaded; the platform images are not
OUT=$(inst CLUSTER_TYPE=kind PROFILE=quickstart QUICKSTART_BYO=1 RELEASE_VERSION=$V)
eq "kind + QUICKSTART_BYO=1: one docker build (the sample only), one kind load of it" "$($G -c '^docker build -q -t registry.local/oa/echo-a2a:dev-' "$RT/calls")/$($G -c '^docker build' "$RT/calls")/$($G -c '^kind load docker-image registry.local/oa/echo-a2a:dev-[0-9a-f]* --name openagentix$' "$RT/calls")" 1/1/1
eq "kind + QUICKSTART_BYO=1: the platform images are still the release ones" "$(UPG | $G -c -- "--set-string controlPlane.image.repository=$GH/control-plane")" 1

# issue #317: on an upgrade (the release exists) the guard policies are applied and probed BEFORE helm upgrade; on a first install nothing of the kind is called
OUT=$(inst CLUSTER_TYPE=remote KUBE_CONTEXT=gke_p_z_c RELEASE_VERSION=$V KOURIER_APISERVER_CIDRS=10.0.0.1/32 SKIP_SKILL=1 ANTHROPIC_API_KEY=x TELEGRAM_BOT_TOKEN=y TELEGRAM_ALLOWED_CHAT_IDS=1 VALUES_FILE="$ALLV")
eq "first install: no guard policy is read, applied or probed" "$($G -cE 'validatingadmissionpolicy|--dry-run=server' "$RT/calls")" 0
OUT=$(inst CLUSTER_TYPE=remote KUBE_CONTEXT=gke_p_z_c RELEASE_VERSION=$V KOURIER_APISERVER_CIDRS=10.0.0.1/32 SKIP_SKILL=1 ANTHROPIC_API_KEY=x TELEGRAM_BOT_TOKEN=y TELEGRAM_ALLOWED_CHAT_IDS=1 VALUES_FILE="$ALLV" FAKE_RELEASE=1)
dbg
GPOL=$($G -n 'kubectl.* get validatingadmissionpolicy ' "$RT/calls" | head -1 | cut -d: -f1); GAPPLY=$($G -n 'kubectl.* apply --server-side.*openagentix-install -f -' "$RT/calls" | head -1 | cut -d: -f1)
GPROBE=$($G -n 'dry-run=server' "$RT/calls" | head -1 | cut -d: -f1); GHELM=$($G -n '^helm upgrade' "$RT/calls" | head -1 | cut -d: -f1)
eq "upgrade: the policies are read, applied and probed, in that order, all before helm upgrade" "$([ -n "$GPOL" ] && [ -n "$GAPPLY" ] && [ -n "$GPROBE" ] && [ -n "$GHELM" ] && [ "$GPOL" -lt "$GAPPLY" ] && [ "$GAPPLY" -lt "$GPROBE" ] && [ "$GPROBE" -lt "$GHELM" ] && echo yes || echo "no: $GPOL $GAPPLY $GPROBE $GHELM")" yes

echo "# refusals through install.sh: nothing is called"
for case in "version without v|RELEASE_VERSION=0.3.0|must be a semantic version tag" "latest|RELEASE_VERSION=latest|must be a semantic version tag" "with IMAGE_REGISTRY|RELEASE_VERSION=$V IMAGE_REGISTRY=reg.example/p|IMAGE_REGISTRY do not go together" "with IMAGE_PLATFORM|RELEASE_VERSION=$V IMAGE_PLATFORM=linux/amd64|IMAGE_PLATFORM do not go together" "remote with QUICKSTART_BYO|CLUSTER_TYPE=remote KUBE_CONTEXT=gke_p_z_c QUICKSTART_BYO=1 RELEASE_VERSION=$V|sample container agent is not a release image"; do
  IFS='|' read -r name envs msg <<<"$case"
  # shellcheck disable=SC2086
  OUT=$(inst PROFILE=quickstart $envs)
  eq "$name: refused with the reason, exit 1, nothing called" "$($G -c "$msg" <<<"$OUT")/$($G -c 'exit=1' <<<"$OUT")/$($G -c . "$RT/calls")" 1/1/0
done

echo "# without RELEASE_VERSION nothing changes"
OUT=$(inst CLUSTER_TYPE=kind PROFILE=quickstart)
eq "kind: images are built from source (docker build) and loaded" "$($G -c '^docker build -q -t openagentix/' "$RT/calls" | awk '{print ($1>0)?"built":"none"}')/$($G -c '^kind load docker-image' "$RT/calls")" built/1
eq "kind: tags are dev-<hash>, no repository is set, no release line" "$(UPG | $G -c -- '--set-string controlPlane.image.tag=dev-[0-9a-f]\{16\}')/$(UPG | $G -c 'image\.repository=')/$($G -c 'RELEASE_VERSION=' <<<"$OUT")" 1/0/0
eq "kind: sourceHash is still passed" "$(UPG | $G -c 'sourceHash=' | awk '{print ($1>0)?"yes":"no"}')" yes
OUT=$(inst CLUSTER_TYPE=kind PROFILE=quickstart RELEASE_VERSION=)
eq "an empty RELEASE_VERSION is the same as not set" "$($G -c '^docker build -q -t openagentix/' "$RT/calls" | awk '{print ($1>0)?"built":"none"}')" built
eq "the install.sh header documents RELEASE_VERSION" "$(sed -n '1,/^set -euo pipefail/p' install.sh | $G -c 'RELEASE_VERSION=vX.Y.Z')" 1

echo; echo "checks=$N failed=$F"
exit "$F"
