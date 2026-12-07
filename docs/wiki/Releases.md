# Releases

> What changed in each version, what a release publishes and how it is cut.

**On this page:** [v0.1.3 (2026-12-07)](#v013-2026-12-07) · [Earlier versions](#earlier-versions) · [What a release publishes](#what-a-release-publishes) · [How a release is cut](#how-a-release-is-cut)

All changes: [CHANGELOG.md](https://github.com/QuanBlue/k9w/blob/master/CHANGELOG.md). Downloads: [GitHub Releases](https://github.com/QuanBlue/k9w/releases).

Versions follow Semantic Versioning. Before 1.0, a minor version may change flags, chart values or the API.

<p align="center">
<img src="images/social-preview.png" alt="k9w: the k9s workflow in your browser" width="800"><br>
<em>k9w, the k9s workflow in your browser.</em>
</p>

## v0.1.3 (2026-12-07)

- `rbac.editorSecrets`: editors may read Secrets, if you allow it.
- `protect.releaseNamespace`: k9w can share a namespace with other software; there it is read-only for everyone but super-admins.
- Statistics show time of use per user.
- Fix: crash loops are detected again on newer Kubernetes versions.
- Menu and hover polish.

<p align="center">
<img src="images/stats-activity.png" alt="Statistics with logins, sessions and time of use per user" width="800"><br>
<em>New in 0.1.3: time of use per user in Admin &gt; Statistics.</em>
</p>

## Earlier versions

> [!IMPORTANT]
> Upgrading from 0.1.0? Read [Upgrading to the install user](https://github.com/QuanBlue/k9w/blob/master/docs/deploy.md#upgrading-to-the-install-user).

<details>
<summary>v0.1.2, v0.1.1 and v0.1.0</summary>

### v0.1.2 (2026-12-07)

- UI preferences follow the account.
- CPU and memory warnings in the header; node rows on the Overview.
- Chart: `ingress.host`/`path` derive the external URL; AI keys can be given in values; `rbac.nodeHealth`.
- Default theme is k9s dark. Kubernetes 1.28 is supported.

### v0.1.1 (2026-12-06)

A large release. Highlights:

- Cluster overview.
- Passkeys, per-cluster k9w cluster admins and `k9w:super-admin`, shared-identity clusters.
- Node drain, rollout undo, set image, CronJob actions, port forwarding.
- Label and fuzzy filters, workload logs, bookmarks.
- Several replicas without a database, audit webhook, encrypted backup and restore with scheduled S3 backups.
- **Behaviour changes:** `helm uninstall` deletes k9w's data; viewer and editor rows migrate without namespaces; k9w impersonates a single install user.

### v0.1.0 (2026-12-01)

The first tagged release: browsing and operating resources with k9s keys, local accounts with TOTP, the admin console, several clusters, the AI assistant, a Helm chart and a Kustomize base.

</details>

## What a release publishes

- A multi-arch image `ghcr.io/quanblue/k9w:<version>`.
- The Helm chart, attached to the release and pushed to `oci://ghcr.io/quanblue/charts/k9w`.
- The `k9w` program for Linux, macOS and Windows (amd64, arm64), with SBOMs and signed checksums (releases after 0.1.0).
- Cosign signatures for them.

## How a release is cut

1. Set `version` and `appVersion` in `deploy/helm/k9w/Chart.yaml`.
2. Run `make kustomize`.
3. Date the version's section in `CHANGELOG.md`.
4. Merge to `master`.
5. Push the tag: `git tag vX.Y.Z && git push origin vX.Y.Z`.

The tag run publishes nothing unless the chart and CHANGELOG match the tag and CI and every e2e mode pass on that commit. For a flaky failure, re-run the failed jobs; a real failure needs a fix and a new tag.

---

<div align="center">

[← Development](Development)

</div>
