# Recordings of the app

`raw/*.mp4` are screen recordings of k9w v0.19.0 on a live one-node cluster (k3s): real pods, real logs, a real
crash loop, and a fix that the assistant proposed and that really brought the pod back. Nothing of the UI is drawn.

Made up: the workloads (`hack/shots/demo.yaml`, `overview.yaml`, `more.yaml`), the numbers behind the traffic map
and right-sizing (`prom.mjs`, a stand-in for Prometheus), and the assistant's model (`hack/shots/model.mjs`, scripted;
slowed down so that its answer can be read).

To record again: start a cluster, apply those files, install `hack/shots/chart` as the Helm release `storefront-config`,
start `prom.mjs`, `model.mjs` and

    k9w serve --listen 127.0.0.1:18200 --dev-kubeconfig=$KUBECONFIG --read-only=false --feature-exec --feature-debug \
      --feature-ai --ai-config ai.yaml --rightsizing --traffic-map --metrics-config metrics.yaml --history

then `node r1.mjs tm xray rs`, `node r2.mjs ai back dbg logs`, `node r3.mjs hist helm term`, `node dev.mjs` (the PC and
phone pictures). `al.mjs` needs a second server with accounts and `--alerts`. `build.py` cuts `clips/` from `raw/`.
