Feature: A DRA wake container reaches the daemon's HTTP API through the egress sidecar
  Inside a DRA wake, `cloche tasks ...` talks to the daemon's DRA API on the
  HTTP (dashboard) listener. The egress sidecar must forward that port as well
  as the gRPC port, and CLOCHE_DRA_URL must point at it, so the DRA write path
  works under the DRA credential. Per-domain authorization is unchanged: a DRA
  may touch its own domain's tasks and is refused (403) on another domain's.

  Scenario: A DRA wake marks a task in its own domain ready
    Given a DRA wake container for the domain "games" with its egress sidecar
    And the daemon has a task labelled "games" that is not ready
    When the wake runs "cloche tasks update" on that task adding the "ready" label
    Then the command succeeds inside the wake container
    And the daemon's task carries the "ready" label

  Scenario: A DRA wake cannot mark another domain's task ready
    Given a DRA wake container for the domain "games" with its egress sidecar
    And the daemon has a task labelled "billing" that is not ready
    When the wake runs "cloche tasks update" on that task adding the "ready" label
    Then the command fails inside the wake container with HTTP 403
    And the refusal names the DRA domain "games"
    And the daemon's task does not carry the "ready" label

  Scenario: A DRA wake still cannot reach hosts outside the allowlist
    Given a DRA wake container for the domain "games" with its egress sidecar
    When the wake makes a request to a host that is not allowlisted
    Then the wake's request is refused by the egress sidecar

  Scenario: The DRA wake sidecar forwards both the daemon gRPC and HTTP ports
    Given the daemon listens for gRPC on port 50051 and for HTTP on port 8080
    When a DRA wake container is set up
    Then the wake's sidecar forwards port 50051 to the daemon
    And the wake's sidecar forwards port 8080 to the daemon

  Scenario: A shared gRPC and HTTP port is forwarded only once
    Given the daemon listens for gRPC and for HTTP on the same port 8080
    When a DRA wake container is set up
    Then the wake's sidecar forwards port 8080 to the daemon exactly once

  Scenario Outline: CLOCHE_DRA_URL points at the sidecar for every HTTP listen form
    Given the daemon's HTTP listen address is configured as "<listen>"
    When a DRA wake container is set up
    Then the wake's CLOCHE_DRA_URL targets "host.docker.internal:8080"

    Examples:
      | listen         |
      | 127.0.0.1:8080 |
      | 0.0.0.0:8080   |
      | localhost:8080 |
      | :8080          |

  Scenario: The DRA docs list the daemon HTTP API in the network destination table
    When docs/dras.md is read for the DRA network destinations
    Then the destination table has a row for the daemon HTTP API "/api/dra/" as a TCP forward
    And that row says it is used under the DRA credential

  Scenario: The DRA docs Tests section mentions the in-container HTTP API test
    When docs/dras.md is read for the DRA tests
    Then the Tests section describes a Docker-backed test of a DRA wake reaching the HTTP API through the sidecar
