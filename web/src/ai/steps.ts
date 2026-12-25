// Groups the transcript for reading: everything the assistant said and read on the way to
// its answer becomes one block per turn ("steps"), the answer itself stays outside. Pure.

import type { Item } from "./wire";

/** An item with its place in the list it came from. */
export interface Placed {
  it: Item;
  index: number;
}
export interface ItemBlock {
  kind: "item";
  /** Exactly one. */
  items: Placed[];
}
export interface StepsBlock {
  kind: "steps";
  /** At least one; texts and tools only. */
  items: Placed[];
  /** The turn these steps belong to is still running. */
  live: boolean;
}
export type Block = ItemBlock | StepsBlock;

/** Items that end a run of steps: the person spoke or decides, or the turn is over. */
const BOUNDARY = new Set<Item["kind"]>(["user", "answer", "question", "proposal", "note", "notice", "summary"]);

/** Tools that talk to the person: text before them is meant to be read, not a step on the way. */
const isRead = (it: Item) => it.kind === "tool" && it.tool?.name !== "ask_user" && it.tool?.name !== "propose_action";

/**
 * In each stretch between boundaries, the tools and every text before the last read are one
 * steps block, at the place of the first of them; the text after the last read is the answer.
 * `running`: the last stretch belongs to a turn in flight.
 */
export function groupSteps(items: readonly Item[], running: boolean): Block[] {
  const out: Block[] = [];
  let run: Placed[] = [];
  const flush = (live: boolean) => {
    const lastRead = run.findLastIndex((p) => isRead(p.it));
    const isStep = (p: Placed, i: number) => p.it.kind === "tool" || (p.it.kind === "text" && i < lastRead);
    const steps = run.filter(isStep);
    let placed = false;
    run.forEach((p, i) => {
      if (!isStep(p, i)) out.push({ kind: "item", items: [p] });
      else if (!placed) {
        placed = true;
        out.push({ kind: "steps", items: steps, live });
      }
    });
    run = [];
  };
  items.forEach((it, index) => {
    if (!BOUNDARY.has(it.kind)) return void run.push({ it, index });
    flush(false);
    out.push({ kind: "item", items: [{ it, index }] });
  });
  flush(running);
  return out;
}

/** "3 steps", "1 step · 1 failed": the tools of a block. The same before and after a reload. */
export function stepCount(b: StepsBlock): string {
  const tools = b.items.filter((p) => p.it.kind === "tool");
  const failed = tools.filter((p) => p.it.tool?.state === "error").length;
  return `${tools.length} ${tools.length === 1 ? "step" : "steps"}${failed > 0 ? ` · ${failed} failed` : ""}`;
}
