# 0004 — Serving w9s under a sub path

Status: accepted
Date: 2026-11-28

## Context

The owner wants to reach w9s either on its own host (`w9s.a.com`) or under a path of a
shared admin host (`admin.a.com/w9s`, `admin.a.com/a/w9s`, `admin.a.com/m/w9s`), chosen
at deploy time.

## Decision

1. The base path comes from the path of the external URL. No separate setting, so the
   Origin check, the cookie and the routes cannot disagree.
2. The proxy forwards the full path; w9s does not support prefix stripping. One rule is
   easier to secure and to debug than two.
3. One build serves any base path: assets use relative URLs and the server sets
   `<base href>` in `index.html`.
4. Cookie: `__Host-w9s` at the root, `__Secure-w9s; Path=<base>` under a sub path.

## Consequences (security)

A sub path shares the browser **origin** with every other application on that host.
The same-origin policy, not the cookie path, is the browser's security boundary: script
running in any other app on `admin.a.com` (for example through an XSS bug there) can call
the w9s API with the user's session and read the answers. `HttpOnly`, the cookie path and
the CSRF token do not stop same-origin script. Cookie path scoping keeps two w9s instances
apart, but it is not isolation from hostile neighbours.

So: use a dedicated host (`w9s.a.com`) when w9s has write actions, Secret reveal or shell
enabled, or when the other apps on the shared host are not equally trusted. The chart
documents this, and `docs/security.md` states it.
