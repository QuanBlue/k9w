// /export: the conversation as Markdown, from what the transcript already shows (user
// messages, answers, a summary line per read, questions and their answers, proposals with
// their outcome). Tool output and card diffs are not in it: they are not in the browser.

import { ACTION_TITLES, targetOf } from "./propose";
import { visible } from "./safe";
import type { Item } from "./wire";

export interface ExportInfo {
  model?: string;
  goal?: string;
  ns?: string;
  /** For the heading. */
  date: Date;
}

const OUTCOME_WORDS: Record<string, string> = { done: "carried out", failed: "failed", rejected: "rejected", expired: "expired" };

/** The file name: k9w-assistant-2026-11-30.md. */
export function exportName(d: Date): string {
  const p = (n: number) => String(n).padStart(2, "0");
  return `k9w-assistant-${d.getFullYear()}-${p(d.getMonth() + 1)}-${p(d.getDate())}.md`;
}

/** A quoted block: every line of s behind "> ". */
const quote = (s: string) => s.split("\n").map((l) => (l ? "> " + l : ">")).join("\n");

export function toMarkdown(items: readonly Item[], info: ExportInfo): string {
  const out: string[] = ["# k9w assistant conversation", ""];
  const meta = [`Date: ${info.date.toISOString().slice(0, 10)}`];
  if (info.model) meta.push(`Model: ${info.model}`);
  if (info.ns) meta.push(`Namespace: ${info.ns}`);
  out.push(meta.join("  \n"), "");
  if (info.goal) out.push(`**Goal:** ${visible(info.goal)}`, "");
  // A run of read lines is one list, with a blank line before and after it.
  let reads = false;
  const block = (...lines: string[]) => {
    if (reads) out.push("");
    reads = false;
    out.push(...lines, "");
  };
  for (const it of items) {
    switch (it.kind) {
      case "user":
        block("## You", "", quote(visible(it.text ?? "")));
        break;
      case "answer":
        block(`**Your answer:** ${visible(it.text ?? "")}`);
        break;
      case "text":
        block(visible(it.text ?? "").trim());
        break;
      case "tool": {
        const t = it.tool;
        if (!t || t.name === "ask_user" || t.name === "propose_action") break;
        const state = t.state === "error" ? "failed" : t.state === "start" ? "running" : "ok";
        out.push(`- read: ${visible(t.target)} (${state}${t.note ? ", " + visible(t.note) : ""})`);
        reads = true;
        break;
      }
      case "question": {
        const q = it.question;
        if (!q) break;
        block(`**Question:** ${visible(q.text)}`, ...q.options.map((o, i) => `${i + 1}. ${visible(o)}`));
        break;
      }
      case "proposal": {
        const c = it.proposal;
        if (!c) break;
        const outcome = it.outcome ? OUTCOME_WORDS[it.outcome] ?? it.outcome : "pending";
        block(`**Proposal:** ${ACTION_TITLES[c.kind] ?? c.kind} ${visible(targetOf(c))} (${outcome})`);
        break;
      }
      case "note":
      case "notice":
        block(`_${visible(it.text ?? "")}_`);
        break;
    }
  }
  if (reads) out.push("");
  return out.join("\n").replace(/\n{3,}/g, "\n\n").trimEnd() + "\n";
}
