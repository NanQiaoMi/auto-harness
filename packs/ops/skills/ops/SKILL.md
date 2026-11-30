---
name: ops
description: Diagnose a running service; use when the task triages logs, configuration or a failing deployment.
---
# Service diagnosis

1. State the symptom and its impact before changing anything.
2. Read the evidence: logs, recent deploys, configuration and process state.
3. Prefer read-only commands (`ps`, `df`, `journalctl`, `kubectl get`) and name
   the command that produced each fact.
4. Give a timeline with exact timestamps, then the root cause, then the smallest
   immediate action. Say what you did not check.
