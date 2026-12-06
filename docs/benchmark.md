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

Measured on 2026-12-06 on a laptop: Intel Core Ultra 5 225H (12 cores), 17.6 GiB, WSL2 (kernel 6.18). Go 1.27.4, Kubernetes v1.36.1, kwok v0.8.0, Chromium 159 headless.

Everything ran on that one machine: API server, etcd, metrics-server, load driver, k9w and the browser. Other development work ran at the same time (1-minute load average about 4 to 13 during the measurements; each result file records it). Read times and CPU shares as indications, not as limits. There is no network latency and no TLS between k9w and the viewers.

## Results

Build `cbd6755`, with the load driver of `c4bc27a`; raw data in [`hack/bench/results/2026-12-06-c4bc27a237bb.json`](../hack/bench/results/2026-12-06-c4bc27a237bb.json). No viewer was dropped and no watch event was missed in any scenario.

### Server

| Pods | Viewers (users) | Memory idle / steady / peak (MiB) | CPU (% of one core) | API requests to load | API requests/s afterwards |
|---:|---:|---:|---:|---:|---:|
| 1,000 | 1 (1) | 35 / 44 / 46 | 0.6 | 11 | 0.12 |
| 1,000 | 10 (1) | 35 / 45 / 46 | 0.9 | 11 | 0.12 |
| 1,000 | 50 (5) | 36 / 63 / 71 | 2.1 | 60 | 0.38 |
| 5,000 | 1 (1) | 36 / 59 / 59 | 1.4 | 50 | 0.12 |
| 5,000 | 10 (1) | 36 / 52 / 70 | 1.9 | 51 | 0.12 |
| 5,000 | 50 (5) | 37 / 122 / 158 | 5.9 | 260 | 0.38 |
| 20,000 | 1 (1) | 38 / 108 / 116 | 5.3 | 200 | 0.17 |
| 20,000 | 10 (1) | 38 / 95 / 176 | 6.1 | 201 | 0.17 |
| 20,000 | 50 (5) | 39 / 242 / 398 | 20.5 | 1,010 | 0.43 |

The API server load grows with users, not with viewers. After the first list, one watch per user stays open and the metrics are polled every 15 s.

### Viewers

| Pods | Viewers | First rows, cold (ms) | Full table, cold (s) | Full table, warm p50 / p95 (s) | Watch latency p50 / p95 (ms) | KiB/s per viewer |
|---:|---:|---:|---:|---:|---:|---:|
| 1,000 | 1 | 25 | 0.22 | | 118 / 197 | 16 |
| 1,000 | 10 | 22 | 0.20 | 0.01 / 0.01 | 135 / 196 | 16 |
| 1,000 | 50 | 32 | 0.33 | 0.02 / 0.03 | 135 / 200 | 16 |
| 5,000 | 1 | 31 | 1.2 | | 115 / 196 | 78 |
| 5,000 | 10 | 21 | 1.1 | 0.04 / 0.04 | 142 / 206 | 78 |
| 5,000 | 50 | 50 | 1.7 | 0.12 / 0.24 | 107 / 205 | 78 |
| 20,000 | 1 | 30 | 5.8 | | 119 / 198 | 314 |
| 20,000 | 10 | 27 | 5.4 | 0.25 / 0.25 | 89 / 199 | 313 |
| 20,000 | 50 | 40 | 7.7 | 0.60 / 0.94 | 130 / 221 | 312 |

Watch latency includes the 200 ms tick that coalesces events, so about 200 ms at p95 is by design.

### Browser, 20,000 pods

The first rows appeared 0.24 s after navigation and the table was complete after 5.9 s. About 47 rows are in the DOM at any time. No socket was closed during the run.

| | Name order | Sorted by CPU |
|---|---:|---:|
| Frame time scrolling 3 rows per frame, p50 / p95 / max (ms) | 17 / 17 / 50 | 17 / 17 / 50 |
| Frame time jumping 100 rows per frame, p50 / p95 / max (ms) | 17 / 33 / 67 | not measured |
| Long tasks in 40 s without input (count) | 0 | 0 |
| Main thread busy in those 40 s | 1.5 s | 3.3 s |
| Click on the column header to the sorted table | | 142 ms |
| JavaScript heap | 24 MiB | 36 MiB |

Sorting by CPU did not stutter in this run. The run of 2026-12-01, on the same machine with a load average up to 21, did (frames of 67 ms at p95), so a busy computer may still see it.

## Found and fixed

On 2026-12-01 the first run, at build `3d098ae` ([raw data](../hack/bench/results/2026-12-01-3d098aec51d7.json)), showed that **at 20,000 pods every viewer of the all-namespaces pods table was disconnected at each metrics poll**, every 15 s, and then loaded the whole table again.

- Cause: the server sent the changes of a tick as one `diff` frame. A poll changes nearly every row, about 235 bytes per row here, and above roughly 18,000 rows that frame is larger than the 4 MiB send queue of a connection. The server logged `dropping slow websocket client` (244 times with 50 viewers).
- Fix: a large change is split into frames of at most 500 rows and sent as the connection has room ([architecture.md](architecture.md#logs-and-exec-streaming)).

The two runs had different background load, which moves the times and CPU shares; the disconnects do not depend on it.

| 20,000 pods | Before (`3d098ae`) | After (`b287b45`, 2026-12-01) |
|---|---:|---:|
| Sockets dropped in 60 s, 1 / 10 / 50 viewers | 4 / 40 / 200 | 0 / 0 / 0 |
| Watch events never received, 1 / 10 / 50 viewers | 1 / 10 / 80 | 0 / 0 / 0 |
| Server peak memory, 50 viewers | 439 MiB | 348 MiB |
| Server CPU, 50 viewers | 41% | 22% |
| Browser: time to the full table | 12.9 s | 6.0 s |
| Browser: sockets closed during the run | 7 | 0 |

With updates now arriving, the browser applied them row by row: with 20,000 rows sorted by CPU, one frame of 500 updates took 59 ms (median, measured in Node with Vitest, not in a browser). It now places the rows of a frame in one pass and takes 11 ms.

## Known limits

- **Memory grows with users, not viewers.** Each user who opens all 20,000 pods has a cached table of their own. Five such users peaked at 398 MiB, above the chart's 192Mi limit. A second run of that scenario with `BENCH_GOMEMLIMIT=172MiB`, the soft limit k9w sets itself under 192Mi ([raw data](../hack/bench/results/2026-12-06-c4bc27a237bb-large50-gomemlimit172.json)), still peaked at 252 MiB, with 35% of a core instead of 21% and a p95 watch latency of 0.2 s. The default limit is too low for this (not tried in a pod); [raise it](deploy.md#memory).
- **Ten users at most** can have the all-namespaces pods of 20,000 pods open at once: the caches are limited to 100,000 rows per user and 200,000 per process (250,000 up to v0.1). The next one gets `too_many_watches`.
- **Bandwidth.** A metrics poll sends whole rows again: about 310 KiB/s per viewer at 20,000 pods (about 2.6 Mbit/s), without compression. A viewer on a slower link falls further behind with each poll, and after a few its table ends with a `client_too_slow` error that asks to narrow the view.
- **First load.** Listing 20,000 pods takes 5 to 8 s (200 pages of 100 full objects). The first rows show at once.
- **Sorting by CPU or memory** costs about twice the main-thread time of name order at this size (table above), and stuttered on a busier machine.
- **Not measured:** real clusters and kubelets, network latency, TLS, other resource types at this size, several large views in one tab, and windows longer than a minute.
