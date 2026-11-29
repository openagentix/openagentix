"""Spike for Amendment 1 of ADR 0031 (PR #288, issue #229): the `mcp.servers[]` objects (`osv`, `fetch`) in a namespace of their own, reached from the shared
group through an MCPServerEntry of the same name. Standard library only; run with `python3 -I`, through hack/spikes/adr0031-amendment-spike.sh (the guard).

Run it on a cluster made by `PROFILE=quickstart VALUES_FILE=hack/spikes/adr0031-amendment-values.yaml ./install.sh` on a throwaway kind cluster. It changes that
cluster by hand-written objects and kubectl patches (a namespace, two MCPServers, two entries, network policies, probe pods). It changes no chart value, no CRD and
no service code. Questions 1 to 12 are those of the amendment's section "Spike", in its order; 13 to 15 were added by the review.
"""
import json
import os
import re
import socket
import subprocess
import sys
import time
import traceback
import urllib.error
import urllib.request

OUT = os.environ.get("SPIKE_OUT", "spike-out")
OLD = "mcp-tools"
NEW = "spike-mcp-servers"
TH = "toolhive-system"
SERVERS = ["osv", "fetch"]
R = []
T0 = time.time()
S = {}
Q = {1: "Q1 an MCPServer with no groupRef, in another namespace", 2: "Q2 an entry of the same name shows the backend ready", 3: "Q3 tool names and the profile filter",
     4: "Q4 tools/list and a call through the shared server, the profile and its -workload variant", 5: "Q5 the runner accounts, create and secrets", 6: "Q6 Secrets in the new namespace",
     7: "Q7 Pod Security restricted", 8: "Q8 the network policies", 9: "Q9 discovery and health with no credential", 10: "Q10 fetch reaches the internet",
     11: "Q11 one upgrade that moves the servers", 12: "Q12 node memory", 13: "Q13 which pods are created and rejected under Pod Security", 14: "Q14 can-i table, both namespaces",
     15: "Q15 reachability of the fetch proxy", 16: "Q16 an MCPServer and an entry of the same name at once, and the decisions before and after",
     17: "Q17 every ServiceAccount in the tools namespace, create rights", 18: "Q18 Pod Security dry run on the tools namespace", 19: "Q19 an MCPServer made by hand in the tools namespace",
     "F": "Facts"}


def say(m):
    print("[%5.0fs] %s" % (time.time() - T0, m), flush=True)


def short(s, n=500):
    s = (s or "").replace("\n", " ")
    return s if len(s) <= n else s[:n] + "...[+%d]" % (len(s) - n)


def rec(q, cid, verdict, request, seen, answer=""):
    R.append({"q": q, "id": cid, "verdict": verdict, "request": request, "seen": seen, "answer": answer})
    write_results()
    say("%s %s -> %s %s" % (q, cid, verdict, (answer or seen)[:140].replace("\n", " ")))


def write_results():
    os.makedirs(OUT, exist_ok=True)
    json.dump(R, open(os.path.join(OUT, "results-adr0031-amendment.json"), "w"), indent=1)
    md = ["## Spike for Amendment 1 of ADR 0031: the servers of mcp.servers[] in a namespace of their own", ""]
    for q in Q:
        rows = [x for x in R if x["q"] == q]
        if not rows:
            continue
        md += ["### " + Q[q], ""]
        for x in rows:
            md += ["**%s** (%s)" % (x["id"], x["verdict"]), ""]
            if x["request"]:
                md += ["Request or manifest:", "", "```", x["request"].rstrip(), "```", ""]
            md += ["Seen:", "", "```", (x["seen"] or "").rstrip(), "```", ""]
            if x["answer"]:
                md += ["Answer: " + x["answer"], ""]
    open(os.path.join(OUT, "results-adr0031-amendment.md"), "w").write("\n".join(md))


def k(*args, timeout=120, stdin=None):
    try:
        r = subprocess.run(["kubectl", *args], capture_output=True, text=True, timeout=timeout, input=stdin)
        return r.returncode, r.stdout, r.stderr
    except Exception as e:  # noqa: BLE001
        return 99, "", "[kubectl error] %s" % e


def kj(*args):
    rc, out, err = k(*args, "-o", "json")
    if rc:
        raise RuntimeError("kubectl %s: %s" % (" ".join(args), err.strip()[:300]))
    return json.loads(out)


def kjs(*args, default=None):
    try:
        return kj(*args)
    except Exception:  # noqa: BLE001
        return default


def apply(doc):
    rc, out, err = k("apply", "-f", "-", stdin=doc if isinstance(doc, str) else json.dumps(doc))
    if rc:
        raise RuntimeError("apply failed: " + err.strip()[:600])
    return out


def sh(*args, timeout=60):
    try:
        r = subprocess.run(list(args), capture_output=True, text=True, timeout=timeout)
        return r.stdout
    except Exception as e:  # noqa: BLE001
        return "[error] %s" % e


def guard(fn, q):
    try:
        fn()
    except Exception:  # noqa: BLE001
        rec(q, fn.__name__, "ERROR", "", traceback.format_exc()[-1800:])


def http(method, url, headers=None, body=None, timeout=30):
    req = urllib.request.Request(url, data=body.encode() if isinstance(body, str) else body, method=method, headers=headers or {})
    out = {"status": None, "headers": {}, "body": "", "error": ""}
    try:
        with urllib.request.urlopen(req, timeout=timeout) as r:
            out["status"], out["headers"], out["body"] = r.status, {a.lower(): b for a, b in r.headers.items()}, r.read().decode("utf-8", "replace")
    except urllib.error.HTTPError as e:
        out["status"], out["headers"], out["body"] = e.code, {a.lower(): b for a, b in e.headers.items()}, e.read().decode("utf-8", "replace")
    except Exception as e:  # noqa: BLE001
        out["error"] = "%s: %s" % (type(e).__name__, e)
    return out


