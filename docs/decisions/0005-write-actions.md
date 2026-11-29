# 0005 — Write actions (M3)

Status: accepted
Date: 2026-11-28

## Decision

1. Edit, delete, kill, scale and rollout restart are all behind `readOnly=false`; Secret
   reveal behind `secretReveal=true`. Defaults stay read-only.
2. Outside dev mode each write needs a TOTP step-up within 15 minutes; every attempt is
   audited; RBAC decides through impersonation.
3. Edit is server-side apply (field manager `k9w`), conflicts surfaced, force only after
   explicit confirmation.
4. Masked Secret YAML can never be applied (`400 masked_values`); editing a Secret needs
   a reveal first.
5. Delete needs the object name typed to confirm; kill (force, grace 0) likewise.
6. Port-forward stays out of scope.

Contract: `docs/api.md`, appendix D.2.
