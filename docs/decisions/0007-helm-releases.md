# 0007 — Helm releases

Status: accepted
Date: 2026-11-28

## Context

k9s has a Helm view (`:helm`): the releases of the cluster, their history, manifest, notes and values, with rollback and uninstall. w9s should have the same, behind the same gates as the other writes (ADR 0005). Helm stores every revision of a release as a Secret `sh.helm.release.v1.<name>.v<rev>` (type `helm.sh/release.v1`, labels `name`, `owner=helm`, `status`, `version`); `data.release` is base64 of base64 of gzip of the release as JSON. The helm CLI reads and writes the same Secrets, so the result of a w9s action has to look right to `helm history` and `helm list`.

Two ways to do it:

- **A.** Link the Helm SDK (`helm.sh/helm/v4`, v4.3.2) and call its action package.
- **B.** Native: read the Secrets with the existing client-go REST client, and implement rollback and uninstall on top of unstructured JSON and impersonated requests.

The budget (docs/architecture.md): image under 25 MiB, resident memory under 40 MB.

## Measurements

Built from the same tree, once with a thin Helm SDK adapter (A) and once without it (B's read side only; the B write side adds a few hundred lines of Go and no dependency). Linux amd64, `CGO_ENABLED=0 -trimpath -ldflags "-s -w"`.

| | Without the SDK | With the SDK (A) | Difference |
|---|---|---|---|
| Binary | 17.4 MB | 40.3 MB | +22.9 MB (2.3 times) |
| Idle RSS after start | about 14 MB | about 35 MB | +21 MB |
| Image (`docker image inspect`, scratch base) | 7.3 MiB | 14.1 MiB | +6.8 MiB |
| Dependencies | client-go and friends | adds the Helm module tree (chart, template engine, registry client and their dependencies) | large |

The image would still fit its limit (14.1 of 25 MiB). The memory budget does not: 35 MB at idle leaves 5 MB before the first list, watch or decode. The extra memory is already there at idle, so it is paid by every deployment, whether or not anyone opens the Helm view.

## Decision

**Option B, native.** The SDK stays out. w9s keeps its single dependency on client-go's REST and clientcmd packages, its unstructured JSON handling and its per-user impersonation (every request carries the user's identity, so RBAC decides; the SDK would need a config built around the impersonated client for each request).

Read side (`internal/kube/helm.go`):

- The list is a virtual resource `helm.w9s.io/v1/helm`, added to discovery and served through the existing WebSocket hub: a metadata-only list of release Secrets (labels `owner=helm`), then one GET per release for its latest revision. The watch is a stateless resync over a watch on the same Secrets.
- The release payload is decoded on the server. Neither Secret data nor values are sent to the client by the list, history, manifest and notes endpoints.

Write side (`internal/kube/helm_write.go`), in the order Helm does it:

- **Rollback.** Writes revision N+1 as a copy of the target (status `pending-rollback`, description `Rollback to <rev>`); applies the target manifest (JSON merge patch per resource, created when missing, nulls for fields the current manifest has and the target lacks); deletes resources only the current manifest has; marks N+1 `deployed` and the previously deployed revision `superseded`. Fields of the release JSON that w9s does not know are preserved.
- **Uninstall.** Marks the latest revision `uninstalling`; deletes the resources of its manifest in Helm's uninstall order, except those annotated `helm.sh/resource-policy: keep`; then deletes every revision Secret. If a delete fails, the revision is marked `failed` and the history stays, so the release can be retried.

A busy release (`pending-install`, `pending-upgrade`, `pending-rollback`, `uninstalling`) is refused with 409.

## What w9s does not do, compared with the helm CLI

- No install, upgrade or template; no `--wait`, `--timeout`, `--force`, `--dry-run`, `--no-hooks`, `--keep-history`, `--cascade`.
- **Hooks are not run** on rollback or uninstall (pre-/post-rollback, pre-/post-delete). Hook resources are not touched.
- Rollback uses a merge patch of the target manifest, not Helm's three-way strategic merge. Fields added by other controllers or by hand are kept; lists in a patch are replaced as a whole. CRDs are treated as ordinary resources.
- Nothing waits for readiness: a rollback is done when the API accepted the objects.
- No history pruning (`--history-max`) after a rollback.
- Values are those stored in the release (the `all` view merges the chart defaults with the user values, without evaluating templates). No diff between revisions.
- Only the Secrets storage driver is read (the Helm default). ConfigMap and SQL drivers, and OCI or repository access, are not supported.

## Interoperability

Checked in the e2e suite (`hack/e2e/dev-helm.spec.mjs`, `local-write.spec.mjs`) against a kind cluster and the helm CLI: after a w9s rollback `helm history` shows the new revision `deployed` with description `Rollback to <rev>` and the former one `superseded`, `helm list` shows the new revision, the cluster objects match the target, and a later `helm upgrade` continues at the next revision. After a w9s uninstall `helm list` and `helm history` no longer know the release, its objects and Secrets are gone, and the same name can be installed again.

## Security

Values can hold passwords, so they are treated like Secrets: `--feature-secret-reveal`, step-up outside dev mode, a key press for each view, `Cache-Control: no-store`, an audit line `helm_values`, never logged. Manifests show Secret objects masked. See docs/security.md. The Helm chart's ClusterRole does not change: w9s impersonates, and RBAC of the user decides. Users need `list`, `get` (and `watch` for live updates) on Secrets in the namespaces whose releases they want to see.

Contract: `docs/api.md`, appendix E. Keys: `docs/keybindings.md`.