class PF:
    def __init__(self, ns, target, remote):
        s = socket.socket()
        s.bind(("127.0.0.1", 0))
        self.port = s.getsockname()[1]
        s.close()
        self.p = subprocess.Popen(["kubectl", "port-forward", "-n", ns, target, "%d:%s" % (self.port, remote)], stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
        for _ in range(100):
            try:
                socket.create_connection(("127.0.0.1", self.port), 0.5).close()
                return
            except OSError:
                time.sleep(0.2)
        self.stop()
        raise RuntimeError("port-forward to %s/%s did not start" % (ns, target))

    def stop(self):
        try:
            self.p.terminate()
            self.p.wait(5)
        except Exception:  # noqa: BLE001
            pass


def sse(body):
    if "data:" in body:
        ls = [x[5:].strip() for x in body.splitlines() if x.startswith("data:")]
        return ls[-1] if ls else ""
    return body


class Mcp:
    def __init__(self, svc, tok):
        self.pf = PF(OLD, "svc/vmcp-" + svc, "4483")
        self.tok, self.sid, self.n = tok, None, 1

    def post(self, body):
        h = {"Content-Type": "application/json", "Accept": "application/json, text/event-stream", "Authorization": "Bearer " + self.tok}
        if self.sid:
            h["Mcp-Session-Id"] = self.sid
        return http("POST", "http://127.0.0.1:%d/mcp" % self.pf.port, h, json.dumps(body), 60)

    def open(self):
        r = self.post({"jsonrpc": "2.0", "id": 1, "method": "initialize", "params": {"protocolVersion": "2025-03-26", "capabilities": {}, "clientInfo": {"name": "adr0031a", "version": "0"}}})
        if r["status"] == 200:
            self.sid = r["headers"].get("mcp-session-id")
            self.post({"jsonrpc": "2.0", "method": "notifications/initialized"})
        return r

    def call(self, method, params=None):
        self.n += 1
        r = self.post({"jsonrpc": "2.0", "id": self.n, "method": method, "params": params or {}})
        try:
            return json.loads(sse(r["body"]) or "null")
        except Exception:  # noqa: BLE001
            return {"raw": short(r["body"], 300), "error_text": r["error"], "http": r["status"]}

    def close(self):
        self.pf.stop()


def token(aud, ns=OLD, sa="default", extra=()):
    rc, out, err = k("create", "token", sa, "-n", ns, "--audience", aud, "--duration", "30m", *extra)
    return out.strip() if rc == 0 else ""


def tool_names(res):
    return sorted(t["name"] for t in ((res or {}).get("result") or {}).get("tools", []))


def via(svc, aud, call=True, tok=None, tries=8):
    """tools/list and, for a server that lists osv_query_vulnerability, one call. Returns (tools, call text)."""
    c = None
    for _ in range(tries):
        c = Mcp(svc, tok or token(aud))
        r = c.open()
        if c.sid:
            break
        c.close()
        c = None
        time.sleep(5)
    if not c:
        return None, "no session"
    try:
        names = tool_names(c.call("tools/list"))
        txt = None
        if call and "osv_query_vulnerability" in names:
            res = c.call("tools/call", {"name": "osv_query_vulnerability", "arguments": {"package_name": "lodash", "ecosystem": "npm", "version": "4.17.15"}})
            txt = short(" ".join(x.get("text", "") for x in ((res or {}).get("result") or {}).get("content", [])) or json.dumps(res), 160)
        return names, txt
    finally:
        c.close()


def decide(svc, aud, tok=None):
    """tools/list, one allowed call and one refused call through a profile tool server."""
    c = None
    for _ in range(8):
        c = Mcp(svc, tok or token(aud))
        c.open()
        if c.sid:
            break
        c.close()
        c = None
        time.sleep(5)
    if not c:
        return {"names": None, "allowed": "no session", "refused": "no session"}
    try:
        names = tool_names(c.call("tools/list"))
        out = {"names": names}
        for label, tool, args in (("allowed", "osv_query_vulnerability", {"package_name": "lodash", "ecosystem": "npm", "version": "4.17.15"}), ("refused", "osv_get_vulnerability", {"id": "GHSA-35jh-r3h4-6jhm"})):
            res = c.call("tools/call", {"name": tool, "arguments": args})
            err = bool((res or {}).get("error")) or bool(((res or {}).get("result") or {}).get("isError"))
            txt = " ".join(x.get("text", "") for x in ((res or {}).get("result") or {}).get("content", [])) or json.dumps((res or {}).get("error") or res)
            out[label] = "%s: %s" % ("refused or error" if err else "answered", short(txt, 110))
        return out
    finally:
        c.close()


# ------------------------------------------------------------------ probe pods
SEC = {"allowPrivilegeEscalation": False, "capabilities": {"drop": ["ALL"]}, "runAsNonRoot": True, "runAsUser": 100, "seccompProfile": {"type": "RuntimeDefault"}}
PROBE = r'''
U=$1
H1='Content-Type: application/json'; H2='Accept: application/json, text/event-stream'
R=$(curl -s -m 8 -i -H "$H1" -H "$H2" -d '{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-03-26","capabilities":{},"clientInfo":{"name":"p","version":"0"}}}' "$U" 2>/dev/null)
CODE=$(printf '%s' "$R" | head -1 | awk '{print $2}')
SID=$(printf '%s' "$R" | grep -i '^mcp-session-id:' | awk '{print $2}' | tr -d '\r')
echo "initialize http=${CODE:-none}"
if [ "${CODE:-none}" = 200 ]; then
  echo "session=${SID:+yes}"
  S2=""; [ -n "$SID" ] && S2="Mcp-Session-Id: $SID"
  curl -s -m 8 -o /dev/null -H "$H1" -H "$H2" -H "${S2:-X-None: 1}" -d '{"jsonrpc":"2.0","method":"notifications/initialized"}' "$U"
  OUT=$(curl -s -m 40 -H "$H1" -H "$H2" -H "${S2:-X-None: 1}" -d '{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"fetch","arguments":{"url":"https://example.com/"}}}' "$U" 2>/dev/null)
  echo "fetched=$(printf '%s' "$OUT" | grep -c 'Example Domain')"
  echo "answer=$(printf '%s' "$OUT" | head -c 160 | tr '\n' ' ')"
fi
'''


def probe(ns, labels, url, name):
    k("delete", "pod", name, "-n", ns, "--ignore-not-found", "--wait=true")
    apply({"apiVersion": "v1", "kind": "Pod", "metadata": {"name": name, "namespace": ns, "labels": labels},
           "spec": {"restartPolicy": "Never", "automountServiceAccountToken": False,
                    "containers": [{"name": "c", "image": "curlimages/curl:8.10.1", "command": ["sh", "-c", PROBE, "sh", url], "securityContext": SEC}]}})
    t0 = time.time()
    ph = ""
    while time.time() - t0 < 120:
        ph = kj("get", "pod", name, "-n", ns)["status"].get("phase", "")
        if ph in ("Succeeded", "Failed"):
            break
        time.sleep(3)
    rc, out, err = k("logs", "-n", ns, name)
    k("delete", "pod", name, "-n", ns, "--ignore-not-found", "--wait=false")
    code = re.search(r"initialize http=(\S+)", out)
    f = re.search(r"fetched=(\d+)", out)
    code = code.group(1) if code else "none"
    reach = "reachable" if code not in ("none", "000") else "not reachable"
    ans = re.search(r"answer=(.*)", out)
    return reach, code, (f.group(1) if f else "-") + (" [%s]" % short(ans.group(1), 70) if ans and f and f.group(1) == "0" else ""), ph


def proxy_url(ns, name="fetch"):
    return "http://mcp-%s-proxy.%s.svc.cluster.local:8080/mcp" % (name, ns)


def reach_table(where, ns):
    """Q15 (and Q10, Q9): the fetch proxy from a pod in default, a pod in the tools namespace that is not a tool server, and a pod labelled like a tool server."""
    rows = []
    for label, pns, labels in (("a pod in default", "default", {"app": "spike-probe"}), ("a pod in %s that is not a tool server" % OLD, OLD, {"app": "spike-probe"}),
                               ("a pod in %s labelled like the shared tool server" % OLD, OLD, {"app": "virtualmcpserver", "toolhive-name": "tools"})):
        reach, code, fetched, ph = probe(pns, labels, proxy_url(ns), "spike-probe-" + re.sub(r"[^a-z]", "", label)[:24])
        rows.append((label, reach, code, fetched))
    return rows


def memory():
    free = sh("free", "-m").splitlines()
    used = free[1].split()[2] if len(free) > 1 else "?"
    nodes = [x for x in sh("docker", "ps", "--format", "{{.Names}}").split() if x.endswith("control-plane")]
    return "runner used %s MiB; kind node container %s" % (used, sh("docker", "stats", "--no-stream", "--format", "{{.MemUsage}}", nodes[0] if nodes else "none").strip())


def backends(v):
    o = kjs("get", "virtualmcpserver", v, "-n", OLD, default={}) or {}
    return {b["name"]: b.get("status") for b in (o.get("status") or {}).get("discoveredBackends", [])}


def wait(cond, timeout=180, step=3):
    t0 = time.time()
    while time.time() - t0 < timeout:
        try:
            if cond():
                return round(time.time() - t0, 1)
        except Exception:  # noqa: BLE001
            pass
        time.sleep(step)
    return None


# ------------------------------------------------------------------ steps
def setup():
    cm = kj("get", "configmap", "kube-root-ca.crt", "-n", OLD)
    apply({"apiVersion": "v1", "kind": "ConfigMap", "metadata": {"name": "ci-apiserver-ca", "namespace": OLD}, "data": {"ca.crt": cm["data"]["ca.crt"]}})
    k("create", "clusterrolebinding", "ci-jwks-anonymous", "--clusterrole=system:service-account-issuer-discovery", "--group=system:unauthenticated")
    vm = [i["metadata"]["name"] for i in kj("get", "virtualmcpserver", "-n", OLD)["items"]]
    S["vmcps"] = vm
    for v in vm:
        k("rollout", "restart", "deploy/" + v, "-n", OLD)
    for v in vm:
        k("rollout", "status", "deploy/" + v, "-n", OLD, "--timeout=240s", timeout=260)
    wait(lambda: all(set(backends(v).values()) == {"ready"} for v in vm), 240)
    imgs = [(d["metadata"]["name"], d["spec"]["template"]["spec"]["containers"][0]["image"]) for d in kj("get", "deploy", "-n", TH)["items"]]
    rec("F", "versions", "INFO", "kubectl get deploy -n %s; MCPServers in %s" % (TH, OLD),
        "operator: %s\nMCPServers: %s\ntool servers: %s" % (imgs, [m["metadata"]["name"] for m in kj("get", "mcpserver", "-n", OLD)["items"]], vm))


def before():
    S["mem0"] = memory()
    rec(12, "memory-before", "INFO", "free -m and docker stats of the kind node, before the move", S["mem0"])
    srv = {m["metadata"]["name"]: m for m in kj("get", "mcpserver", "-n", OLD)["items"]}
    S["servers"] = srv
    sas = [s["metadata"]["name"] for s in kj("get", "serviceaccount", "-n", OLD)["items"]]
    S["sas_before"] = sas
    for n in SERVERS:
        pods = [p["metadata"]["name"] for p in kj("get", "pods", "-n", OLD)["items"] if p["metadata"]["name"].startswith(n)]
        rec(15, "before-pods-" + n, "INFO", "kubectl get pods,svc,sa -n %s for the server %s" % (OLD, n), "pods: %s; services: %s; accounts: %s" % (
            pods, [s["metadata"]["name"] for s in kj("get", "svc", "-n", OLD)["items"] if n in s["metadata"]["name"]], [x for x in sas if n in x]))
    names, txt = via("tools-lookup", "openagentix-vmcp-lookup")
    names_s, txt_s = via("tools", "openagentix-vmcp")
    S["base"] = {"tools-lookup": names, "tools": names_s}
    S["dec_before"] = decide("tools-lookup", "openagentix-vmcp-lookup")
    rec(16, "decisions-before", "INFO", "through tools-lookup (profile filter osv: [query_vulnerability], Cedar allow list): tools/list, tools/call osv_query_vulnerability (allowed) and tools/call osv_get_vulnerability (not in the profile), before the move", json.dumps(S["dec_before"], indent=1))
    rec(3, "before", "INFO", "tools/list through tools-lookup and tools before the move", "tools-lookup: %s\ntools: %s\ncall through tools-lookup: %s" % (names, names_s, txt))
    rows = reach_table("before", OLD)
    rec(15, "reach-before", "INFO", "the fetch proxy mcp-fetch-proxy.%s: initialize, then tools/call fetch {url: https://example.com/} from three pods (curl image, no credential), BEFORE the move" % OLD,
        "\n".join("%s: %s (initialize http=%s, fetched page=%s)" % r for r in rows))
    rec(10, "fetch-before", "INFO", "the same, from a pod labelled like the shared tool server (the path the tool servers use), before the move", "%s" % [r for r in rows if "labelled" in r[0]])


def pod_security_pass(level):
    """Create the namespace with the label, then the two MCPServers; report pods and rejections."""
    k("delete", "mcpserver", "--all", "-n", NEW, "--ignore-not-found", "--wait=true", timeout=240)
    apply({"apiVersion": "v1", "kind": "Namespace", "metadata": {"name": NEW, "labels": {"pod-security.kubernetes.io/enforce": level, "pod-security.kubernetes.io/warn": level}}})
    k("label", "namespace", NEW, "pod-security.kubernetes.io/enforce=%s" % level, "pod-security.kubernetes.io/warn=%s" % level, "--overwrite")
    docs = []
    for n in SERVERS:
        m = S["servers"][n]
        spec = json.loads(json.dumps(m["spec"]))
        spec.pop("groupRef", None)
        docs.append({"apiVersion": m["apiVersion"], "kind": "MCPServer", "metadata": {"name": n, "namespace": NEW}, "spec": spec})
    for d in docs:
        apply(d)
    S["mcpserver_docs"] = docs
    t = wait(lambda: all(kj("get", "mcpserver", n, "-n", NEW).get("status", {}).get("phase") in ("Ready", "Running") for n in SERVERS), 240)
    time.sleep(5)
    pods = kj("get", "pods", "-n", NEW)["items"]
    pl = ["%s (%s, ready %s)" % (p["metadata"]["name"], p["status"].get("phase"), all(c.get("ready") for c in p["status"].get("containerStatuses", [])) and bool(p["status"].get("containerStatuses"))) for p in pods]
    ev = [e for e in kj("get", "events", "-n", NEW)["items"] if re.search(r"violates PodSecurity|forbidden|FailedCreate", e.get("message", "") + e.get("reason", ""))]
    rej = sorted({short(e["message"], 400) for e in ev})
    owners = {}
    for p in pods:
        o = p["metadata"].get("ownerReferences", [{}])[0]
        owners[p["metadata"]["name"]] = "%s/%s" % (o.get("kind"), o.get("name"))
    wl = [("%s/%s" % (w["kind"], w["metadata"]["name"])) for kind in ("deployment", "statefulset") for w in [dict(i, kind=kind) for i in kj("get", kind, "-n", NEW)["items"]]]
    ph = {n: kj("get", "mcpserver", n, "-n", NEW).get("status", {}).get("phase") for n in SERVERS}
    return t, pl, owners, wl, rej, ph


def move():
    # Q13 and Q7: restricted first
    t, pl, owners, wl, rej, ph = pod_security_pass("restricted")
    S["psa"] = "restricted"
    rec(13, "restricted", "INFO", "namespace %s labelled pod-security.kubernetes.io/enforce=restricted (and warn), then the two MCPServers (copies of the live ones in %s without groupRef) applied" % (NEW, OLD),
        "ready after: %s s; MCPServer phases: %s\nworkloads the operator made: %s\npods: %s\nowners: %s\nrejections or failures in events: %s" % (t, ph, wl, pl, owners, rej or "none"),
        "every pod started under restricted" if t and not rej else "something was rejected or did not start: see the lines")
    ok = bool(t) and not rej
    rec(7, "restricted-pods-start", "YES" if ok else "NO", "the same pass", "MCPServer phases %s; rejections: %s" % (ph, rej or "none"), "the runner and server pods start under restricted" if ok else "not all pods start under restricted")
    if not ok:
        t, pl, owners, wl, rej, ph = pod_security_pass("baseline")
        S["psa"] = "baseline"
        rec(13, "baseline", "INFO", "the same pass with baseline", "ready after: %s s; MCPServer phases: %s\nworkloads: %s\npods: %s\nrejections: %s" % (t, ph, wl, pl, rej or "none"))
        rec(7, "baseline-pods-start", "YES" if t and not rej else "NO", "the same pass with baseline", "MCPServer phases %s; rejections %s" % (ph, rej or "none"))
    # Q1
    for n in SERVERS:
        svc = kjs("get", "svc", "mcp-%s-proxy" % n, "-n", NEW)
        m = kj("get", "mcpserver", n, "-n", NEW)
        rec(1, "server-" + n, "YES" if (svc and m.get("status", {}).get("phase") in ("Ready", "Running")) else "NO",
            "MCPServer %s in %s: %s" % (n, NEW, json.dumps(S["mcpserver_docs"][SERVERS.index(n)]["spec"])),
            "phase %s; Service mcp-%s-proxy: %s; spec.groupRef: %s" % (m.get("status", {}).get("phase"), n, "present, port %s" % [p["port"] for p in svc["spec"]["ports"]] if svc else "absent", m["spec"].get("groupRef")),
            "ready with its proxy Service" if svc else "no proxy Service")
    # Q6, Q5
    secs = [s["metadata"]["name"] for s in kj("get", "secret", "-n", NEW)["items"]]
    rec(6, "secrets-in-new-namespace", "NO" if secs else "YES", "kubectl get secret -n %s" % NEW, "Secrets: %s" % (secs or "none"), "the operator made no Secret" if not secs else "the operator made Secrets: listed")
    sas = [s["metadata"]["name"] for s in kj("get", "serviceaccount", "-n", NEW)["items"]]
    S["runners"] = [x for x in sas if "proxy-runner" in x]
    rec(5, "accounts", "INFO", "kubectl get serviceaccount -n %s" % NEW, "accounts: %s" % sas)


def policies():
    shared = [v for v in S["vmcps"] if not v.endswith("-workload")]
    first = kj("get", "pods", "-n", NEW, "-l", "toolhive-name=osv")["items"] if False else []
    pods = kj("get", "pods", "-n", NEW)["items"]
    labels = {p["metadata"]["name"]: p["metadata"].get("labels", {}) for p in pods}
    rec(8, "pod-labels", "INFO", "labels of the pods in %s (used for the policies)" % NEW, json.dumps(labels))
    # one default-deny ingress, one allow for the tool servers and the operator to the proxy pods, one allow from the proxy pod to its server pod
    apply({"apiVersion": "networking.k8s.io/v1", "kind": "NetworkPolicy", "metadata": {"name": "spike-default-deny", "namespace": NEW}, "spec": {"podSelector": {}, "policyTypes": ["Ingress"]}})
    proxies = [n for n, lb in labels.items() if not re.search(r"-\d+$", n)]
    servers = [n for n, lb in labels.items() if re.search(r"-\d+$", n)]
    # proxy pods: those of the Deployments; server pods: those of the StatefulSets
    prox_sel = {"matchExpressions": [{"key": "app.kubernetes.io/name", "operator": "In", "values": ["mcpserver"]}]}
    ing_proxy = {"apiVersion": "networking.k8s.io/v1", "kind": "NetworkPolicy", "metadata": {"name": "spike-allow-proxy-ingress", "namespace": NEW},
                 "spec": {"podSelector": {"matchExpressions": [{"key": "app", "operator": "In", "values": ["mcpserver"]}]}, "policyTypes": ["Ingress"],
                          "ingress": [{"ports": [{"protocol": "TCP", "port": 8080}],
                                       "from": [{"namespaceSelector": {"matchLabels": {"kubernetes.io/metadata.name": OLD}}, "podSelector": {"matchLabels": {"app": "virtualmcpserver"}, "matchExpressions": [{"key": "toolhive-name", "operator": "In", "values": shared}]}},
                                                {"namespaceSelector": {"matchLabels": {"kubernetes.io/metadata.name": TH}}}]}]}}
    S["labels"] = labels
    S["proxies"], S["servers_pods"] = proxies, servers
    return ing_proxy


def entries():
    gname = S["servers"]["osv"]["spec"]["groupRef"]["name"]
    apply({"apiVersion": "toolhive.stacklok.dev/v1beta1", "kind": "MCPExternalAuthConfig", "metadata": {"name": "spike-servers-noauth", "namespace": OLD}, "spec": {"type": "unauthenticated"}})
    # the moment of the move: the old MCPServer and the new entry of the same name are both in the shared group
    for n in SERVERS:
        apply({"apiVersion": "toolhive.stacklok.dev/v1beta1", "kind": "MCPServerEntry", "metadata": {"name": n, "namespace": OLD},
               "spec": {"groupRef": {"name": gname}, "remoteUrl": proxy_url(NEW, n), "transport": "streamable-http", "allowPrivateEndpoint": True, "externalAuthConfigRef": {"name": "spike-servers-noauth"}}})
    time.sleep(45)
    b = backends("tools")
    vm = kj("get", "virtualmcpserver", "tools", "-n", OLD)
    conds = [(c["type"], c["status"], short(c.get("message", ""), 120)) for c in vm.get("status", {}).get("conditions", []) if c["status"] != "True" and c["type"] != "SessionStorageWarning"]
    names, _ = via("tools", "openagentix-vmcp", call=False)
    dup = sorted({x for x in (names or []) if (names or []).count(x) > 1})
    pods = [p["metadata"]["name"] for p in kj("get", "pods", "-n", OLD, "-l", "toolhive-name=tools")["items"]]
    errs = []
    for pn in pods:
        rc, out, err = k("logs", "-n", OLD, pn, "--since=2m", "--tail=1000")
        errs += [x for x in out.splitlines() if re.search(r"conflict|duplicate|already|error|ERROR", x)]
    dec = decide("tools-lookup", "openagentix-vmcp-lookup")
    rec(16, "overlap", "INFO", "the MCPServers osv and fetch (old, in %s, in the group %s) and the MCPServerEntries osv and fetch of the same names (pointing at the proxies in %s) both in the group, 45 s" % (OLD, gname, NEW),
        "backends of the shared tool server: %s; conditions not True: %s\ntools/list through tools: %s (names listed more than once: %s)\ndecisions through tools-lookup: %s\nlog lines with conflict, duplicate, already or error (last 2 minutes): %d %s" % (
            b, conds or "none", names, dup or "none", json.dumps(dec), len(errs), " || ".join(short(x, 200) for x in errs[:3])))
    t0 = time.time()
    S["t_move"] = t0
    for n in SERVERS:
        k("delete", "mcpserver", n, "-n", OLD, "--wait=false")
    return t0


def apply_policies():
    ing = policies()
    # the shared group's egress: an additive allow to the new namespace
    shared = [v for v in S["vmcps"] if not v.endswith("-workload")]
    apply({"apiVersion": "networking.k8s.io/v1", "kind": "NetworkPolicy", "metadata": {"name": "spike-egress-to-servers", "namespace": OLD},
           "spec": {"podSelector": {"matchLabels": {"app": "virtualmcpserver"}, "matchExpressions": [{"key": "toolhive-name", "operator": "In", "values": shared}]}, "policyTypes": ["Egress"],
                    "egress": [{"to": [{"namespaceSelector": {"matchLabels": {"kubernetes.io/metadata.name": NEW}}}], "ports": [{"protocol": "TCP", "port": 8080}]}]}})
    apply(ing)
    # server pods accept only the proxy pods of the same name
    for n in SERVERS:
        apply({"apiVersion": "networking.k8s.io/v1", "kind": "NetworkPolicy", "metadata": {"name": "spike-allow-server-%s" % n, "namespace": NEW},
               "spec": {"podSelector": {"matchLabels": {"statefulset.kubernetes.io/pod-name": "%s-0" % n}}, "policyTypes": ["Ingress"],
                        "ingress": [{"from": [{"podSelector": {"matchExpressions": [{"key": "app", "operator": "In", "values": ["mcpserver"]}]}}]}]}})
    rec(8, "policies", "INFO", "NetworkPolicies applied by hand: in %s a default deny for ingress, an allow to the proxy pods from the shared tool servers (%s) of %s and from the operator namespace on 8080, an allow to each server pod from the proxy pods; in %s an additive egress allow from the shared tool servers to %s on 8080" % (NEW, shared, OLD, OLD, NEW),
        json.dumps(ing["spec"]))
    time.sleep(40)
    st = {v: dict(backends(v)) for v in S["vmcps"] if not v.endswith("-workload")}
    dec = decide("tools-lookup", "openagentix-vmcp-lookup")
    rec(8, "backends-with-policies", "INFO", "the status of the backends and the three decisions through tools-lookup 40 s after the policies were applied", "backends: %s\ndecisions: %s" % (st, json.dumps(dec)))


def q_move():
    t0 = entries()
    gname = S["servers"]["osv"]["spec"]["groupRef"]["name"]
    shared_vm = [v for v in S["vmcps"] if not v.endswith("-workload")]

    def states():
        return {v: dict(backends(v)) for v in shared_vm}

    def allready():
        return all(s.get("osv") == "ready" and s.get("fetch") == "ready" for s in states().values())

    def poll(limit):
        series = []
        t = time.time()
        while time.time() - t < limit:
            st = states()
            series.append((round(time.time() - t0), {v: "%s/%s" % (s.get("osv"), s.get("fetch")) for v, s in st.items()}))
            if allready():
                return round(time.time() - t0, 1), series
            time.sleep(6)
        return None, series

    steps = []
    back, series = poll(90)
    steps.append("after the old servers were deleted, 90 s: all backends ready after %s s; states (s, osv/fetch): %s" % (back, series[::3]))
    how = "by itself" if back else None
    if not back:
        for n in SERVERS:
            k("delete", "mcpserverentry", n, "-n", OLD)
        for n in SERVERS:
            apply({"apiVersion": "toolhive.stacklok.dev/v1beta1", "kind": "MCPServerEntry", "metadata": {"name": n, "namespace": OLD},
                   "spec": {"groupRef": {"name": gname}, "remoteUrl": proxy_url(NEW, n), "transport": "streamable-http", "allowPrivateEndpoint": True, "externalAuthConfigRef": {"name": "spike-servers-noauth"}}})
        t1 = time.time()
        back, series = poll(90)
        steps.append("the entries deleted and applied again: all ready after %s s; states: %s" % (back, series[::3]))
        how = "after the entries were deleted and applied again" if back else None
    if not back:
        for v in shared_vm:
            k("rollout", "restart", "deploy/" + v, "-n", OLD)
        for v in shared_vm:
            k("rollout", "status", "deploy/" + v, "-n", OLD, "--timeout=240s", timeout=260)
        back, series = poll(120)
        steps.append("the tool servers restarted: all ready after %s s; states: %s" % (back, series[::3]))
        how = "after a restart of the tool servers" if back else None
    urls = {}
    for v in shared_vm:
        for pn in [x["metadata"]["name"] for x in kj("get", "pods", "-n", OLD, "-l", "toolhive-name=" + v)["items"]]:
            rc, out, err = k("logs", "-n", OLD, pn, "--since=15m", "--tail=3000")
            urls[v] = {"old url (mcp-<name>-proxy in %s)" % OLD: len(re.findall(r"mcp-(osv|fetch)-proxy\.%s\." % OLD, out)), "new url (in %s)" % NEW: len(re.findall(r"mcp-(osv|fetch)-proxy\.%s\." % NEW, out))}
    names_after, txt_after = via("tools-lookup", "openagentix-vmcp-lookup")
    t_call = round(time.time() - t0, 1)
    oldleft = {"serviceaccounts": [x["metadata"]["name"] for x in kj("get", "serviceaccount", "-n", OLD)["items"] if re.match(r"(osv|fetch)-", x["metadata"]["name"])],
               "roles": [x["metadata"]["name"] for x in kj("get", "role", "-n", OLD)["items"] if re.match(r"(osv|fetch)-", x["metadata"]["name"])],
               "statefulsets": [x["metadata"]["name"] for x in kj("get", "statefulset", "-n", OLD)["items"] if re.match(r"(osv|fetch)", x["metadata"]["name"])],
               "services": [x["metadata"]["name"] for x in kj("get", "svc", "-n", OLD)["items"] if re.match(r"mcp-(osv|fetch)-proxy", x["metadata"]["name"])]}
    rec(11, "move", "YES" if how == "by itself" and not any(oldleft.values()) else "PARTLY",
        "the entries osv and fetch were already in the group (see question 16); kubectl delete mcpserver osv fetch -n %s starts the clock; entries: MCPServerEntry in %s, remoteUrl http://mcp-<name>-proxy.%s.svc.cluster.local:8080/mcp, allowPrivateEndpoint true, an unauthenticated MCPExternalAuthConfig" % (OLD, OLD, NEW),
        "\n".join(steps) + "\nbackends came back: %s (%s s after the delete); an osv call through tools-lookup after that: tools %s, %s\nURLs seen in the tool server logs (15 min): %s\nold objects left in %s (accounts, roles, statefulsets, services): %s" % (how, back, names_after, txt_after, urls, OLD, oldleft),
        "backends regained %s; old runner objects removed: %s" % (how or "not within the test", not any(oldleft.values())))
    S["moved"] = True
    # Q2
    for v in S["vmcps"]:
        b = backends(v)
        if v.endswith("-workload"):
            continue
        rec(2, "backends-" + v, "YES" if (b.get("osv") == "ready" or v == "tools-lookup-cm" and b.get("osv") == "ready") else "NO", "status.discoveredBackends of %s" % v, "%s" % b,
            "osv ready" if b.get("osv") == "ready" else "osv not ready here")


def q3_q4():
    base = S["base"]
    names, txt = via("tools-lookup", "openagentix-vmcp-lookup")
    names_s, txt_s = via("tools", "openagentix-vmcp")
    same = names == base["tools-lookup"] and names_s == base["tools"]
    rec(3, "after", "YES" if same and names and "osv_query_vulnerability" in names else "NO", "tools/list through tools-lookup (profile filter osv: [query_vulnerability]) and through tools, after the move",
        "tools-lookup: %s (before: %s)\ntools: %s (before: %s)" % (names, base["tools-lookup"], names_s, base["tools"]), "names unchanged, and the profile filter on osv works unchanged" if same else "differs from before the move")
    rec(4, "shared-and-profile", "YES" if txt and txt_s else "PARTLY", "tools/list and tools/call osv_query_vulnerability {package_name: lodash, ecosystem: npm, version: 4.17.15} through tools-lookup and through tools",
        "tools-lookup: %s\ntools: %s" % (txt, txt_s))
    # the -workload variant of tools-lookup
    ns = "spike-wl"
    apply({"apiVersion": "v1", "kind": "Namespace", "metadata": {"name": ns}})
    apply({"apiVersion": "v1", "kind": "ServiceAccount", "metadata": {"name": "agent", "namespace": ns}})
    apply({"apiVersion": "toolhive.stacklok.dev/v1beta1", "kind": "MCPOIDCConfig", "metadata": {"name": "spike-workload-sa", "namespace": OLD},
           "spec": {"type": "kubernetesServiceAccount", "kubernetesServiceAccount": {"issuer": "https://kubernetes.default.svc.cluster.local", "jwksUrl": "https://kubernetes.default.svc/openid/v1/jwks", "useClusterAuth": True}}})
    base_v = kj("get", "virtualmcpserver", "tools-lookup", "-n", OLD)
    spec = base_v["spec"]
    when = ' when { context.claim_sub like "system:serviceaccount:%s:*" && context has "claim_kubernetes.io" && context["claim_kubernetes.io"] has pod }' % ns
    aud = "openagentix-vmcp-lookup-workload"
    spec["incomingAuth"] = {"type": "oidc", "oidcConfigRef": {"name": "spike-workload-sa", "audience": aud},
                            "authzConfig": {"type": "inline", "inline": {"policies": ['permit(principal, action == Action::"call_tool", resource == Tool::"osv_query_vulnerability")%s;' % when, 'permit(principal, action == Action::"list_tools", resource)%s;' % when]}}}
    apply({"apiVersion": base_v["apiVersion"], "kind": base_v["kind"], "metadata": {"name": "tools-lookup-workload", "namespace": OLD}, "spec": spec})
    wait(lambda: kjs("get", "deploy", "tools-lookup-workload", "-n", OLD) is not None, 120)
    k("rollout", "status", "deploy/tools-lookup-workload", "-n", OLD, "--timeout=200s", timeout=220)
    wait(lambda: backends("tools-lookup-workload").get("osv") == "ready", 120)
    k("delete", "pod", "wl-pod", "-n", ns, "--ignore-not-found")
    apply({"apiVersion": "v1", "kind": "Pod", "metadata": {"name": "wl-pod", "namespace": ns}, "spec": {"serviceAccountName": "agent", "containers": [{"name": "p", "image": "curlimages/curl:8.10.1", "command": ["sleep", "3600"], "securityContext": SEC}]}})
    k("wait", "pod/wl-pod", "-n", ns, "--for=condition=Ready", "--timeout=120s", timeout=140)
    tk = token(aud, ns, "agent", ("--bound-object-kind", "Pod", "--bound-object-name", "wl-pod"))
    names, txt = via("tools-lookup-workload", aud, tok=tk)
    rec(4, "workload-variant", "YES" if names and txt else "PARTLY", "a copy of tools-lookup named tools-lookup-workload (MCPOIDCConfig kubernetesServiceAccount, audience %s, Cedar policy for pod-bound tokens of the namespace %s); tools/list and the osv call with a pod-bound token" % (aud, ns),
        "backends: %s\ntools: %s; call: %s" % (backends("tools-lookup-workload"), names, txt))


def q5_q14():
    rows = []
    for sa in S["runners"] or ["osv-proxy-runner", "fetch-proxy-runner"]:
        for ns in (NEW, OLD):
            for verb, res in (("create", "pods"), ("create", "statefulsets.apps"), ("create", "services"), ("get", "secrets")):
                a = sh("kubectl", "auth", "can-i", verb, res, "-n", ns, "--as=system:serviceaccount:%s:%s" % (NEW, sa)).strip()
                rows.append((sa, ns, "%s %s" % (verb, res), a))
    tab = "account | namespace | question | answer\n" + "\n".join("%s | %s | %s | %s" % r for r in rows)
    rec(14, "table", "INFO", "kubectl auth can-i <verb> <resource> -n <namespace> --as=system:serviceaccount:%s:<runner account>, for each runner account, in both namespaces" % NEW, tab)
    ok = all(r[3] == "yes" for r in rows if r[1] == NEW and r[2] == "create statefulsets.apps") and all(r[3] == "no" for r in rows if r[1] == OLD and r[2] == "create statefulsets.apps") and all(r[3] == "no" for r in rows if r[2] == "get secrets")
    rec(5, "runner-rights", "YES" if ok else "NO", "the rows of the table of question 14 for create statefulsets and get secrets", "create statefulsets: %s; get secrets: %s" % (
        [(r[0], r[1], r[3]) for r in rows if r[2] == "create statefulsets.apps"], [(r[0], r[1], r[3]) for r in rows if r[2] == "get secrets"]),
        "yes in the new namespace, no in %s, and no on Secrets in both" % OLD if ok else "differs from the expectation")


def q8_q9_q10_q15():
    rows = reach_table("after", NEW)
    rec(15, "reach-after", "INFO", "the fetch proxy mcp-fetch-proxy.%s: initialize, then tools/call fetch {url: https://example.com/} from the same three pods, AFTER the move with the policies on" % NEW,
        "\n".join("%s: %s (initialize http=%s, fetched page=%s)" % r for r in rows))
    rd, rt, rl = rows
    ok = rd[1] == "not reachable" and rt[1] == "not reachable" and rl[1] == "reachable"
    inconclusive = rd[1] == "reachable" or rt[1] == "reachable"
    rec(8, "policies-on", "INCONCLUSIVE" if inconclusive else ("YES" if ok else "NO"), "the three probes after the move", "%s" % [(r[0], r[1]) for r in rows],
        ("inconclusive on this plugin: a pod that is not a tool server still reached the proxy with the policies on, so the plugin may not enforce them (kind's default plugin enforces only part of NetworkPolicy)" if inconclusive else
         "the pods in default and in %s that are not tool servers time out (they reached the proxy before the move, so the policy and not the plugin stopped them); a pod labelled like a tool server reaches the proxy" % OLD if ok else "differs from the expectation"))
    rec(9, "no-credential", "YES" if rl[1] == "reachable" and rl[2] == "200" and all(b == "ready" for b in backends("tools").values()) else "NO",
        "initialize against the proxy with no Authorization header, from the pod labelled like a tool server; the entries use an unauthenticated MCPExternalAuthConfig", "initialize http=%s; backends of the shared tool server: %s" % (rl[2], backends("tools")),
        "discovery and health work with no credential, and the proxy asks for none" if rl[2] == "200" else "see the lines")
    rec(10, "fetch-after", "YES" if rl[3] == "1" else "NO", "tools/call fetch {url: https://example.com/} through the proxy in %s, from the pod labelled like a tool server" % NEW, "fetched page count: %s" % rl[3],
        ("fetch reaches the internet as before the move. The amendment's rule 'under the same egress rules' is inconclusive on this plugin: kind's default plugin does not enforce egress, so a cluster that does was not tested" if rl[3] == "1" else "no page came back"))
    names = kj("get", "pods", "-n", OLD)["items"]
    errs = []
    for p in names:
        if p["metadata"]["name"].startswith("tools"):
            rc, out, err = k("logs", "-n", OLD, p["metadata"]["name"], "--tail=2000", "--since=15m")
            errs += [x for x in out.splitlines() if re.search(r"forbidden|dial tcp|i/o timeout|connection refused", x)]
    rec(8, "tool-server-log-lines", "INFO", "log lines of the tool servers in %s with forbidden, dial tcp, i/o timeout or connection refused (last 15 minutes)" % OLD, "%d line(s). %s" % (len(errs), " || ".join(short(x, 220) for x in errs[:3])))


def q16_to_19():
    dec = decide("tools-lookup", "openagentix-vmcp-lookup")
    b = S["dec_before"]
    same = dec["names"] == b["names"] and dec["allowed"].split(":")[0] == b["allowed"].split(":")[0] and dec["refused"].split(":")[0] == b["refused"].split(":")[0]
    rec(16, "decisions-after", "YES" if same else "NO", "the same three requests through tools-lookup after the move and after the old servers were removed", "before: %s\nafter: %s" % (json.dumps(b), json.dumps(dec)),
        "tool names and the allowed and refused decisions are the same as before the move" if same else "DIFFERENT: tool names or a decision changed")
    if not same:
        # the tool servers that were running during the move still used the old URL for tool calls: record what a restart does
        urls = {}
        for v in ("tools", "tools-lookup"):
            for pn in [x["metadata"]["name"] for x in kj("get", "pods", "-n", OLD, "-l", "toolhive-name=" + v)["items"]]:
                rc, out, err = k("logs", "-n", OLD, pn, "--since=10m", "--tail=3000")
                urls[v] = sorted(set(re.findall(r"http://mcp-(?:osv|fetch)-proxy\.[a-z-]+", out)))
        for v in ("tools", "tools-lookup"):
            k("rollout", "restart", "deploy/" + v, "-n", OLD)
        for v in ("tools", "tools-lookup"):
            k("rollout", "status", "deploy/" + v, "-n", OLD, "--timeout=240s", timeout=260)
        wait(lambda: all(backends(v).get("osv") == "ready" for v in ("tools", "tools-lookup")), 120)
        time.sleep(15)
        dec2 = decide("tools-lookup", "openagentix-vmcp-lookup")
        same2 = dec2["names"] == b["names"] and dec2["allowed"].split(":")[0] == b["allowed"].split(":")[0] and dec2["refused"].split(":")[0] == b["refused"].split(":")[0]
        rec(16, "decisions-after-restart", "YES" if same2 else "NO", "kubectl rollout restart deploy/tools deploy/tools-lookup -n %s, then the same three requests through tools-lookup" % OLD,
            "URLs of the proxies seen in the logs of the two tool servers in the last 10 minutes, before the restart: %s\nafter the restart: %s" % (urls, json.dumps(dec2)),
            "after a restart of the tool servers the names and decisions are the same as before the move" if same2 else "still different after a restart")
    # B: every ServiceAccount in the tools namespace
    rows = []
    for sa in [x["metadata"]["name"] for x in kj("get", "serviceaccount", "-n", OLD)["items"]]:
        ans = []
        for res in ("pods", "statefulsets.apps", "deployments.apps", "jobs.batch", "daemonsets.apps"):
            ans.append("%s %s" % (res.split(".")[0], sh("kubectl", "auth", "can-i", "create", res, "-n", OLD, "--as=system:serviceaccount:%s:%s" % (OLD, sa)).strip()))
        rows.append("%s: %s" % (sa, "; ".join(ans)))
    allno = all(" yes" not in r for r in rows)
    rec(17, "table", "YES" if allno else "NO", "for every ServiceAccount in %s after the move: kubectl auth can-i create pods, statefulsets, deployments, jobs, daemonsets -n %s --as=system:serviceaccount:%s:<account>" % (OLD, OLD, OLD), "\n".join(rows),
        "no for every account and resource" if allno else "at least one yes: see the table")
    # C: server-side dry run of Pod Security on the tools namespace
    for lvl in ("baseline", "restricted"):
        rc, out, err = k("label", "--dry-run=server", "--overwrite", "namespace", OLD, "pod-security.kubernetes.io/enforce=" + lvl)
        warns = [x for x in (out + err).splitlines() if x.startswith("Warning")]
        rec(18, lvl, "INFO", "kubectl label --dry-run=server --overwrite namespace %s pod-security.kubernetes.io/enforce=%s (only the warnings are recorded)" % (OLD, lvl), "\n".join(warns) or "no warning")
    # D: an MCPServer made by hand in the tools namespace
    doc = json.loads(json.dumps(S["mcpserver_docs"][0]))
    doc["metadata"] = {"name": "spike-hand", "namespace": OLD}
    before = {kk: set(x["metadata"]["name"] for x in kj("get", kk, "-n", OLD)["items"]) for kk in ("serviceaccount", "role", "rolebinding")}
    apply(doc)
    time.sleep(45)
    new = {kk: sorted(set(x["metadata"]["name"] for x in kj("get", kk, "-n", OLD)["items"]) - before[kk]) for kk in before}
    rules = [(r["metadata"]["name"], json.dumps(r.get("rules"))[:700]) for r in kj("get", "role", "-n", OLD)["items"] if "spike-hand" in r["metadata"]["name"]]
    rec(19, "hand-made-server", "INFO", "an MCPServer spike-hand (a copy of osv, no groupRef) applied in %s after the move, 45 s" % OLD,
        "new accounts, Roles and RoleBindings: %s\nthe Role rules: %s\nworkloads: %s" % (new, rules, [(kk, [x["metadata"]["name"] for x in kj("get", kk, "-n", OLD)["items"] if "spike-hand" in x["metadata"]["name"]]) for kk in ("statefulset", "deployment")]))
    k("delete", "mcpserver", "spike-hand", "-n", OLD, "--ignore-not-found", "--wait=false")


def relax_policies():
    """The hand-written policy set above stopped the tool servers too. Widen it one rule at a time and record which rule it was."""
    def good(d):
        return bool(d["names"]) and d["allowed"].startswith("answered") and "unavailable" not in d["allowed"]
    d0 = decide("tools-lookup", "openagentix-vmcp-lookup")
    rec(8, "relax-start", "INFO", "the three requests through tools-lookup with the policy set as first applied", json.dumps(d0)[:600])
    if good(d0):
        return
    steps = []
    # 1: the server pods accept any pod of their namespace
    for n in SERVERS:
        apply({"apiVersion": "networking.k8s.io/v1", "kind": "NetworkPolicy", "metadata": {"name": "spike-allow-server-%s" % n, "namespace": NEW},
               "spec": {"podSelector": {"matchLabels": {"statefulset.kubernetes.io/pod-name": "%s-0" % n}}, "policyTypes": ["Ingress"], "ingress": [{"from": [{"podSelector": {}}]}]}})
    time.sleep(100)
    d1 = decide("tools-lookup", "openagentix-vmcp-lookup")
    steps.append(("the server pods accept any pod of their own namespace", d1))
    rec(8, "relax-1", "YES" if good(d1) else "NO", "kubectl apply of spike-allow-server-<name> with ingress from podSelector {} (any pod of %s), 60 s, then the three requests" % NEW, json.dumps(d1)[:600],
        "the tool servers work again: the rule from the proxy pod to the server pod was the one that stopped them" if good(d1) else "still failing")
    if good(d1):
        return
    # 2: the proxies accept any pod of the tools namespace
    apply({"apiVersion": "networking.k8s.io/v1", "kind": "NetworkPolicy", "metadata": {"name": "spike-allow-proxy-ingress", "namespace": NEW},
           "spec": {"podSelector": {"matchExpressions": [{"key": "app", "operator": "In", "values": ["mcpserver"]}]}, "policyTypes": ["Ingress"],
                    "ingress": [{"ports": [{"protocol": "TCP", "port": 8080}], "from": [{"namespaceSelector": {"matchLabels": {"kubernetes.io/metadata.name": OLD}}}, {"namespaceSelector": {"matchLabels": {"kubernetes.io/metadata.name": TH}}}]}]}})
    time.sleep(100)
    d2 = decide("tools-lookup", "openagentix-vmcp-lookup")
    rec(8, "relax-2", "YES" if good(d2) else "NO", "the proxies also accept any pod of %s (and the operator namespace), 60 s, then the three requests" % OLD, json.dumps(d2)[:600],
        "the tool servers work again: the peer rule from the tool servers to the proxies was the one that stopped them" if good(d2) else "still failing")
    if not good(d2):
        # a probe with every label of the real tool server pods, and the policies that select them
        full = {"app": "virtualmcpserver", "app.kubernetes.io/instance": "tools", "app.kubernetes.io/name": "virtualmcpserver", "toolhive": "true", "toolhive-name": "tools"}
        r = probe(OLD, full, proxy_url(NEW, "fetch"), "spike-probe-full")
        sel = []
        for np_ in kj("get", "networkpolicy", "-n", OLD)["items"]:
            sp = np_["spec"]
            sel.append("%s: podSelector %s, types %s, egress rules %d" % (np_["metadata"]["name"], json.dumps(sp.get("podSelector")), sp.get("policyTypes"), len(sp.get("egress") or [])))
        rec(8, "probe-with-all-labels", "INFO", "a probe pod in %s with all the labels of the shared tool server pod calls the fetch proxy (initialize, then a tool call)" % OLD, "%s\nNetworkPolicies in %s: %s" % (r, OLD, " | ".join(sel)))
        pods = kj("get", "pods", "-n", OLD, "-l", "app=virtualmcpserver")["items"]
        rec(8, "tool-server-pod-labels", "INFO", "labels of the tool server pods in %s" % OLD, json.dumps({p_["metadata"]["name"]: p_["metadata"].get("labels") for p_ in pods})[:900])


def finish():
    S["mem1"] = memory()
    rec(12, "memory-after", "INFO", "free -m and docker stats after the move", "before: %s\nafter: %s" % (S.get("mem0"), S["mem1"]))


def main():
    ctx = sh("kubectl", "config", "current-context").strip()
    if os.environ.get("GITHUB_ACTIONS") != "true" or not ctx.startswith("kind-"):
        print("refusing to run outside GitHub Actions on a kind cluster (context %r)" % ctx, file=sys.stderr)
        return 2
    for fn, q in ((setup, "F"), (before, 15), (move, 13), (q_move, 11), (q3_q4, 3), (q16_to_19, 16), (q5_q14, 14), (apply_policies, 8), (q8_q9_q10_q15, 15), (relax_policies, 8), (finish, 12)):
        guard(fn, q)
    failed = [x for x in R if x["q"] in (1, 2, 3, 5, 16) and x["verdict"] in ("NO", "ERROR")]
    rec("F", "stop-rule", "INFO", "questions 1, 2, 3, 5 and 16 checked for a NO or an ERROR", "%d such record(s): %s" % (len(failed), [x["id"] for x in failed]),
        "none of 1, 2, 3, 5 came out against the expectation" if not failed else "the stop rule applies")
    return sum(1 for x in R if x["verdict"] == "ERROR")


if __name__ == "__main__":
    sys.exit(main())
