# Large-cluster benchmark

How k9w behaves with 1,000 to 20,000 pods and 1 to 50 viewers of the all-namespaces pods table.

## Rerun it

```sh
make bench                              # small and medium
BENCH_MAX_LOAD=0 make bench BENCH="small medium large"   # settings used for v0.16.3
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

## Results for v0.16.3

We benchmarked a local build of [v0.16.3](https://github.com/QuanBlue/k9w/releases/tag/v0.16.3) on 19 December 2026 (UTC+7) from commit `6dcb99283ccf`. The [raw results](https://github.com/QuanBlue/k9w/blob/master/hack/bench/results/2026-12-19-6dcb99283ccf.json) include machine load and individual scenarios.

One Linux/amd64 WSL2 host ran the API server, etcd, metrics-server, k9w and the clients. It had 12 logical CPUs (Intel Core Ultra 5 225H) and 17.6 GiB of RAM. We used Go 1.27.5, Kubernetes 1.36.1 and KWOK 0.8.0. KWOK simulates nodes and pods. All connections to k9w used loopback without TLS.

Each run started a new server. One or ten viewers shared one identity. Fifty viewers used five accounts. We measured the all-namespaces pod table for 60 seconds per run, with changing metrics and pod creation and deletion. We recorded **0 viewer drops during measurement** and **0 missed probe events** across nine runs. Median idle RSS was **59.9 MiB** before viewers connected. These are single-host measurements. Real workloads, network latency, log streams and terminal sessions can change resource use.

### Server

| Pods | Viewers (users) | RSS idle / steady / peak (MiB) | CPU (% of one core) | API requests at load | API requests/s steady |
| ---: | ---: | ---: | ---: | ---: | ---: |
| 1,000 | 1 (1) | 60.4 / 60.4 / 66.4 | 1 | 10 | 0.62 |
| 1,000 | 10 (1) | 59.7 / 64.3 / 67.4 | 1.1 | 11 | 0.62 |
| 1,000 | 50 (5) | 62.3 / 78.7 / 91.6 | 2.3 | 60 | 0.88 |
| 5,000 | 1 (1) | 59.6 / 68.1 / 69.7 | 2.4 | 50 | 0.62 |
| 5,000 | 10 (1) | 62.9 / 65.6 / 74.4 | 2.3 | 51 | 0.62 |
| 5,000 | 50 (5) | 59.9 / 118.6 / 137.2 | 6.5 | 260 | 0.88 |
| 20,000 | 1 (1) | 59.1 / 98.6 / 110.1 | 5.9 | 201 | 0.67 |
| 20,000 | 10 (1) | 60.5 / 106.3 / 121.3 | 6 | 201 | 0.67 |
| 20,000 | 50 (5) | 59.8 / 220.4 / 319.9 | 19.4 | 1010 | 0.93 |

Steady RSS is the median during the window. Peak RSS excludes the password hashing step. The API counter includes background cluster checks as well as requests for the pod table.

At 20,000 pods and 50 viewers across five accounts, peak RSS was 319.9 MiB. A separate [run with GOMEMLIMIT=172MiB](https://github.com/QuanBlue/k9w/blob/master/hack/bench/results/2026-12-19-6dcb99283ccf-large50-gomemlimit172.json) reached 236.6 MiB. The Go limit is a soft target. Both runs were outside a pod and exceeded the chart’s default 192Mi memory limit. For this load, start with 512Mi and measure under your own workload.

Repeat that additional run with `BENCH_GOMEMLIMIT=172MiB BENCH_VIEWERS=50 BENCH_BROWSER="" BENCH_MAX_LOAD=0 BENCH_OUT=/tmp/k9w-limited.json make bench BENCH=large`.

### Viewers

| Pods | Viewers | Cold first rows (ms) | Cold full table (ms) | Warm full p50 / p95 (ms) | Watch p50 / p95 (ms) | KiB/s per viewer |
| ---: | ---: | ---: | ---: | ---: | ---: | ---: |
| 1,000 | 1 | 21.3 | 208.1 | — | 115.6 / 195.7 | 16.9 |
| 1,000 | 10 | 20.2 | 178 | 6.5 / 7.1 | 102.8 / 197.6 | 17.3 |
| 1,000 | 50 | 28.6 | 281 | 19 / 27.2 | 101.5 / 194.4 | 17.0 |
| 5,000 | 1 | 19.7 | 1075.6 | — | 112.4 / 196 | 82.3 |
| 5,000 | 10 | 24.7 | 1097.1 | 24.1 / 24.8 | 93.9 / 198.7 | 82.6 |
| 5,000 | 50 | 71.2 | 3019.2 | 194.9 / 235.3 | 101.7 / 196.8 | 82.8 |
| 20,000 | 1 | 27.7 | 6156.9 | — | 129.6 / 208.2 | 329.3 |
| 20,000 | 10 | 73.9 | 5022.5 | 102.5 / 105.6 | 82.5 / 195 | 330.8 |
| 20,000 | 50 | 33.4 | 6965.4 | 671.7 / 915.7 | 96.7 / 195.6 | 330.6 |

Cold timings are medians across the first viewers of each identity. A warm viewer shares a cached table. Watch latency includes the create request and the delay until the viewer receives its row.

### Browser

In a separate headless Chromium 159.0.8154.6 run with 20,000 pods, the first rows appeared 381 ms after navigation. The full table arrived in 5.47 s. The browser rendered 47 rows in the DOM. The server peaked at 114.3 MiB. The browser recorded 0 socket closures and 0 page errors.

| Browser metric | Name order | CPU order |
|---|---:|---:|
| Scrolling frame time, p95 (ms) | 16.8 | 16.8 |
| Slowest scrolling frame (ms) | 33.4 | 33.4 |
| Long tasks in 40 s without input | 0 | 0 |
| Main thread busy in 40 s (ms) | 1833.7 | 4389.1 |
| JS heap after idle (MiB) | 28.2 | 58.3 |

Sorting by CPU took 229 ms. Jumping 100 rows per frame in name order took 33.4 ms per frame at p95.

The [previous benchmark](https://github.com/QuanBlue/k9w/blob/6dcb99283ccf/docs/benchmark.md) documents the December 6 build and its memory-limited run.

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

## Limits observed in the December 6 benchmark

The figures below describe the earlier build `fa5093a`. See the current tables above for sizing.

- **Memory grows with users, not viewers.** Each user who opens all 20,000 pods has a cached table of their own. Five such users peaked at 276 MiB, above the chart's 192Mi limit. A second run of that scenario with `BENCH_GOMEMLIMIT=172MiB`, the soft limit k9w sets itself under 192Mi ([raw data](../hack/bench/results/2026-12-06-fa5093a616a3-large50-gomemlimit172.json)), still peaked at 196 MiB, a few MiB above 192Mi, with 21% of a core (19% without the limit) and a p95 watch latency of 0.2 s. The default limit is too low for this, or too close to it (not tried in a pod); [raise it](deploy.md#memory).
- **Ten users at most** can have the all-namespaces pods of 20,000 pods open at once: the caches are limited to 100,000 rows per user and 200,000 per process (250,000 up to v0.1). The next one gets `too_many_watches`.
- **Bandwidth.** A metrics poll sends whole rows again: about 310 KiB/s per viewer at 20,000 pods (about 2.6 Mbit/s), without compression. A viewer on a slower link falls further behind with each poll, and after a few its table ends with a `client_too_slow` error that asks to narrow the view.
- **First load.** Listing 20,000 pods takes 7 to 14 s here (200 pages of 100 full objects; 7 s with one viewer, more on the busy machine of this run). The first rows show at once.
- **Sorting by CPU or memory** costs about twice the main-thread time of name order at this size (table above), and stuttered on a busier machine.
- **Not measured:** real clusters and kubelets, network latency, TLS, other resource types at this size, several large views in one tab, and windows longer than a minute.
