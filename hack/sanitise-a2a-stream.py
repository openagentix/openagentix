#!/usr/bin/env python3
"""Sanitise a recorded A2A server-sent-event stream so it can be checked in. An allowlist: only what is known is kept.

usage: sanitise-a2a-stream.py [--tool-names FILE] --out FILE < raw.sse

Kept, because they are structure and not content: the SSE framing, the JSON field names in KNOWN_KEYS, task states, roles, the part type
words, booleans, the token counts, and tool names that are listed in the tool names file (default hack/a2a-public-tool-names.txt, the
public tool names of the repository's examples).

Everything else is replaced:
  - every other string with "placeholder", ids and texts with stable placeholders (the same original always gets the same one, so ids and
    texts still match across events);
  - every other number with 0;
  - every JSON key that is not in KNOWN_KEYS with "key-NNNN";
  - tool arguments with {"arg": "placeholder"}, tool results with {"output": {"result": "placeholder"}};
  - every timestamp with one fixed value.
A tool name that is not listed becomes "tool-NNNN", and the script says so on stderr. A part that carries a file, bytes, a raw body or a URI
stops the run (exit 1). The output is written to a temporary file next to FILE and moved into place only when the whole stream was read: a
failed run leaves nothing behind. The input is read from stdin and is never written anywhere else.
"""
import argparse
import json
import os
import re
import sys
import tempfile

FIXED_TIME = "2026-01-01T00:00:00Z"

# JSON keys of the A2A stream and of the runtime's metadata that carry structure. A key that is not here is renamed.
KNOWN_KEYS = {
    "jsonrpc", "id", "result", "error", "code", "message", "task", "statusUpdate", "artifactUpdate", "contextId", "taskId", "messageId",
    "artifactId", "history", "artifacts", "artifact", "status", "state", "timestamp", "metadata", "parts", "role", "text", "data", "name",
    "args", "response", "output", "lastChunk", "append", "kind",
    "https://google.github.io/adk-docs/a2a/a2a-extension/", "https://kagent.dev/extensions/usage/v1",
    "kagent.dev/a2a/timeline-position", "kagent.dev/a2a/usage", "kagent.dev/a2a/task-created-at", "kagent.dev/a2a/part-type",
    "candidatesTokenCount", "promptTokenCount", "totalTokenCount", "cachedInputTokens", "inputTokens", "outputTokens", "reasoningTokens",
    "totalTokens",
}
TIME_KEYS = {"timestamp", "kagent.dev/a2a/timeline-position", "kagent.dev/a2a/task-created-at"}
ID_KEYS = {"taskId": "task", "contextId": "ctx", "messageId": "msg", "artifactId": "art"}
COUNT_KEYS = {"candidatesTokenCount", "promptTokenCount", "totalTokenCount", "cachedInputTokens", "inputTokens", "outputTokens",
              "reasoningTokens", "totalTokens"}
FORBIDDEN_KEYS = {"file", "bytes", "raw", "uri", "url", "fileWithBytes", "fileWithUri"}
STATES = {"TASK_STATE_" + s for s in ("SUBMITTED", "WORKING", "COMPLETED", "FAILED", "REJECTED", "CANCELED", "INPUT_REQUIRED", "AUTH_REQUIRED", "UNSPECIFIED")}
ROLES = {"ROLE_USER", "ROLE_AGENT", "ROLE_UNSPECIFIED"}
PART_TYPES = {"function_call", "function_response", "tool-call", "tool-result"}
EVENT_NAMES = {"message"}

maps = {}
unlisted = set()


def fake(kind, value):
    m = maps.setdefault(kind, {})
    if value not in m:
        m[value] = "%s-%04d" % (kind, len(m) + 1)
    return m[value]


def fake_text(value):
    m = maps.setdefault("text", {})
    if value not in m:
        m[value] = "Placeholder text %d." % (len(m) + 1)
    return m[value]


def load_names(path):
    with open(path, encoding="utf-8") as f:
        return {l.strip() for l in f if l.strip() and not l.startswith("#")}


