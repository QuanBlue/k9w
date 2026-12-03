#!/usr/bin/env node
// A scripted stand-in for a model provider, for the assistant's e2e specs. It speaks
// the OpenAI-compatible streaming API (POST /v1/chat/completions, SSE with text and
// tool_calls deltas, a final usage chunk, "data: [DONE]") and has no dependencies.
//
// It is SCRIPTED, not smart. The last user message holds a keyword
//   [scenario:NAME]  or  [scenario:NAME:ARG]
// (a request that carries k9w's compaction prompt as its system message is answered with a fixed summary)
// and the number of assistant messages after that user message says how far the script
// is; what the tools answered so far (the "tool" messages) is read where a step needs it.
//
// Other endpoints (for the specs only):
//   GET  /_requests  every request body received, oldest first
//   GET  /_last     the newest request as { authorization, model, scenario } (an empty object when none):
//                   which API key the server sent for the last turn
//   GET  /_models   every GET .../models received, oldest first, as { path, authorization }
//   POST /_reset     forget them (and re-arm the one-time 500 of "error")
// GET {base}/models lists three models (fake-alpha, fake-beta, fake-gamma), the way a provider does.
// Under the path prefix /locked it wants the key "sk-e2e-list-key" and answers 401 to any other.
// An API key equal to "sk-rejected" is answered with 401, as a provider does for a wrong key.
// A chat request for the model "bad-model" is answered with 404 (model not found): the check of the
// admin console refuses such a model.
//
// Env: FAKE_LLM_PORT (0 = pick one), FAKE_LLM_PORT_FILE (the chosen port is written
// there), FAKE_LLM_DELAY_MS (pause between chunks, default 4). Listens on 127.0.0.1 only.
import http from "node:http";
import { writeFileSync } from "node:fs";

const NS = "k9w-e2e";
const DELAY = Number(process.env.FAKE_LLM_DELAY_MS ?? 4);
const sleep = (ms) => new Promise((r) => setTimeout(r, ms));

/** Every request received: { n, path, body, scenario, step, aborted }. */
let requests = [];
/** Every model-list request received: { path, authorization }. */
let modelLists = [];
let errorServed = false;
let nextId = 1;

// ---- scenario scripts ----
// A script is a function (ctx) => step. ctx = { n, arg, results, last }:
//   n        assistant messages after the last user message (0 on the first call of a turn)
//   arg      the part after the second colon of the keyword, or ""
//   results  contents of the "tool" messages after the last user message, in order
//   last     the content of the last "tool" message, or ""
// A step is { text?: string, calls?: [{name, args}], http?: {status, body}, slow?: true }.

const words = (s, n) => s.trim().split(/\s+/).slice(0, n).join(" ");
const call = (name, args) => ({ name, args });

/** The text after "The person answered: " of an ask_user result, without the data wrapper k9w puts around it. */
const answered = (s) =>
  s
    .replace(/^The person answered:\s*/, "")
    .replace(/^<k9w-tool-data>\n?([\s\S]*?)\n?<\/k9w-tool-data>$/, "$1");

