# API runbook

If the cache is unavailable, check `REDIS_HOST` first. If the change came
from the latest deploy, roll back with:

    kubectl rollout undo deployment/api

Then confirm that `/checkout` returns 200 before closing the incident.