def leaves(v):
    if isinstance(v, dict):
        return {"arg": "placeholder"}
    if isinstance(v, list):
        return [leaves(x) for x in v][:1]
    if isinstance(v, bool) or v is None:
        return v
    if isinstance(v, (int, float)):
        return 0
    return "placeholder"


def refuse(msg):
    sys.exit("sanitise-a2a-stream: " + msg)


def walk(v, path, names):
    """path is the tuple of keys above v."""
    if isinstance(v, list):
        return [walk(x, path, names) for x in v]
    if isinstance(v, dict):
        out = {}
        keymap = maps.setdefault("key", {})
        for k, x in v.items():
            if k in FORBIDDEN_KEYS:
                refuse("a '%s' field is not allowed in a stream that is checked in" % k)
            if k not in KNOWN_KEYS:
                if k not in keymap:
                    keymap[k] = "key-%04d" % (len(keymap) + 1)
                nk = keymap[k]
            else:
                nk = k
            if k == "args":
                out[nk] = leaves(x)
            elif k == "response":
                out[nk] = {"output": {"result": "placeholder"}}
            elif k in TIME_KEYS and isinstance(x, str):
                out[nk] = FIXED_TIME
            elif k in ID_KEYS and isinstance(x, str):
                out[nk] = fake(ID_KEYS[k], x)
            elif k == "id" and isinstance(x, str):
                out[nk] = fake("task" if path[-1:] == ("task",) else "call", x)
            elif k == "text" and isinstance(x, str):
                out[nk] = fake_text(x)
            elif k == "name" and isinstance(x, str) and path[-1:] == ("data",):
                if x in names:
                    out[nk] = x
                else:
                    unlisted.add(x)
                    out[nk] = fake("tool", x)
            else:
                out[nk] = walk(x, path + (k,), names)
                out[nk] = scalar(k, out[nk], path)
        return out
    return v


def scalar(key, v, path):
    """Allowlist for the scalar value under a known key; anything else is replaced."""
    if isinstance(v, (dict, list)):
        return v
    if isinstance(v, bool) or v is None:
        return v
    if isinstance(v, (int, float)):
        # the token counts, and the JSON-RPC id of the frame (a small number)
        return v if key in COUNT_KEYS or (key == "id" and not path) else 0
    if isinstance(v, str):
        if key == "jsonrpc" and v == "2.0":
            return v
        if key == "state" and v in STATES:
            return v
        if key == "role" and v in ROLES:
            return v
        if key == "kagent.dev/a2a/part-type" and v in PART_TYPES:
            return v
        return "placeholder"
    return v


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument("--out", required=True)
    here = os.path.dirname(os.path.abspath(__file__))
    ap.add_argument("--tool-names", default=os.path.join(here, "a2a-public-tool-names.txt"))
    a = ap.parse_args()
    names = load_names(a.tool_names)
    lines = []
    for line in sys.stdin.buffer:
        s = line.decode("utf-8").rstrip("\r\n")
        if s.startswith("data:"):
            body = json.loads(s[5:].strip())
            clean = walk(body, (), names)
            s = "data: " + json.dumps(clean, separators=(",", ":"), ensure_ascii=False)
        elif s.startswith("id:"):
            s = "id: " + fake("evt", s[3:].strip())
        elif s.startswith(":") or s == "":
            pass
        elif s.startswith("event:"):
            word = s[6:].strip()
            if word not in EVENT_NAMES:
                refuse("an event name that is not known")
            s = "event: " + word
        elif s.startswith("retry:"):
            s = "retry: 0"
        else:
            refuse("unexpected line in the stream: refusing to copy it")
        lines.append(s + "\n")
    d = os.path.dirname(os.path.abspath(a.out))
    fd, tmp = tempfile.mkstemp(dir=d, prefix=".sanitise-", suffix=".tmp")
    try:
        with os.fdopen(fd, "w", encoding="utf-8") as f:
            f.writelines(lines)
        os.replace(tmp, a.out)
    except BaseException:
        if os.path.exists(tmp):
            os.unlink(tmp)
        raise
    if unlisted:
        sys.stderr.write("sanitise-a2a-stream: %d tool name(s) are not in the tool names file and were replaced\n" % len(unlisted))


if __name__ == "__main__":
    main()
