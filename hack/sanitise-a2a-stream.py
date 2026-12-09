#!/usr/bin/env python3
"""Sanitise a recorded A2A server-sent-event stream so it can be checked in.

usage: sanitise-a2a-stream.py < raw.sse > clean.sse

Keeps the event structure, the field names and the tool names. Replaces message text, tool arguments, tool results and every id with
short neutral placeholders (the same original value always gets the same placeholder, so ids and texts still match across events).
Timestamps become one fixed value. Token counts are kept. The input is read from stdin and is never written anywhere else.
"""
import json
import sys

FIXED_TIME = "2026-01-01T00:00:00Z"
TIME_KEYS = {"timestamp", "kagent.dev/a2a/timeline-position", "kagent.dev/a2a/task-created-at"}
ID_KEYS = {"taskId": "task", "contextId": "ctx", "messageId": "msg", "artifactId": "art"}

maps = {}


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


def leaves(v):
    if isinstance(v, dict):
        return {k: leaves(x) for k, x in v.items()}
    if isinstance(v, list):
        return [leaves(x) for x in v]
    if isinstance(v, bool) or v is None:
        return v
    if isinstance(v, (int, float)):
        return 0
    return "placeholder"


def walk(v, path=()):
    if isinstance(v, list):
        return [walk(x, path) for x in v]
    if not isinstance(v, dict):
        return v
    out = {}
    for k, x in v.items():
        if k in TIME_KEYS and isinstance(x, str):
            out[k] = FIXED_TIME
        elif k in ID_KEYS and isinstance(x, str):
            out[k] = fake(ID_KEYS[k], x)
        elif k == "id" and isinstance(x, str):
            # a task id (result.task.id) or a tool call id; the JSON-RPC id is a number and is kept
            out[k] = fake("task" if path[-1:] == ("task",) else "call", x)
        elif k == "text" and isinstance(x, str):
            out[k] = fake_text(x)
        elif k == "args":
            out[k] = leaves(x)
        elif k == "response":
            out[k] = {"output": {"result": "placeholder"}}
        else:
            out[k] = walk(x, path + (k,))
    return out


def main():
    for line in sys.stdin.buffer:
        s = line.decode("utf-8").rstrip("\r\n")
        if s.startswith("data:"):
            body = json.loads(s[5:].strip())
            s = "data: " + json.dumps(walk(body), separators=(",", ":"), ensure_ascii=False)
        elif s.startswith("id:"):
            s = "id: " + fake("evt", s[3:].strip())
        elif s and not s.startswith(":") and not s.startswith("event:") and not s.startswith("retry:"):
            sys.exit("unexpected line in the stream: refusing to copy it")
        sys.stdout.write(s + "\n")


if __name__ == "__main__":
    main()
