// A small regular expression engine for the "/" filters. The pattern is typed by the user (or
// arrives in a link or a bookmark) and is run on every row or log line, so it must never
// backtrack: JavaScript's RegExp cannot promise that. This one follows all alternatives at once
// (a Pike VM), so a match costs at most text length x program size.
//
// Supported: literals, ".", [classes], \d \w \s \b (and their negations), ^ $, ( ) (?: ), "|",
// * + ? {n} {n,} {n,m} (a trailing "?" is accepted). No back-references, no lookaround.
// Matching ignores case: the caller passes lower-cased text.

export const MAX_PATTERN = 200;
const MAX_PROGRAM = 600;
const MAX_REPEAT = 100;
const MAX_DEPTH = 20;

/** Separates the fields of a searched text: "^" and "$" match around it, "\s" matches it. */
export const FIELD_SEP = "\u001f";

type Pred = (c: string) => boolean;
type Assert = "start" | "end" | "word" | "notword";

type Node =
  | { t: "char"; p: Pred }
  | { t: "assert"; a: Assert }
  | { t: "seq"; items: Node[] }
  | { t: "alt"; items: Node[] }
  | { t: "repeat"; item: Node; min: number; max: number };

type Inst = { op: "char"; p: Pred } | { op: "assert"; a: Assert } | { op: "split"; x: number; y: number } | { op: "jmp"; x: number } | { op: "match" };

const isDigit: Pred = (c) => c >= "0" && c <= "9";
const isWord: Pred = (c) => (c >= "a" && c <= "z") || (c >= "A" && c <= "Z") || isDigit(c) || c === "_";
const isSpace: Pred = (c) => c === FIELD_SEP || /\s/.test(c);
const not = (p: Pred): Pred => (c) => !p(c);
const exactly = (want: string): Pred => (c) => c === want;

const SETS: Record<string, Pred> = { d: isDigit, D: not(isDigit), w: isWord, W: not(isWord), s: isSpace, S: not(isSpace) };
const ESCAPES: Record<string, string> = { n: "\n", t: "\t", r: "\r", f: "\f", v: "\v", "0": "\0" };

class Parser {
  private i = 0;
  private depth = 0;
  constructor(private readonly src: string) {}

  parse(): Node {
    const n = this.alt();
    if (this.i < this.src.length) throw new Error("unmatched )");
    return n;
  }

  private alt(): Node {
    const items = [this.seq()];
    while (this.src[this.i] === "|") {
      this.i++;
      items.push(this.seq());
    }
    return items.length === 1 ? items[0]! : { t: "alt", items };
  }

  private seq(): Node {
    const items: Node[] = [];
    while (this.i < this.src.length && this.src[this.i] !== "|" && this.src[this.i] !== ")") items.push(this.repeat());
    return { t: "seq", items };
  }

  private repeat(): Node {
    let item = this.atom();
    for (;;) {
      const c = this.src[this.i];
      let min: number;
      let max: number;
      if (c === "*") [min, max] = [0, Infinity];
      else if (c === "+") [min, max] = [1, Infinity];
      else if (c === "?") [min, max] = [0, 1];
      else if (c === "{") {
        const m = /^\{(\d+)(,(\d*))?\}/.exec(this.src.slice(this.i));
        if (!m) return item; // a "{" that is no count is itself
        min = Number(m[1]);
        max = m[2] === undefined ? min : m[3] === "" ? Infinity : Number(m[3]);
        if (min > MAX_REPEAT || (max !== Infinity && max > MAX_REPEAT)) throw new Error(`a repeat count is at most ${MAX_REPEAT}`);
        if (max < min) throw new Error("numbers out of order in {}");
        this.i += m[0].length - 1;
      } else return item;
      if (item.t === "assert") throw new Error("nothing to repeat");
      this.i++;
      if (this.src[this.i] === "?") this.i++; // lazy: the same matches
      item = { t: "repeat", item, min, max };
    }
  }