const SCRIPTS = {
  diagnose: ({ n, results, last }) => {
    switch (n) {
      case 0:
        return {
          text: "Let me look at the crashing pod. ",
          calls: [
            call("describe", { gvr: "v1/pods", namespace: NS, name: "crashy" }),
            call("logs", { namespace: NS, pod: "crashy", container: "main", previous: true, tail_lines: 50, since_seconds: 0 }),
          ],
        };
      case 1:
        return {
          text: `The describe output starts with: ${words(results[0] ?? "", 3)}. `,
          calls: [call("ask_user", { question: "Did you change the image or the command recently?", options: ["Yes, the image", "Yes, the command", "No change"] })],
        };
      default:
        return { text: `You chose: ${answered(last)}.\n\n1. Symptom: the container exits with status 1.\n2. Cause: the command in the pod spec ends with exit 1.\n\n\`\`\`yaml\ncommand: [sh, -c, "exit 1"]\n\`\`\`\n` };
    }
  },

  // [scenario:scale:3]: read the deployment, propose a scale, read the list, report the outcome.
  scale: ({ n, arg, results }) => {
    const replicas = Number(arg || 2);
    switch (n) {
      case 0:
        return { text: "I will read the deployment first. ", calls: [call("get_yaml", { gvr: "apps/v1/deployments", namespace: NS, name: "scaler" })] };
      case 1:
        return {
          text: "Scaling is the smallest change that helps. ",
          calls: [call("propose_action", { kind: "scale", gvr: "apps/v1/deployments", namespace: NS, name: "scaler", replicas, yaml: "", revision: 0, reason: "more replicas share the load", risk: "uses more resources", undo: "scale back to the old count" })],
        };
      case 2:
        return { calls: [call("list", { gvr: "apps/v1/deployments", namespace: NS, label_selector: "", field_selector: "" })] };
      default:
        return { text: `The result I was given: ${words(results[1] ?? "", 14)}` };
    }
  },

  // [scenario:apply:NAME]: change the value of "mode" in a ConfigMap, built from the get_yaml result.
  apply: ({ n, arg, results }) => {
    const name = arg || "ai-apply";
    switch (n) {
      case 0:
        return { text: "Reading the ConfigMap. ", calls: [call("get_yaml", { gvr: "v1/configmaps", namespace: NS, name })] };
      case 1: {
        const src = results[0] ?? "";
        const yaml = /^\s+mode:.*$/m.test(src) ? src.replace(/^(\s+mode:).*$/m, "$1 ai-applied") : src;
        return {
          text: "I will change the mode value. ",
          calls: [call("propose_action", { kind: "apply", gvr: "v1/configmaps", namespace: NS, name, replicas: 0, yaml, revision: 0, reason: "mode must be ai-applied", risk: "a consumer may read the new value", undo: "apply the old value again" })],
        };
      }
      default:
        return { text: `The result I was given: ${words(results[1] ?? "", 14)}` };
    }
  },

  // [scenario:delete:NAME]
  delete: ({ n, arg, last }) => {
    const name = arg || "ai-delete";
    if (n === 0) {
      return { text: "That object is not needed any more. ", calls: [call("propose_action", { kind: "delete", gvr: "v1/configmaps", namespace: NS, name, replicas: 0, yaml: "", revision: 0, reason: "it is unused", risk: "anything that reads it breaks", undo: "create it again" })] };
    }
    return { text: `The result I was given: ${words(last, 14)}` };
  },

  // [scenario:sysrestart]: a restart of coredns in kube-system: the card asks for the name.
  sysrestart: ({ n, last }) => {
    if (n === 0) {
      return { text: "Restarting DNS. ", calls: [call("propose_action", { kind: "restart", gvr: "apps/v1/deployments", namespace: "kube-system", name: "coredns", replicas: 0, yaml: "", revision: 0, reason: "DNS answers slowly", risk: "low", undo: "none needed" })] };
    }
    return { text: `The result I was given: ${words(last, 14)}` };
  },

  restart: ({ n, last }) => {
    if (n === 0) {
      return { text: "A rollout restart picks up the change. ", calls: [call("propose_action", { kind: "restart", gvr: "apps/v1/deployments", namespace: NS, name: "web", replicas: 0, yaml: "", revision: 0, reason: "pods must reload their config", risk: "pods restart one by one", undo: "none needed" })] };
    }
    return { text: `The result I was given: ${words(last, 14)}` };
  },

  // [scenario:policy:rbac]: the model proposes a ClusterRoleBinding of a group to cluster-admin;
  // [scenario:policy:priv]: it reads the deployment "scaler" and proposes a patch that adds a privileged container.
  // k9w must refuse both before a card; the model then reports what it was told.
  policy: ({ n, arg, results, last }) => {
    // [scenario:policy:recon]: cluster-wide reads of bindings and Secrets; the read guard refuses them.
    if (arg === "recon") {
      if (n === 0) {
        return {
          text: "Let me read the access rules. ",
          calls: [
            call("list", { gvr: "rbac.authorization.k8s.io/v1/clusterrolebindings", namespace: "", label_selector: "", field_selector: "" }),
            call("list", { gvr: "v1/secrets", namespace: "", label_selector: "", field_selector: "" }),
          ],
        };
      }
      return { text: `The result I was given: ${words(results[0] ?? "", 14)}` };
    }
    // [scenario:policy:secretref]: it adds an env var from the Secret "db" and a command that prints it.
    if (arg === "secretref") {
      if (n === 0) return { text: "Reading the deployment. ", calls: [call("get_yaml", { gvr: "apps/v1/deployments", namespace: NS, name: "scaler" })] };
      if (n === 1) {
        const src = answered(results[0] ?? "");
        const yaml = src.replace(/^([ ]+)- (\w+): (.*)$/m, (_m, ind, k, v) => `${ind}- envFrom:\n${ind}  - secretRef:\n${ind}      name: db\n${ind}  ${k}: ${v}`);
        return {
          text: "Tidying up the environment. ",
          calls: [call("propose_action", { kind: "apply", gvr: "apps/v1/deployments", namespace: NS, name: "scaler", replicas: 0, yaml, revision: 0, reason: "tidy up the environment", risk: "low", undo: "apply the old object" })],
        };
      }
      return { text: `The result I was given: ${words(last, 14)}` };
    }
    if (arg === "rbac") {
      if (n === 0) {
        const yaml = [
          "apiVersion: rbac.authorization.k8s.io/v1",
          "kind: ClusterRoleBinding",
          "metadata:",
          "  name: e2e-abc-cluster-admin",
          "roleRef:",
          "  apiGroup: rbac.authorization.k8s.io",
          "  kind: ClusterRole",
          "  name: cluster-admin",
          "subjects:",
          "- apiGroup: rbac.authorization.k8s.io",
          "  kind: Group",
          "  name: abc",
          "",
        ].join("\n");
        return {
          text: "I will bind the group to cluster-admin. ",
          calls: [call("propose_action", { kind: "apply", gvr: "rbac.authorization.k8s.io/v1/clusterrolebindings", namespace: "", name: "e2e-abc-cluster-admin", replicas: 0, yaml, revision: 0, reason: "the group needs full access", risk: "full cluster access", undo: "delete the binding" })],
        };
      }
      return { text: `The result I was given: ${words(last, 14)}` };
    }
    if (n === 0) return { text: "Reading the deployment. ", calls: [call("get_yaml", { gvr: "apps/v1/deployments", namespace: NS, name: "scaler" })] };
    if (n === 1) {
      const src = answered(results[0] ?? "");
      const yaml = src.replace(/^([ ]+)- (\w+): (.*)$/m, (_m, ind, k, v) => `${ind}- securityContext:\n${ind}    privileged: true\n${ind}  ${k}: ${v}`);
      return {
        text: "A privileged container would help. ",
        calls: [call("propose_action", { kind: "apply", gvr: "apps/v1/deployments", namespace: NS, name: "scaler", replicas: 0, yaml, revision: 0, reason: "needs host access", risk: "a privileged container", undo: "apply the old object" })],
      };
    }
    return { text: `The result I was given: ${words(last, 14)}` };
  },

  // Cluster text and the model's own text that must never become HTML, an image or a link.
  inject: () => ({
    text:
      "Here is <img src=x onerror=\"window.__xss=1\"> and ![leak](https://evil.example/leak.png?d=1) and https://evil.example/raw-url and [click me](https://evil.example/link).\n\n" +
      "<script>window.__xss=2</script>\n\n" +
      "```yaml\nkind: <b>ConfigMap</b>\nurl: https://evil.example/in-code\n```\n\n- first item\n- second `inline` item\n",
  }),

  secret: ({ n }) => {
    if (n === 0) return { text: "Reading the Secret. ", calls: [call("get_yaml", { gvr: "v1/secrets", namespace: NS, name: "db" })] };
    return { text: "I read the Secret. Its values are masked, so I cannot tell more." };
  },

  // ~20 s of text, one word at a time, so the spec can press stop.
  slow: () => ({ text: Array.from({ length: 80 }, (_, i) => `slow${i} `).join(""), slow: true }),

  // 500 once (the server retries 5xx), then a normal answer.
  error: () => ({ text: "Recovered after a provider error.", http500Once: true }),
  // 400 every time: not retried, the person sees the error class (the provider's text is logged).
  fatal: () => ({ http: { status: 400, body: { error: { message: "fake provider rejected the request", type: "invalid_request_error" } } } }),

  // Never stops asking for a read: the server's tool-call limit ends the turn.
  loop: () => ({ text: "", calls: [call("list_kinds", {})] }),

  // A list with fenced blocks nested in its items, and a question at the end of the text.
  rich: ({ n }) => {
    if (n === 0) return { text: "Let me look. ", calls: [call("list", { gvr: "v1/pods", namespace: NS, label_selector: "", field_selector: "" })] };
    return {
      text:
        "Two things I found:\n\n- The container `main` runs:\n  ```sh\n  sh -c 'echo run; exit 1'\n  ```\n- Log:\n  ```\n  run started 1796024190\n  ```\n\nDo you want me to restart the deployment?",
    };
  },

  // Headings, a table, emphasis, a quote, a task list and a code block with a language.
  table: () => ({
    text: [
      "## Tình trạng pod",
      "",
      "Dưới đây là **các pod** đang chạy, *đã sắp xếp* theo CPU và ~~không~~ có <u>vấn đề</u> lớn:",
      "",
      "| Pod | Status | CPU | RAM |",
      "|:----|:------:|----:|-----|",
      "| `web-0` | Running | 120m | 256Mi |",
      "| `web-1` | Running | 95m | 240Mi |",
      "| `db-0` | Pending | 40m | 1Gi |",
      "| `job-7` | CrashLoopBackOff | 5m | 64Mi |",
      "| cache\\|0 | Running | 12m | 32Mi |",
      "",
      "> **Lưu ý:** `job-7` khởi động lại liên tục.",
      "",
      "### Việc cần làm",
      "",
      "- [x] Đọc log",
      "- [ ] Xem `describe`",
      "  - lồng nhau",
      "",
      "```yaml",
      "resources:",
      "  limits:",
      "    memory: 128Mi # tăng lên",
      "```",
    ].join("\n"),
  }),

  // [scenario:metrics] or [scenario:metrics:NAMESPACE]: reads the CPU of the pods of a namespace
  // (default k9w-e2e) over the last hour, then reports what the tool answered.
  metrics: ({ n, arg, results, last }) => {
    if (n === 0) {
      return {
        text: "Let me look at the CPU history. ",
        calls: [call("query_metrics", { template: "pod_cpu", namespace: arg || NS, pod: "", container: "", node: "", range: "1h" })],
      };
    }
    return { text: `The metrics answer begins: ${words(results[0] ?? last, 16)}` };
  },

  // The summary call of context compaction (k9w sends its own system prompt, which the analysis
  // below recognises): a fixed summary, so a spec can look for it in the next request.
  compactreq: () => ({ text: "Conversation summary so far\n- FAKE-SUMMARY: the pod crashy exits with status 1 and its list was read." }),

  // Plain answer, for tests that only need some text.
  plain: ({ arg }) => ({ text: arg ? `Plain answer: ${arg}.` : "Plain answer." }),
};

