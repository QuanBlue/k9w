# Compatibility

What an upgrade within 1.x may and may not change. k9w follows [Semantic Versioning](https://semver.org/): 1.2 to
1.3 adds things, 1.2.3 to 1.2.4 fixes things, and only 2.0 may break what is listed as stable.

## Stable in 1.x

| What | Promise |
|---|---|
| Helm values | A value keeps its name, type and meaning. `helm upgrade --reuse-values` from any 1.x works |
| Flags and `K9W_*` variables | The same |
| Stored state (accounts, settings, clusters, conversations, statistics) | A newer 1.x reads what an older 1.x wrote. Going back to an older version is not promised: take a [backup](security.md#backups) first |
| Backup files | A backup made by any 1.x can be restored by a newer 1.x |
| Audit log | Field names, action names and outcomes stay. New ones may be added, and so may new facts in `detail`, in any order: match a fact, not its position |
| The Alertmanager endpoints ([deploy.md](deploy.md)) | They follow the API v2 of Prometheus Alertmanager |
| Page addresses (`/ns/<namespace>/...`) | Links and bookmarks keep working |

Something deprecated keeps working until 2.0 and is named in the [changelog](../CHANGELOG.md). Deprecated today:
`persistence.*`, `maxShellsPerUser`, `ai.metrics.prometheus`, `networkPolicy.prometheus`, `alerts.mattermost.*`,
`networkPolicy.mattermost.*` and the older Telegram token keys.

## Not stable

- **The HTTP and WebSocket API of the page** ([api.md](api.md)). It serves the web page of the same version, and a
  minor version may change it.
- Default values that make k9w safer. The changelog says so under "Changed".
- Texts, the layout of pages, colours, and the wording of the assistant and of chat messages.

A security fix may break a promise above when there is no other way. The changelog then says what to do.

## Kubernetes versions

1.28 or later. Releases are tested end to end on kind with 1.28, 1.34 and 1.37; the versions in between are expected to work.
