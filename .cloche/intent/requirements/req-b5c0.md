---
id: req-b5c0
status: active
scope:
    level: domain
    domains:
        - container-runtime
        - security-safety
confidence: high
user_edited: true
provenance:
    kind: user
    ref: ""
    extracted_at: 2026-12-12T00:32:04.987091004Z
    extracted_by: cloche intent add
created: 2026-12-12T00:32:04.987132424Z
updated: 2026-12-12T03:09:37.68773298Z
---

A container { locked = true } step runs with a read-only project, a Docker --internal network whose only exit is an egress sidecar that allows the hosts in network_allow (default: the model API), and no-new-privileges; it ignores CLOCHE_EXTRA_MOUNTS and CLOCHE_EXTRA_ENV.

**Why:** Long-lived or untrusted agents get tighter limits than an ordinary workflow run; this is the lock-down guarantee that survives the removal of the old container profile (successor of req-4e9a and req-7eee; see docs/investigations/wrapped_cloche-i75.md).
