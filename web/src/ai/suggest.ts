// Starter questions for the welcome screen, from what the person is looking at (the context chip).
// Clicking one fills the input; it is never sent by itself.

import { say } from "./say";
import type { ViewContext } from "./wire";

const MAX_NAME = 48;

/** The last segment of a group/version/resource path: "apps/v1/deployments" -> "deployments". */
function plural(gvr: string): string {
  return (gvr.split("/").pop() ?? "").toLowerCase();
}

function short(s: string): string {
  return s.length > MAX_NAME ? s.slice(0, MAX_NAME - 1) + "…" : s;
}

const WORKLOADS = new Set(["deployments", "statefulsets", "daemonsets", "replicasets", "jobs", "cronjobs"]);

function forObject(res: string, name: string, ns: string): string[] {
  const n = short(name);
  const where = ns ? ` in ${short(ns)}` : "";
  if (res === "pods")
    return [say(`Why is ${n} restarting or not ready?`, `Vì sao ${n} bị restart hoặc chưa ready?`), say(`Show the last error in the logs of ${n}`, `Cho xem lỗi gần nhất trong logs của ${n}`), say(`What does ${n} depend on: config, secrets, volumes?`, `${n} phụ thuộc vào config, secret, volume nào?`), say(`Does ${n} use more CPU or memory than it asks for?`, `${n} có dùng CPU hoặc memory nhiều hơn mức request không?`)];
  if (WORKLOADS.has(res))
    return [say(`Is ${n} healthy? Compare the desired and the ready replicas`, `${n} có ổn không? So sánh số replica mong muốn và đã ready`), say(`What changed in ${n} recently?`, `Gần đây ${n} có gì thay đổi?`), say(`Why are the pods of ${n} not ready?`, `Vì sao các pod của ${n} chưa ready?`), say(`Does ${n} have enough CPU and memory?`, `${n} có đủ CPU và memory không?`)];
  if (res === "nodes") return [say(`Is node ${n} under pressure?`, `Node ${n} có đang bị pressure không?`), say(`Which pods run on ${n}, and which use the most?`, `Pod nào chạy trên ${n}, pod nào dùng nhiều nhất?`), say(`Why would a pod not schedule on ${n}?`, `Vì sao pod có thể không schedule được lên ${n}?`)];
  if (res === "services") return [say(`Does ${n} have healthy endpoints?`, `${n} có endpoint healthy không?`), say(`Which pods does ${n} select?`, `${n} chọn những pod nào?`), say(`Why can nothing reach ${n}?`, `Vì sao không kết nối được tới ${n}?`)];
  if (res === "namespaces") return forNamespace(name);
  const kind = res.replace(/s$/, "");
  return [say(`Explain ${kind} ${n}`, `Giải thích ${kind} ${n}`), say(`What changed in ${kind} ${n} recently?`, `Gần đây ${kind} ${n} có gì thay đổi?`), say(`What depends on ${kind} ${n}${where}?`, `Cái gì phụ thuộc vào ${kind} ${n}${ns ? ` trong ${short(ns)}` : ""}?`)];
}

function forNamespace(ns: string): string[] {
  const n = short(ns);
  return [say(`Summarise the health of namespace ${n}`, `Tóm tắt tình trạng namespace ${n}`), say(`What changed in ${n} in the last hour?`, `1 giờ qua ${n} có gì thay đổi?`), say(`Which pods in ${n} are failing?`, `Pod nào trong ${n} đang lỗi?`), say(`Which pods in ${n} use the most memory?`, `Pod nào trong ${n} dùng memory nhiều nhất?`)];
}

const generic = (): string[] => [
  say("Which pods are failing?", "Những pod nào đang lỗi?"),
  say("Find resource bottlenecks in the cluster", "Tìm điểm nghẽn tài nguyên trong cluster"),
  say("Which nodes are under pressure?", "Node nào đang bị pressure?"),
  say("What changed in the cluster in the last hour?", "1 giờ qua cluster có gì thay đổi?"),
  say("Review RBAC: who can read secrets?", "Kiểm tra RBAC: ai đọc được secret?"),
  say("Which workloads have no resource limits?", "Workload nào chưa đặt resource limit?"),
];

/**
 * Up to `max` questions: the ones about the object or namespace in the context first, then general
 * ones to fill the rest. No two are alike.
 */
export function starters(ctx: ViewContext | null | undefined, max: number): string[] {
  const out: string[] = [];
  const add = (l: string[]) => {
    for (const q of l) if (out.length < max && !out.includes(q)) out.push(q);
  };
  if (max <= 0) return out;
  if (ctx?.name) add(forObject(plural(ctx.gvr), ctx.name, ctx.namespace));
  else if (ctx?.namespace) add(forNamespace(ctx.namespace));
  add(generic());
  return out;
}

/** Tips for the welcome screen: `n` of them, starting at a given index so the list rotates. */
export function rotate<T>(all: readonly T[], from: number, n: number): T[] {
  if (all.length === 0) return [];
  const out: T[] = [];
  for (let i = 0; i < Math.min(n, all.length); i++) out.push(all[(((from + i) % all.length) + all.length) % all.length]!);
  return out;
}