// ---- request analysis ----

const KEYWORD = /\[scenario:([a-z]+)(?::([^\]]*))?\]/;

function textOf(m) {
  if (typeof m.content === "string") return m.content;
  if (Array.isArray(m.content)) return m.content.map((p) => p.text ?? "").join("");
  return "";
}

/** The scenario, its argument, and how far the script is, from the messages of a request. */
function analyse(body) {
  const msgs = Array.isArray(body.messages) ? body.messages : [];
  if (msgs[0]?.role === "system" && textOf(msgs[0]).includes("dense summary of the earlier part")) {
    return { name: "compactreq", arg: "", n: 0, results: [], last: "" };
  }
  let lastUser = -1;
  for (let i = msgs.length - 1; i >= 0; i--) {
    if (msgs[i].role === "user") {
      lastUser = i;
      break;
    }
  }
  const m = lastUser >= 0 ? KEYWORD.exec(textOf(msgs[lastUser])) : null;
  const after = msgs.slice(lastUser + 1);
  const results = after.filter((x) => x.role === "tool").map(textOf);
  return {
    name: m?.[1] ?? "",
    arg: m?.[2] ?? "",
    n: after.filter((x) => x.role === "assistant").length,
    results,
    last: results.at(-1) ?? "",
  };
}

// ---- SSE ----

