# Performance and download sizes

## Release files

The [v0.16.3 release](https://github.com/QuanBlue/k9w/releases/tag/v0.16.3) includes the browser UI in every executable. The download also contains the README and licence. We checked each archive against the release’s `SHA256SUMS` and measured the executable inside.

| Platform | Download (bytes) | Executable (bytes) | Executable (MB) |
|---|---:|---:|---:|
| darwin/amd64 | 25,475,419 | 76,933,328 | 76.9 MB |
| darwin/arm64 | 23,537,236 | 71,845,090 | 71.8 MB |
| linux/amd64 | 25,010,967 | 75,346,080 | 75.3 MB |
| linux/arm64 | 22,519,735 | 69,796,000 | 69.8 MB |
| windows/amd64 | 25,661,994 | 76,867,072 | 76.9 MB |
| windows/arm64 | 22,772,879 | 70,351,872 | 70.4 MB |

- **Container** — Compressed layers for `ghcr.io/quanblue/k9w:0.16.3` total 26.4 MB on Linux/amd64 and 24.1 MB on Linux/arm64. These totals exclude manifests and configuration. A host with cached layers may download less.
- **Web UI** — Initial JavaScript is 146.9 KiB gzipped, within the 150 KiB budget. This includes static imports and excludes lazy chunks. Run `make web size` to reproduce it.
- MB means 1,000,000 bytes. KiB and MiB use powers of 1024.

## Server

We benchmarked a local build of [v0.16.3](https://github.com/QuanBlue/k9w/releases/tag/v0.16.3) on 19 December 2026 (UTC+7) from commit `6dcb99283ccf`. The [raw results](https://github.com/QuanBlue/k9w/blob/master/hack/bench/results/2026-12-19-6dcb99283ccf.json) include machine load and individual scenarios.

One Linux/amd64 WSL2 host ran the API server, etcd, metrics-server, k9w and the clients. It had 12 logical CPUs (Intel Core Ultra 5 225H) and 17.6 GiB of RAM. We used Go 1.27.5, Kubernetes 1.36.1 and KWOK 0.8.0. KWOK simulates nodes and pods. All connections to k9w used loopback without TLS.

Each run started a new server. One or ten viewers shared one identity. Fifty viewers used five accounts. We measured the all-namespaces pod table for 60 seconds per run, with changing metrics and pod creation and deletion. We recorded **0 viewer drops during measurement** and **0 missed probe events** across nine runs. Median idle RSS was **59.9 MiB** before viewers connected. These are single-host measurements. Real workloads, network latency, log streams and terminal sessions can change resource use.

| Pods | Viewers | Median RSS (MiB) | Peak RSS (MiB) | Watch p95 (ms) |
| ---: | ---: | ---: | ---: | ---: |
| 1,000 | 1 | 60.4 | 66.4 | 195.7 |
| 1,000 | 10 | 64.3 | 67.4 | 197.6 |
| 1,000 | 50 | 78.7 | 91.6 | 194.4 |
| 5,000 | 1 | 68.1 | 69.7 | 196 |
| 5,000 | 10 | 65.6 | 74.4 | 198.7 |
| 5,000 | 50 | 118.6 | 137.2 | 196.8 |
| 20,000 | 1 | 98.6 | 110.1 | 208.2 |
| 20,000 | 10 | 106.3 | 121.3 | 195 |
| 20,000 | 50 | 220.4 | 319.9 | 195.6 |

Watch latency measures the time from submitting a pod creation request to receiving its row over WebSocket. The p95 column shows the time within which 95% of observed updates arrived.

## Sizing

At 20,000 pods and 50 viewers across five accounts, peak RSS was 319.9 MiB. A separate [run with GOMEMLIMIT=172MiB](https://github.com/QuanBlue/k9w/blob/master/hack/bench/results/2026-12-19-6dcb99283ccf-large50-gomemlimit172.json) reached 236.6 MiB. The Go limit is a soft target. Both runs were outside a pod and exceeded the chart’s default 192Mi memory limit. For this load, start with 512Mi and measure under your own workload.

## Browser

In a separate headless Chromium 159.0.8154.6 run with 20,000 pods, the first rows appeared 381 ms after navigation. The full table arrived in 5.47 s. The browser rendered 47 rows in the DOM. The server peaked at 114.3 MiB. The browser recorded 0 socket closures and 0 page errors.

| Browser metric | Name order | CPU order |
|---|---:|---:|
| Scrolling frame time, p95 (ms) | 16.8 | 16.8 |
| Slowest scrolling frame (ms) | 33.4 | 33.4 |
| Long tasks in 40 s without input | 0 | 0 |
| Main thread busy in 40 s (ms) | 1833.7 | 4389.1 |
| JS heap after idle (MiB) | 28.2 | 58.3 |

Sorting by CPU took 229 ms. Jumping 100 rows per frame in name order took 33.4 ms per frame at p95.

## Reproduce

Check out the release tag on Linux. Run `BENCH_MAX_LOAD=0 make bench BENCH="small medium large"` on a machine with Go and Node. The script creates and removes a dedicated KWOK cluster named `k9w-bench`. Use a machine without an existing cluster of that name. See the [full benchmark](https://github.com/QuanBlue/k9w/blob/master/docs/benchmark.md) for CPU, API request counts, first rows, full loading times, network traffic and the separate memory test.

[Installation](Installation) · [Development](Development) · [Releases](Releases)
