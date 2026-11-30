#!/usr/bin/env node
// A scripted stand-in for an OpenAI-compatible model server, only for the screenshot of the
// assistant (hack/capture-shots.sh). It is SCRIPTED, not a model: it asks k9w for the reads an
// investigation of the crash-looping demo pod needs, builds its answer from what those tools
// really returned from the cluster, and ends with one proposal. It fails (an error in the chat)
// when a result does not hold what the answer would claim. Listens on 127.0.0.1 only.
//
// Env: SHOTS_MODEL_PORT (18240), SHOTS_MODEL_LOG (optional: every request, one JSON per line).
import { appendFileSync } from "node:fs";
import http from "node:http";

const PORT = Number(process.env.SHOTS_MODEL_PORT ?? 18240);
const LOG = process.env.SHOTS_MODEL_LOG;
const sleep = (ms) => new Promise((r) => setTimeout(r, ms));
const call = (name, args) => ({ name, args });

const NS = "shop";
const CM = "payments-sync-config";

const textOf = (m) => (typeof m.content === "string" ? m.content : Array.isArray(m.content) ? m.content.map((p) => p.text ?? "").join("") : "");

function need(value, what) {
  if (!value) throw new Error(`a tool result does not show ${what}`);
  return value;
}

/** The YAML of the object inside a get_yaml result (without any wrapper lines around it). */
function yamlOf(result) {
  const from = result.indexOf("apiVersion:");
  need(from >= 0, "the object");
  const lines = result.slice(from).split("\n");
  const end = lines.findIndex((l, i) => i > 0 && l !== "" && !/^(\s|[A-Za-z]+:)/.test(l));
  return (end < 0 ? lines : lines.slice(0, end)).join("\n").trimEnd() + "\n";
}

function step(n, results) {
  switch (n) {
    case 0:
      return {
        calls: [call("list", { gvr: "v1/pods", namespace: NS, label_selector: "app=payments-sync", field_selector: "" })],
      };
    case 1: {
      const pod = need(/payments-sync-[a-z0-9]+-[a-z0-9]{5}/.exec(results[0])?.[0], "the pod name");
      return {
        calls: [
          call("describe", { gvr: "v1/pods", namespace: NS, name: pod }),
          call("logs", { namespace: NS, pod, container: "sync", previous: true, tail_lines: 20, since_seconds: 0 }),
        ],
      };
    }
    case 2:
      need(/bad address 'ledger-api:8080'/.test(results[2]), "the failed lookup of ledger-api in the log");
      return {
        text: "`ledger-api` does not resolve. Checking its source and the Services.",
        calls: [
          call("get_yaml", { gvr: "v1/configmaps", namespace: NS, name: CM }),
          call("list", { gvr: "v1/services", namespace: NS, label_selector: "", field_selector: "" }),
        ],
      };
    case 3: {
      const [, describe, , cm, services] = results;
      const restarts = need(/Restart Count:\s*(\d+)/.exec(describe)?.[1], "the restart count");
      const exit = need(/Exit Code:\s*(\d+)/.exec(describe)?.[1], "the exit code");
      need(/LEDGER_URL:\s*"?http:\/\/ledger-api:8080/.test(cm), "LEDGER_URL");
      need(/\bledger\b[^\n]*8080/.test(services), "the ledger Service on port 8080");
      need(!/\bledger-api\b/.test(services), "that there is no ledger-api Service");
      const fixed = yamlOf(cm).replace("http://ledger-api:8080", "http://ledger:8080");
      return {
        text:
          `Cause: \`payments-sync\` is configured with a host name that has no Service.\n\n` +
          `- The container exited with code ${exit}; restart count ${restarts}.\n` +
          `- Previous log: \`wget: bad address 'ledger-api:8080'\`.\n` +
          `- ConfigMap \`${CM}\` sets \`LEDGER_URL: http://ledger-api:8080\`.\n` +
          `- \`shop\` has no \`ledger-api\` Service. It has \`ledger\` on port 8080.\n\n` +
          `The proposal below changes that one value. The pod reads it at start, so restart the deployment afterwards.`,
        calls: [
          call("propose_action", {
            kind: "apply",
            gvr: "v1/configmaps",
            namespace: NS,
            name: CM,
            replicas: 0,
            yaml: fixed,
            revision: 0,
            reason: "LEDGER_URL points to ledger-api, which does not exist; the Service is named ledger.",
            risk: "If ledger is not the intended service, the sync would talk to the wrong backend.",
            undo: "Set LEDGER_URL back to http://ledger-api:8080.",
          }),
        ],
      };
    }
    default:
      return { text: "Understood. Tell me if you want me to look further." };
  }
}

const pieces = (s, size = 16) => s.match(new RegExp(`[\\s\\S]{1,${size}}`, "g")) ?? [];
const json = (res, status, body) => {
  res.writeHead(status, { "content-type": "application/json" });
  res.end(JSON.stringify(body));
};

let seq = 0;
async function stream(res, model, s) {
  res.writeHead(200, { "content-type": "text/event-stream", "cache-control": "no-cache" });
  const chunk = (delta, finish = null) =>
    res.write(`data: ${JSON.stringify({ id: "chatcmpl-local", object: "chat.completion.chunk", created: 0, model, choices: [{ index: 0, delta, finish_reason: finish }] })}\n\n`);
  chunk({ role: "assistant", content: "" });
  for (const p of pieces(s.text ?? "")) {
    chunk({ content: p });
    await sleep(3);
  }
  const calls = s.calls ?? [];
  for (const [i, c] of calls.entries()) {
    chunk({ tool_calls: [{ index: i, id: `call_${++seq}`, type: "function", function: { name: c.name, arguments: "" } }] });
    chunk({ tool_calls: [{ index: i, function: { arguments: JSON.stringify(c.args) } }] });
  }
  chunk({}, calls.length ? "tool_calls" : "stop");
  res.end("data: [DONE]\n\n");
}

http
  .createServer(async (req, res) => {
    const path = new URL(req.url ?? "/", "http://x").pathname;
    if (req.method === "GET" && path.endsWith("/models")) return json(res, 200, { object: "list", data: [{ id: "local-model", object: "model", created: 0, owned_by: "local" }] });
    if (req.method !== "POST" || !path.endsWith("/chat/completions")) return json(res, 404, { error: { message: "not found" } });
    const parts = [];
    for await (const p of req) parts.push(p);
    try {
      const body = JSON.parse(Buffer.concat(parts).toString("utf8"));
      if (LOG) appendFileSync(LOG, JSON.stringify(body) + "\n");
      const msgs = body.messages ?? [];
      const lastUser = msgs.findLastIndex((m) => m.role === "user");
      const after = msgs.slice(lastUser + 1);
      const results = after.filter((m) => m.role === "tool").map(textOf);
      await stream(res, body.model, step(after.filter((m) => m.role === "assistant").length, results));
    } catch (e) {
      console.error(e.message);
      json(res, 400, { error: { message: e.message, type: "invalid_request_error" } });
    }
  })
  .listen(PORT, "127.0.0.1", () => console.log(`scripted model server on 127.0.0.1:${PORT}`));
