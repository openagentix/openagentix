"""Send one A2A SendMessage. Usage: a2a_send.py AGENT TEXT   (runs in a pod; stdlib only)"""
import base64, json, sys, urllib.request, uuid
agent, text = sys.argv[1], sys.argv[2]
# the controller reads the user from one identity token (unsigned: it names a user, it is not a credential; ADR 0006 Amendment 6)
b64 = lambda o: base64.urlsafe_b64encode(json.dumps(o, separators=(",", ":")).encode()).rstrip(b"=").decode()
token = b64({"alg": "none", "typ": "JWT"}) + "." + b64({"iss": "openagentix", "sub": "verify:a2a-send"}) + "."
url = "http://kagent-controller.kagent.svc.cluster.local:8083/agents/kagent/" + agent
body = {"jsonrpc": "2.0", "id": "1", "method": "SendMessage", "params": {"message": {
    "messageId": uuid.uuid4().hex, "role": "ROLE_USER", "parts": [{"text": text}]}}}
r = urllib.request.urlopen(urllib.request.Request(url, json.dumps(body).encode(),
    {"content-type": "application/json", "A2A-Version": "1.0", "Authorization": "Bearer " + token}), timeout=170)
print(json.dumps(json.loads(r.read()), indent=1))