  private atom(): Node {
    const c = this.src[this.i++]!;
    switch (c) {
      case "^":
        return { t: "assert", a: "start" };
      case "$":
        return { t: "assert", a: "end" };
      case ".":
        return { t: "char", p: () => true };
      case "[":
        return { t: "char", p: this.cls() };
      case "(": {
        if (this.src[this.i] === "?") {
          const m = /^\?(?::|<[a-z_]\w*>)/i.exec(this.src.slice(this.i));
          if (!m) throw new Error("lookaround is not supported");
          this.i += m[0].length;
        }
        if (++this.depth > MAX_DEPTH) throw new Error("too many nested groups");
        const n = this.alt();
        this.depth--;
        if (this.src[this.i++] !== ")") throw new Error("missing )");
        return n;
      }
      case "*":
      case "+":
      case "?":
        throw new Error("nothing to repeat");
      case "\\": {
        const e = this.src[this.i];
        if (e === "b" || e === "B") {
          this.i++;
          return { t: "assert", a: e === "b" ? "word" : "notword" };
        }
        const x = this.escape();
        return { t: "char", p: typeof x === "string" ? exactly(x.toLowerCase()) : x };
      }
      default:
        return { t: "char", p: exactly(c.toLowerCase()) };
    }
  }

  /** What follows a "\": a character, or a set. */
  private escape(): string | Pred {
    const e = this.src[this.i++];
    if (e === undefined) throw new Error("\\ at the end");
    if (SETS[e]) return SETS[e]!;
    if (e >= "1" && e <= "9") throw new Error("back-references are not supported");
    if (ESCAPES[e] !== undefined) return ESCAPES[e]!;
    if (/[a-z]/i.test(e)) throw new Error(`\\${e} is not supported`);
    return e;
  }

  private cls(): Pred {
    const negate = this.src[this.i] === "^";
    if (negate) this.i++;
    const sets: Pred[] = [];
    const one = (): string | Pred => {
      const c = this.src[this.i++]!;
      if (c !== "\\") return c;
      if (this.src[this.i] === "b") {
        this.i++;
        return "\b";
      }
      return this.escape();
    };
    for (;;) {
      if (this.i >= this.src.length) throw new Error("missing ]");
      if (this.src[this.i] === "]") break;
      const from = one();
      if (this.src[this.i] === "-" && this.src[this.i + 1] !== undefined && this.src[this.i + 1] !== "]") {
        this.i++;
        const to = one();
        if (typeof from === "string" && typeof to === "string") {
          if (to < from) throw new Error("range out of order in []");
          sets.push((c) => c >= from && c <= to);
          continue;
        }
        sets.push(exactly("-"), typeof to === "string" ? exactly(to) : to);
      }
      sets.push(typeof from === "string" ? exactly(from) : from);
    }
    this.i++;
    const has: Pred = (c) => sets.some((p) => p(c));
    // Case does not matter: the text is lower case, the class may name capitals.
    return (c) => (has(c) || has(c.toUpperCase())) !== negate;
  }
}

function compile(root: Node): Inst[] {
  const prog: Inst[] = [];
  const add = (i: Inst) => {
    if (prog.length >= MAX_PROGRAM) throw new Error("the expression is too large");
    prog.push(i);
    return prog.length - 1;
  };
  const split = () => add({ op: "split", x: 0, y: 0 }) as number;
  const patch = (at: number, x: number, y: number) => (prog[at] = { op: "split", x, y });
  const emit = (n: Node): void => {
    switch (n.t) {
      case "char":
        add({ op: "char", p: n.p });
        return;
      case "assert":
        add({ op: "assert", a: n.a });
        return;
      case "seq":
        n.items.forEach(emit);
        return;
      case "alt": {
        const ends: number[] = [];
        n.items.forEach((item, i) => {
          if (i === n.items.length - 1) return emit(item);
          const s = split();
          emit(item);
          ends.push(add({ op: "jmp", x: 0 }));
          patch(s, s + 1, prog.length);
        });
        for (const e of ends) prog[e] = { op: "jmp", x: prog.length };
        return;
      }
      case "repeat": {
        // An empty item emits nothing, however often it is repeated.
        for (let i = 0; i < n.min; i++) emit(n.item);
        if (n.max === Infinity) {
          const s = split();
          emit(n.item);
          add({ op: "jmp", x: s });
          patch(s, s + 1, prog.length);
          return;
        }
        const splits: number[] = [];
        for (let i = n.min; i < n.max; i++) {
          splits.push(split());
          emit(n.item);
        }
        for (const s of splits) patch(s, s + 1, prog.length);
      }
    }
  };
  emit(root);
  add({ op: "match" });
  return prog;
}

