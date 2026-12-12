# Unused log/step/attention JSON APIs: removal scope

Task: wrapped_cloche-n2cz. Feature: unused-log-apis.

## Status

FINAL. The scope question is ruled (CLOCHE-Q392); the harness question is moot (CLOCHE-Q393).

## Problem

These endpoints (registered in `internal/adapters/web/handler.go:347-370`) have no caller except tests and docs:

| Endpoint | Group |
|---|---|
| `GET /api/runs/{id}/steps/{step}/output`, `.../input` | step IO |
| `GET /api/projects/{name}/workflows`, `.../workflows/{workflow}/steps/{step}/content` | workflow structure |
| `GET /api/runs/{id}/logs` | run logs |
| `GET /api/attempts/{id}/stream`, `/logs` | attempt logs |
| `GET /api/projects/{name}/attention` | attention list |

`docs/web-dashboard.md` ("JSON API", line ~156) says the JSON endpoints "remain stable". `GET /api/runs/{id}/stream` is also unused by the product but is read by `test/regression/testenv.go:213` (`CollectSSEEvents`, used by `test/regression/log_streaming_test.go:84,150`).

Note: the referenced `wbcs-main/report.md` was not available, so "no caller" is taken from the task text and only spot-checked (the CLI uses `/api/projects/{name}/tasks` only).

## Ruling

- **Keep all endpoints; document them** as unused-in-repo and potential future deprecation targets, to be addressed later (CLOCHE-Q392).
- **`/api/runs/{id}/stream` stays**, so the regression harness is unchanged. Nothing is removed, so how the harness would follow a run without it is deferred with the rest (CLOCHE-Q393).

## Design

Docs-only change, no code removed, no behaviour change:

1. In `docs/web-dashboard.md` "JSON API", add a subsection "Endpoints with no in-repo caller" listing the table above plus `/api/runs/{id}/stream` (used only by the regression harness).
2. State that they remain supported for now, but are candidates for deprecation and removal in a future release, so external clients should not rely on them long-term.
3. Keep the "stable" sentence, qualified by a pointer to that subsection.

Out of scope: removal, deprecation headers, harness changes, new tests. A later task can revisit removal using this list.
