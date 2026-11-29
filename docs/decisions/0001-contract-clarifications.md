# 0001 — Contract clarifications for M0

Status: accepted
Date: 2026-11-27

## Context

Sections 6 and 7 of the kickoff prompt define the HTTP and WebSocket contract but leave a
few shapes open. Backend and frontend are built in parallel, so both sides need the same
answer before code is written.

## Decisions

1. **Core group in WebSocket `gvr`.** `v1/pods`, matching the Kubernetes `apiVersion`
   notation. The server also accepts `_/v1/pods` so the HTTP path placeholder works too.
2. **Response bodies are objects, not bare arrays**: `{"namespaces":[...]}`,
   `{"resources":[...]}`. This leaves room to add fields later without breaking clients.
3. **`features` in `/api/me`** is an object of four booleans: `readOnly`, `exec`,
   `secretReveal`, `portForward`.
4. **Snapshot replacement.** A second `cols` frame on a live `id` means "replace the
   table". This is how a re-list after 410 Gone reaches the client.
5. **`err` is terminal** for its stream.
6. **Vite dev origin.** The Origin check stays exact in dev mode. `make dev` starts the Go
   server with `--external-url http://localhost:5173` so the socket opened through the
   Vite proxy passes the check. Nothing is relaxed.
7. **Module path** is `github.com/QuanBlue/k9w`, taken from the `origin` remote.
8. **Frontend package manager** is npm with a committed `package-lock.json`.

The full wording lives in `docs/api.md`, appendix A.
