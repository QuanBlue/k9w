# Large-cluster benchmark

How k9w behaves with 1,000 to 20,000 pods and 1 to 50 viewers of the all-namespaces pods table.

## Rerun it

```sh
make bench                              # small and medium
make bench BENCH="small medium large"   # about an hour
```

Linux, Go and (for the browser run) Node are needed. The script installs `kwok` and `kwokctl` v0.8.0 with `go install` if they are missing, creates a kwok cluster named `k9w-bench` with a kubeconfig of its own (your kubeconfig is not touched), runs `bin/k9w` on `127.0.0.1:9106`, writes `hack/bench/results/<date>-<commit>.json` and deletes the cluster. The first run also downloads the Kubernetes binaries.

| Variable | Default | Meaning |
|---|---|---|
| `BENCH_PORT` | `9106` | Port k9w listens on |
| `BENCH_VIEWERS` | `1,10,50` | Numbers of viewers |
| `BENCH_DURATION` | `60s` | Measuring window of each scenario |
| `BENCH_BROWSER` | `large` | Presets that also get a browser run (`""` for none) |
| `BENCH_MAX_LOAD` | half the cores | Wait up to 10 min before each measurement for a lower load average (`0`: do not wait) |
| `BENCH_OUT`, `BENCH_BIN` | | Result file, k9w binary |
| `BENCH_KEEP=1` | | Keep the cluster afterwards |
| `BENCH_GOMEMLIMIT` | | `GOMEMLIMIT` of the k9w process (the cluster's programs get none) |

## Method

**Cluster.** kwok runs a real `kube-apiserver` and `etcd` with fake nodes and pods (no containers). metrics-server reports a random CPU (1 to 201m) and memory (16 to 216 MiB) for every container, so nearly every pod row changes at each metrics poll, as on a busy cluster. A pod object is about 8.4 KB: two containers with environment, resources, a probe and volumes.

| Preset | Nodes | Pods | Namespaces | Churn (pods created per second, and as many deleted) |
|---|---:|---:|---:|---:|
| small | 10 | 1,000 | 5 | 2 |
| medium | 50 | 5,000 | 20 | 5 |
| large | 200 | 20,000 | 50 | 20 |

**Viewers.** A viewer is one WebSocket with one subscription to the pods of all namespaces, like one browser tab on that view ([api.md](api.md)). It reconnects when dropped. It does not render anything.

- 1 and 10 viewers: dev mode, one identity, so one watch and one cached table.
- 50 viewers: local mode with 5 `k9w:viewer` accounts of 10 sockets each (a user may open 16). Each user has a watch and a cached table of its own, so this costs about 5 times the watches of one team account.

**Measurements.** For each scenario k9w is started anew.

| Measure | How |
|---|---|
| Memory | `VmRSS` of the k9w process: idle (nobody connected), median over the window, and peak (`VmHWM`) from the first subscription on, password hashing of the logins excluded |
| CPU | Process CPU time over the window; 100% is one core |
| First rows, full table | From the `sub` message to the first and to the last `rows` frame. "Cold": the first viewer of a user, which waits for the list. "Warm": the others, served from the cache at once |
| Watch latency | A pod is created every 2 s; time from sending the create request to each viewer receiving its row |
| Bytes | WebSocket payload per viewer, without compression |
| Dropped viewers | Sockets the server closed during the window |
| API requests | `apiserver` audit log, requests with the user agent `k9w/…`, a watch counted once |
| Browser | One headless Chromium tab (1600x900) with Playwright: time to load, frame times while scrolling 3 rows per frame and while jumping through the table, and main-thread long tasks during 40 s without input, in name order and sorted by CPU |

## Machine

Measured on 2026-12-01 on a laptop: Intel Core Ultra 5 225H (12 cores), 17.6 GiB, WSL2 (kernel 6.18). Go 1.27.4, Kubernetes v1.36.1, kwok v0.8.0, Chromium 159 headless.

Everything ran on that one machine: API server, etcd, metrics-server, load driver, k9w and the browser. Other development work ran at the same time (1-minute load average 4 to 21 during the measurements; each result file records it). Read times and CPU shares as indications, not as limits. There is no network latency and no TLS between k9w and the viewers.

## Results

Build `b287b45`, raw data in [`hack/bench/results/2026-12-01-b287b452274b.json`](../hack/bench/results/2026-12-01-b287b452274b.json). No viewer was dropped and no watch event was missed in any scenario.

### Server

| Pods | Viewers (users) | Memory idle / steady / peak (MiB) | CPU (% of one core) | API requests to load | API requests/s afterwards |
|---:|---:|---:|---:|---:|---:|
| 1,000 | 1 (1) | 31 / 37 / 43 | 0.7 | 10 | 0.12 |
| 1,000 | 10 (1) | 30 / 36 / 41 | 0.9 | 11 | 0.12 |
| 1,000 | 50 (5) | 31 / 52 / 64 | 2.4 | 60 | 0.38 |
| 5,000 | 1 (1) | 31 / 49 / 55 | 1.8 | 50 | 0.12 |
| 5,000 | 10 (1) | 31 / 44 / 54 | 2.6 | 51 | 0.12 |
| 5,000 | 50 (5) | 32 / 101 / 135 | 6.9 | 260 | 0.38 |
| 20,000 | 1 (1) | 33 / 104 / 111 | 8.2 | 200 | 0.17 |
| 20,000 | 10 (1) | 32 / 86 / 117 | 6.5 | 201 | 0.17 |
| 20,000 | 50 (5) | 33 / 241 / 348 | 21.9 | 1,010 | 0.43 |

The API server load grows with users, not with viewers. After the first list, one watch per user stays open and the metrics are polled every 15 s. No re-list happened during a window.

### Viewers

| Pods | Viewers | First rows, cold (ms) | Full table, cold (s) | Full table, warm p50 / p95 (s) | Watch latency p50 / p95 (ms) | KiB/s per viewer |
|---:|---:|---:|---:|---:|---:|---:|
| 1,000 | 1 | 27 | 0.24 | | 119 / 195 | 16 |
| 1,000 | 10 | 27 | 0.21 | 0.01 / 0.01 | 114 / 194 | 16 |
| 1,000 | 50 | 35 | 0.49 | 0.02 / 0.03 | 113 / 203 | 16 |
| 5,000 | 1 | 38 | 1.6 | | 123 / 194 | 78 |
| 5,000 | 10 | 25 | 1.3 | 0.03 / 0.04 | 109 / 209 | 78 |
| 5,000 | 50 | 30 | 2.2 | 0.17 / 0.23 | 81 / 203 | 78 |
| 20,000 | 1 | 31 | 6.0 | | 128 / 233 | 311 |
| 20,000 | 10 | 52 | 9.4 | 0.39 / 0.44 | 88 / 237 | 311 |
| 20,000 | 50 | 67 | 9.6 | 0.41 / 0.71 | 134 / 206 | 312 |

Watch latency includes the 200 ms tick that coalesces events, so about 200 ms at p95 is by design.

### Browser, 20,000 pods

The first rows appeared 0.29 s after navigation and the table was complete after 6.0 s. About 47 rows are in the DOM at any time. No socket was closed during the run.

| | Name order | Sorted by CPU |
|---|---:|---:|
| Frame time scrolling 3 rows per frame, p50 / p95 / max (ms) | 17 / 17 / 67 | 17 / 67 / 117 |
| Frame time jumping 100 rows per frame, p50 / p95 / max (ms) | 17 / 50 / 100 | not measured |
| Long tasks in 40 s without input (count, longest) | 0 | 4, 118 ms |
| Main thread busy in those 40 s | 1.7 s | 5.9 s |
| Click on the column header to the sorted table | | 273 ms |
| JavaScript heap | 31 MiB | 41 MiB |

Sorted by a column that changes, a table of this size stutters while a metrics poll arrives. In name order it does not. The load average rose to 21 during this run.

## Found and fixed

The first run, at build `3d098ae` ([raw data](../hack/bench/results/2026-12-01-3d098aec51d7.json)), showed that **at 20,000 pods every viewer of the all-namespaces pods table was disconnected at each metrics poll**, every 15 s, and then loaded the whole table again.

- Cause: the server sent the changes of a tick as one `diff` frame. A poll changes nearly every row, about 235 bytes per row here, and above roughly 18,000 rows that frame is larger than the 4 MiB send queue of a connection. The server logged `dropping slow websocket client` (244 times with 50 viewers).
- Fix: a large change is split into frames of at most 500 rows and sent as the connection has room ([architecture.md](architecture.md#logs-and-exec-streaming)).

The two runs had different background load, which moves the times and CPU shares; the disconnects do not depend on it.

| 20,000 pods | Before | After |
|---|---:|---:|
| Sockets dropped in 60 s, 1 / 10 / 50 viewers | 4 / 40 / 200 | 0 / 0 / 0 |
| Watch events never received, 1 / 10 / 50 viewers | 1 / 10 / 80 | 0 / 0 / 0 |
| Server peak memory, 50 viewers | 439 MiB | 348 MiB |
| Server CPU, 50 viewers | 41% | 22% |
| Browser: time to the full table | 12.9 s | 6.0 s |
| Browser: sockets closed during the run | 7 | 0 |

With updates now arriving, the browser applied them row by row: with 20,000 rows sorted by CPU, one frame of 500 updates took 59 ms (median, measured in Node with Vitest, not in a browser). It now places the rows of a frame in one pass and takes 11 ms.

## Known limits

- **Memory grows with users, not viewers.** Each user who opens all 20,000 pods has a cached table of their own. Five such users peaked at 348 MiB, above the chart's 192Mi limit. A second run of that scenario with `BENCH_GOMEMLIMIT=172MiB`, the soft limit k9w sets itself under 192Mi ([raw data](../hack/bench/results/2026-12-01-a480a6fd9590-large50-gomemlimit172.json)), still peaked at 238 MiB, with 40% of a core instead of 22% and a p95 watch latency of 0.5 s. The default limit is too low for this (not tried in a pod); [raise it](deploy.md#memory).
- **Ten users at most** can have the all-namespaces pods of 20,000 pods open at once: the caches are limited to 100,000 rows per user and 200,000 per process (250,000 up to v0.1; the runs on this page were made with that limit). The next one gets `too_many_watches`.
- **Bandwidth.** A metrics poll sends whole rows again: about 310 KiB/s per viewer at 20,000 pods (about 2.6 Mbit/s), without compression. A viewer on a slower link falls further behind with each poll, and after a few its table ends with a `client_too_slow` error that asks to narrow the view.
- **First load.** Listing 20,000 pods takes 6 to 10 s (200 pages of 100 full objects). The first rows show at once.
- **Sorting by CPU or memory** stutters at this size (table above).
- **Not measured:** real clusters and kubelets, network latency, TLS, other resource types at this size, several large views in one tab, and windows longer than a minute.
