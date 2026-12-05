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

const FENCE = /^ {0,3}(`{3,}|~{3,})(.*)$/;

/** One line outside a code block: `<` becomes `&lt;` and `![` becomes `!\[`, except inside inline code. */
function inertLine(line: string): string {
  let out = "";
  let i = 0;
  while (i < line.length) {
    const ch = line[i];
    if (ch === "\\" && i + 1 < line.length) {
      out += ch + line[i + 1];
      i += 2;
    } else if (ch === "`") {
      let n = 1;
      while (line[i + n] === "`") n++;
      // A code span ends at the next run of exactly as many backticks; without one the run is text.
      let end = -1;
      for (let j = i + n; j < line.length; ) {
        if (line[j] !== "`") {
          j++;
          continue;
        }
        let m = 1;
        while (line[j + m] === "`") m++;
        if (m === n) {
          end = j + m;
          break;
        }
        j += m;
      }
      const stop = end < 0 ? i + n : end;
      out += line.slice(i, stop);
      i = stop;
    } else if (ch === "<") {
      out += "&lt;";
      i++;
    } else if (ch === "!" && line[i + 1] === "[") {
      out += "!\\[";
      i += 2;
    } else {
      out += ch;
      i++;
    }
  }
  return out;
}

/**
 * Model and user text for a file that another program may render: raw HTML (an `<img>`, an
 * autolink `<https://...>`) and image syntax (`![alt](url)`, `![alt][ref]`) would make that
 * program fetch an address the model chose, so `<` is written `&lt;` and `![` is written
 * `!\[`, which every renderer shows as the characters they were. Fenced code blocks and inline
 * code are left alone (nothing in them is rendered), so code stays readable.
 */
export function inert(s: string): string {
  let fence = "";
  return s
    .split("\n")
    .map((line) => {
      const m = FENCE.exec(line);
      const run = m?.[1] ?? "";
      const rest = m?.[2] ?? "";
      if (fence) {
        if (run && run.startsWith(fence[0] ?? "") && run.length >= fence.length && rest.trim() === "") fence = "";
        return line;
      }
      if (run && !(run.startsWith("`") && rest.includes("`"))) {
        fence = run;
        return line;
      }
      return inertLine(line);
    })
    .join("\n");
}

/** What the file may hold of text from the model or the person. */
const safe = (s: string) => inert(visible(s));

/** A quoted block: every line of s behind "> ". */
const quote = (s: string) => s.split("\n").map((l) => (l ? "> " + l : ">")).join("\n");

export function toMarkdown(items: readonly Item[], info: ExportInfo): string {
  const out: string[] = ["# k9w assistant conversation", ""];
  const meta = [`Date: ${info.date.toISOString().slice(0, 10)}`];
  if (info.model) meta.push(`Model: ${info.model}`);
  if (info.ns) meta.push(`Namespace: ${info.ns}`);
  out.push(meta.join("  \n"), "");
  if (info.goal) out.push(`**Goal:** ${safe(info.goal)}`, "");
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
        block("## You", "", quote(safe(it.text ?? "")));
        break;
      case "answer":
        block(`**Your answer:** ${safe(it.text ?? "")}`);
        break;
      case "text":
        block(safe(it.text ?? "").trim());
        break;
      case "tool": {
        const t = it.tool;
        if (!t || t.name === "ask_user" || t.name === "propose_action") break;
        const state = t.state === "error" ? "failed" : t.state === "start" ? "running" : "ok";
        out.push(`- read: ${safe(t.target)} (${state}${t.note ? ", " + safe(t.note) : ""})`);
        reads = true;
        break;
      }
      case "question": {
        const q = it.question;
        if (!q) break;
        block(`**Question:** ${safe(q.text)}`, ...q.options.map((o, i) => `${i + 1}. ${safe(o)}`));
        break;
      }
      case "proposal": {
        const c = it.proposal;
        if (!c) break;
        const outcome = it.outcome ? OUTCOME_WORDS[it.outcome] ?? it.outcome : "pending";
        block(`**Proposal:** ${ACTION_TITLES[c.kind] ?? c.kind} ${safe(targetOf(c))} (${outcome})`);
        break;
      }
      case "note":
      case "notice":
        block(`_${safe(it.text ?? "")}_`);
        break;
    }
  }
  if (reads) out.push("");
  return out.join("\n").replace(/\n{3,}/g, "\n\n").trimEnd() + "\n";
}
