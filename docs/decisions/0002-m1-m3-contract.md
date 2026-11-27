# 0002 — Contract extensions for M1–M3

Status: accepted
Date: 2026-11-27

## Context

M1 (read-only browser), M2 (login) and the shell from M3 are built in parallel by several
agents. Sections 6 and 7 name the endpoints but not every shape.

## Decisions

1. **Selectors on `sub`.** Drill-down needs a filtered pod list. `labelSelector` and
   `fieldSelector` are passed to the API server unchanged and are part of the watch key.
2. **Containers view has no endpoint.** The client builds it from the pod's JSON object.
3. **Describe is generic.** No dependency on `k8s.io/kubectl`. The server renders the
   object as readable text and appends related events. It will not match `kubectl describe`
   line for line.
4. **Binary frame layout** carries the stream id, so several terminals can share one socket.
5. **Pre-session auth requests are protected by an exact Origin check** in place of the
   CSRF token, which does not exist yet at that point.
6. **Local auth mode outside a cluster.** `w9s serve --kubeconfig=PATH --users-file=PATH`
   runs with login, a file-backed user store and impersonation. It is for development and
   testing. The session cookie is always `Secure`; an `http://` external URL is accepted
   only for a loopback host, where browsers treat the origin as trustworthy.
7. **Shell stays off by default** (`features.exec=false`). In dev mode enabling the flag is
   enough, because there is no account to step up. With login it also needs a recent TOTP
   step-up.
8. **Write actions other than shell** (edit, delete, scale, restart, Secret reveal) stay in M3
   and are not part of this round.

Full wording: `docs/api.md`, appendix B.