function holds(a: Assert, text: string, at: number): boolean {
  if (a === "start") return at === 0 || text[at - 1] === FIELD_SEP;
  if (a === "end") return at === text.length || text[at] === FIELD_SEP;
  const edge = (at > 0 && isWord(text[at - 1]!)) !== (at < text.length && isWord(text[at]!));
  return a === "word" ? edge : !edge;
}

function runner(prog: Inst[], genLimit: number): (text: string) => boolean {
  const seen = new Uint32Array(prog.length);
  let gen = 0;
  let now: number[] = [];
  let next: number[] = [];
  const todo: number[] = [];

  /** Follows everything that takes no character from pc; true when it reaches the match. */
  function reach(pc: number, text: string, at: number, list: number[]): boolean {
    todo.length = 0;
    todo.push(pc);
    while (todo.length > 0) {
      const p = todo.pop()!;
      if (seen[p] === gen) continue;
      seen[p] = gen;
      const i = prog[p]!;
      if (i.op === "match") return true;
      if (i.op === "char") list.push(p);
      else if (i.op === "jmp") todo.push(i.x);
      else if (i.op === "split") todo.push(i.y, i.x);
      else if (holds(i.a, text, at)) todo.push(p + 1);
    }
    return false;
  }

  function step(): void {
    if (++gen > genLimit) {
      seen.fill(0);
      gen = 1;
    }
  }

  return (text) => {
    now.length = 0;
    step();
    if (reach(0, text, 0, now)) return true;
    for (let at = 0; at < text.length; at++) {
      const c = text[at]!;
      next.length = 0;
      step();
      for (let k = 0; k < now.length; k++) {
        const p = now[k]!;
        if ((prog[p] as { p: Pred }).p(c) && reach(p + 1, text, at + 1, next)) return true;
      }
      // Unanchored: a match may also begin after this character.
      if (reach(0, text, at + 1, next)) return true;
      [now, next] = [next, now];
    }
    return false;
  };
}

/** Texts longer than this are not scanned for the spans to highlight (cost grows with its square). */
const MAX_SPAN_TEXT = 400;

/**
 * The leftmost-longest non-empty matches in text, as [start, end) pairs, for highlighting. Same
 * automaton as the matcher (no backtracking); one pass per start position, so only for short texts.
 */
function spanner(prog: Inst[]): (text: string) => [number, number][] {
  /** Follows what takes no character from pcs at `at`; the character instructions reached, and whether the match was. */
  function close(pcs: number[], text: string, at: number): { chars: number[]; done: boolean } {
    const seen = new Set<number>();
    const chars: number[] = [];
    let done = false;
    const todo = [...pcs];
    while (todo.length > 0) {
      const p = todo.pop()!;
      if (seen.has(p)) continue;
      seen.add(p);
      const i = prog[p]!;
      if (i.op === "match") done = true;
      else if (i.op === "char") chars.push(p);
      else if (i.op === "jmp") todo.push(i.x);
      else if (i.op === "split") todo.push(i.y, i.x);
      else if (holds(i.a, text, at)) todo.push(p + 1);
    }
    return { chars, done };
  }
  return (text) => {
    const out: [number, number][] = [];
    if (text.length > MAX_SPAN_TEXT) return out;
    let s = 0;
    while (s < text.length) {
      let { chars, done } = close([0], text, s);
      let end = done ? s : -1;
      for (let at = s; at < text.length && chars.length > 0; at++) {
        const c = text[at]!;
        const nx = chars.filter((p) => (prog[p] as { p: Pred }).p(c)).map((p) => p + 1);
        ({ chars, done } = close(nx, text, at + 1));
        if (done) end = at + 1;
      }
      if (end > s) {
        out.push([s, end]);
        s = end;
      } else s++;
    }
    return out;
  };
}

/** When the visit counter of a matcher passes this, its marks are cleared and it starts again at 1. */
const GEN_LIMIT = 0xfffffff0;

/** A matcher for lower-cased text (and the spans it matches, to highlight), or why the pattern cannot be used. genLimit is for tests. */
export function compileRegex(pattern: string, genLimit = GEN_LIMIT): { test: (text: string) => boolean; spans: (text: string) => [number, number][] } | { error: string } {
  if (pattern.length > MAX_PATTERN) return { error: `the expression is longer than ${MAX_PATTERN} characters` };
  try {
    const prog = compile(new Parser(pattern).parse());
    return { test: runner(prog, genLimit), spans: spanner(prog) };
  } catch (e) {
    return { error: (e as Error).message };
  }
}
