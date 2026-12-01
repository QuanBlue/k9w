# 0010 — Port forwarding as a sandboxed HTTP proxy

Status: accepted
Date: 2026-12-01

Supersedes item 6 of [0005](0005-write-actions.md) ("Port-forward stays out of scope").

## Context

k9s forwards a local TCP port to a pod (`shift-f`). A browser cannot listen on a port, and k9w must not open ports of its own host for its users. What a browser can use is HTTP. Serving a pod's pages from k9w means serving untrusted content from the server that holds the user's session.

## Decision

1. **An HTTP reverse proxy** to one port of one pod, at `<base>/_pf/<token>/...`, over the API server's port-forward stream (WebSocket, SPDY when the API server refuses that), opened with the user's identity. Plain HTTP and WebSocket upgrades only.
2. **Off by default** (`--feature-port-forward`), behind the gates of a write: CSRF, flag, step-up, protected namespaces, a `SelfSubjectAccessReview` for `create pods/portforward`, and the API server again at every connection. `--read-only` does not control it.
3. **The token is the credential**: 256 random bits, stored as a hash in memory, bound to session, user, cluster, namespace, pod UID and port. It cannot be a cookie check, because a sandboxed page's own requests carry no cookies. It ends when stopped, after 15 minutes idle, after 12 hours or the session's end (any end: logout, step-up rotation, epoch, idle), when access or the pod goes away, and at a restart. At most 5 per user and 50 per server.
4. **The page is sandboxed**: `Content-Security-Policy: sandbox` without `allow-same-origin` on every answer, so it never shares k9w's origin. Request and response headers are allowlists, so no cookie crosses in either direction.
5. Because the sandboxed page is cross-origin to itself, `Cross-Origin-Resource-Policy` is `same-origin` on documents only and `cross-origin` on subresources, and `Origin: null` requests get a CORS grant without credentials. With `same-origin` everywhere the page's own scripts, styles and images do not load (checked in Chromium). There is no `Cross-Origin-Opener-Policy` under `/_pf/`.
6. **`--port-forward-origin`** (optional, recommended) puts the links on another host name of the same server, which then serves forwards and health checks only. It keeps a hostile page off k9w's host name.
7. The token travels in the path, so relative links of the application work without rewriting. HTML and scripts are never rewritten: only `Location` headers are.

## Consequences

- Applications that use cookies or local storage, so most with their own sign-in, do not work, and neither do absolute paths such as `/static/app.js`: they leave the forward. Non-HTTP protocols need `kubectl port-forward`.
- The link is visible in the address bar, history and any access log in front of k9w; the forwarded page can read it. docs/security.md lists what remains.
- Forwards are state of one process, one more reason for a single replica. A step-up for another action ends the person's forwards, as it ends their shells.
- Rejected: forwarding raw TCP over the WebSocket to a local helper (needs a program on the user's computer); a NodePort or Service created on demand (changes the cluster, no per-user authentication); a cookie scoped to `/_pf/<token>/` (not sent by sandboxed pages, and it would need `allow-same-origin`, which gives the page k9w's origin).
