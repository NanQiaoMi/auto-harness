#!/usr/bin/env python3
"""Minimal process plugin for the plugin load benchmark.

Speaks the extension protocol over stdio with the standard library only:
answers the manifest handshake with one tool, exits on shutdown or EOF.
"""
import json
import os
import sys

NAME = os.environ.get("HARNESS_PLUGIN_NAME", "pluginfixture-py")


def reply(req_id, result=None, error=None):
    rec = {"schema_version": "1.0", "id": req_id}
    if error is not None:
        rec["error"] = error
    else:
        rec["result"] = result
    sys.stdout.write(json.dumps(rec) + "\n")
    sys.stdout.flush()


for line in sys.stdin:
    line = line.strip()
    if not line:
        continue
    req = json.loads(line)
    method = req.get("method")
    if method == "shutdown":
        break
    if method == "manifest":
        reply(req.get("id"), {
            "schema_version": "1.0",
            "name": NAME,
            "description": "plugin load benchmark fixture",
            "tools": [{
                "name": NAME.replace("-", "_") + "_ping",
                "description": "Answers pong.",
            }],
        })
    elif method == "tool.execute":
        reply(req.get("id"), {"content": "pong"})
    elif req.get("id"):
        reply(req.get("id"), error={"code": -32601, "message": "unknown method"})
