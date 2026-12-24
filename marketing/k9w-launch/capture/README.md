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

then `node hi.mjs rs xray helm ov tm dbg ai`, `node dev.mjs` (the PC and
phone pictures). `build.py` cuts `clips/` from `raw/`.

`telegram.json` is the log of `tg.mjs`, a stand-in for the Telegram Bot API: the alert, the edits while the assistant
works and its answer are k9w's own text and buttons. The film draws the chat around them. Changed there: the address
(k9w.example.com), the cluster prefix, and the restart count of the alert, which came from an older pod than the answer.
(k9w has no switch for the Bot API address: the recording used a local build with one line changed.) `aim.mjs` and
`backm.mjs` record the approval and the recovery at phone size.

`telegram-ask.json` is the same bot answering a typed `/ask` in the group (`say.mjs` sends it through `tg.mjs`).

`hi.mjs` takes only the part of the page that the film shows, at 3 to 8 pixels per CSS pixel, so that it stays sharp
when it fills the frame. What does not move is a still in `assets/ui/`.
