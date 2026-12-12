---
id: req-32fa
status: active
scope:
    level: domain
    domains:
        - web-dashboard
        - security-safety
hints:
    - how is the signals endpoint authenticated
    - which token do tasks/create and tasks/update accept
confidence: high
user_edited: true
provenance:
    kind: commit
    ref: 80d176c320f3c67a0d59f2b436201676ded90beb
    extracted_at: 2026-11-11T19:53:14.490437814Z
    extracted_by: intent-scan
created: 2026-11-11T19:53:14.541496898Z
updated: 2026-11-11T19:53:14.541496898Z
---

Credentials that remain after the dashboard token removal: the per-project signal token (signals and tasks/create|update).

**Why:** Routes that carry their own credential stay guarded even though the rest of the dashboard is open.