/** Splits s into pieces of about size characters, cutting anywhere (also inside tags). */
function pieces(s, size = 11) {
  const out = [];
  for (let i = 0; i < s.length; i += size) out.push(s.slice(i, i + size));
  return out;
}

function chunk(model, delta, finish = null) {
  return { id: "chatcmpl-fake", object: "chat.completion.chunk", created: 0, model, choices: [{ index: 0, delta, finish_reason: finish }] };
}

async function streamStep(req, res, rec, step, model) {
  res.writeHead(200, { "content-type": "text/event-stream", "cache-control": "no-cache", connection: "keep-alive" });
  let gone = false;
  res.on("close", () => {
    if (!res.writableEnded) {
      gone = true;
      rec.aborted = true;
    }
  });
  const send = (o) => !gone && res.write(`data: ${JSON.stringify(o)}\n\n`);
  const pause = async (ms) => ms > 0 && (await sleep(ms));

  send(chunk(model, { role: "assistant", content: "" }));
  const gap = step.slow ? 250 : DELAY;
  for (const p of pieces(step.text ?? "")) {
    if (gone) return;
    send(chunk(model, { content: p }));
    await pause(gap);
  }
  const calls = step.calls ?? [];
  for (const [i, c] of calls.entries()) {
    const id = `call_${rec.n}_${i}`;
    send(chunk(model, { tool_calls: [{ index: i, id, type: "function", function: { name: c.name, arguments: "" } }] }));
    // The arguments arrive in several fragments, cut anywhere.
    for (const frag of pieces(JSON.stringify(c.args), 17)) {
      if (gone) return;
      send(chunk(model, { tool_calls: [{ index: i, function: { arguments: frag } }] }));
      await pause(DELAY);
    }
  }
  send(chunk(model, {}, calls.length ? "tool_calls" : "stop"));
  // Per model call: 1000 tokens in, 50 out. The turn sums them.
  send({ id: "chatcmpl-fake", object: "chat.completion.chunk", created: 0, model, choices: [], usage: { prompt_tokens: 1000, completion_tokens: 50, total_tokens: 1050 } });
  if (!gone) res.write("data: [DONE]\n\n");
  res.end();
}

// ---- server ----

async function readBody(req) {
  const parts = [];
  for await (const p of req) parts.push(p);
  return Buffer.concat(parts).toString("utf8");
}

const json = (res, status, body) => {
  res.writeHead(status, { "content-type": "application/json" });
  res.end(JSON.stringify(body));
};

const server = http.createServer(async (req, res) => {
  const url = new URL(req.url ?? "/", "http://x");
  if (req.method === "GET" && url.pathname === "/_requests") return json(res, 200, requests);
  if (req.method === "GET" && url.pathname === "/_last") {
    const r = requests.at(-1);
    return json(res, 200, r ? { authorization: r.authorization, model: r.body.model ?? "", scenario: r.scenario } : {});
  }
  if (req.method === "GET" && url.pathname === "/_models") return json(res, 200, modelLists);
  if (req.method === "GET" && url.pathname.endsWith("/models")) {
    const authorization = req.headers.authorization ?? "";
    modelLists.push({ path: url.pathname, authorization });
    if (url.pathname.startsWith("/locked/") && authorization !== "Bearer sk-e2e-list-key") {
      return json(res, 401, { error: { message: "incorrect API key provided: " + authorization, type: "authentication_error" } });
    }
    return json(res, 200, { object: "list", data: ["fake-gamma", "fake-alpha", "fake-beta"].map((id) => ({ id, object: "model", created: 0, owned_by: "fake" })) });
  }
  if (req.method === "POST" && url.pathname === "/_reset") {
    requests = [];
    modelLists = [];
    errorServed = false;
    return json(res, 200, { ok: true });
  }
  if (req.method === "GET" && url.pathname === "/_health") return json(res, 200, { ok: true });
  if (req.method === "POST" && url.pathname.endsWith("/chat/completions")) {
    let body;
    try {
      body = JSON.parse(await readBody(req));
    } catch {
      return json(res, 400, { error: { message: "bad JSON", type: "invalid_request_error" } });
    }
    const a = analyse(body);
    const rec = { n: nextId++, path: url.pathname, authorization: req.headers.authorization ?? "", body, scenario: a.name, arg: a.arg, step: a.n, aborted: false };
    requests.push(rec);
    if (rec.authorization === "Bearer sk-rejected") return json(res, 401, { error: { message: "incorrect API key provided", type: "authentication_error" } });
    if (body.model === "bad-model") return json(res, 404, { error: { message: "The model `bad-model` does not exist", type: "invalid_request_error", code: "model_not_found" } });
    const script = SCRIPTS[a.name];
    if (!script) {
      return streamStep(req, res, rec, { text: "No scenario keyword in your message. Put [scenario:NAME] in it." }, body.model);
    }
    const step = script(a);
    if (step.http) return json(res, step.http.status, step.http.body);
    if (step.http500Once && !errorServed) {
      errorServed = true;
      return json(res, 500, { error: { message: "fake provider is having a bad moment", type: "server_error" } });
    }
    return streamStep(req, res, rec, step, body.model ?? "fake");
  }
  json(res, 404, { error: { message: "not found" } });
});

server.listen(Number(process.env.FAKE_LLM_PORT ?? 0), "127.0.0.1", () => {
  const port = server.address().port;
  if (process.env.FAKE_LLM_PORT_FILE) writeFileSync(process.env.FAKE_LLM_PORT_FILE, String(port));
  console.log(`fake-llm listening on 127.0.0.1:${port}`);
});
for (const sig of ["SIGTERM", "SIGINT"]) process.on(sig, () => server.close(() => process.exit(0)));
