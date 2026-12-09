// Bounded log buffer: a ring of at most `cap` lines (oldest dropped first),
// with an incremental filter index so a fast stream costs O(new lines).

import { matches, parseFilter, type ParsedFilter } from "../filter";
import { FIELD_SEP } from "../regex";
import { formatLogTimestamp } from "../timezone";

export interface LogLine {
  /** Sequence number since the buffer was created/cleared. */
  seq: number;
  /** RFC 3339 timestamp split off the line, "" when absent. */
  ts: string;
  text: string;
  /** Marker lines written by the UI (reconnect, end of stream). */
  info?: boolean;
  /** The "pod/container" a line of the aggregated logs came from. */
  tag?: LogTag;
}

/** One per stream, shared by its lines. */
export interface LogTag {
  text: string;
  colour: number;
}

const TS = /^(\d{4}-\d\d-\d\dT\d\d:\d\d:\d\d(?:\.\d+)?(?:Z|[+-]\d\d:\d\d)) ?/;

export function splitTimestamp(raw: string): { ts: string; text: string } {
  const m = TS.exec(raw);
  return m ? { ts: m[1]!, text: raw.slice(m[0].length) } : { ts: "", text: raw };
}

export class LogBuffer {
  private ring: (LogLine | undefined)[];
  private head = 0; // index of the oldest line in ring
  private size = 0;
  private nextSeq = 0;
  private filter: ParsedFilter | null = null;
  /** Seqs of matching lines while a filter is active; valid from fhead. */
  private fidx: number[] = [];
  private fhead = 0;
  /** Lines dropped because the buffer was full. */
  dropped = 0;
  /** The filter also reads the tags (while the prefix is shown). */
  private tags = true;

  constructor(
    readonly cap = 10_000,
    readonly maxLineLen = 8192,
  ) {
    this.ring = new Array(cap);
  }

  /** Number of lines currently held (before filtering). */
  get held(): number {
    return this.size;
  }

  /** Lines visible through the filter. */
  get length(): number {
    return this.filter ? this.fidx.length - this.fhead : this.size;
  }

  get filterText(): string {
    return this.filter ? (this.filter.invert ? "!" : "") + this.filter.needle : "";
  }

  private firstSeq(): number {
    return this.nextSeq - this.size;
  }

  private bySeq(seq: number): LogLine | undefined {
    const off = seq - this.firstSeq();
    return this.ring[(this.head + off) % this.cap];
  }

  /** i-th visible line (0 = oldest). */
  at(i: number): LogLine | undefined {
    if (i < 0 || i >= this.length) return undefined;
    if (!this.filter) return this.ring[(this.head + i) % this.cap];
    return this.bySeq(this.fidx[this.fhead + i]!);
  }

  /** Visible index of a line by seq, -1 when it was dropped or is filtered out. */
  indexOfSeq(seq: number): number {
    if (!this.filter) {
      const off = seq - this.firstSeq();
      return off >= 0 && off < this.size ? off : -1;
    }
    let lo = this.fhead;
    let hi = this.fidx.length;
    while (lo < hi) {
      const mid = (lo + hi) >>> 1;
      if (this.fidx[mid]! < seq) lo = mid + 1;
      else hi = mid;
    }
    return lo < this.fidx.length && this.fidx[lo] === seq ? lo - this.fhead : -1;
  }

  private test(l: LogLine): boolean {
    if (l.info === true) return true;
    // For an expression the prefix, the time and the line are fields: "^" anchors to each.
    const sep = this.filter?.test ? FIELD_SEP : " ";
    const tag = this.tags && l.tag ? l.tag.text + sep : "";
    const shownTs = l.ts ? formatLogTimestamp(l.ts) : "";
    const tsField = shownTs && shownTs !== l.ts ? `${l.ts} ${shownTs}` : l.ts;
    return matches((tag + tsField + sep + l.text).toLowerCase(), this.filter);
  }

  private add(l: LogLine) {
    if (this.size === this.cap) {
      this.ring[this.head] = undefined;
      this.head = (this.head + 1) % this.cap;
      this.size--;
      this.dropped++;
    }
    this.ring[(this.head + this.size) % this.cap] = l;
    this.size++;
    if (this.filter && this.test(l)) this.fidx.push(l.seq);
  }

  private trimFilter() {
    if (!this.filter) return;
    const first = this.firstSeq();
    while (this.fhead < this.fidx.length && this.fidx[this.fhead]! < first) this.fhead++;
    if (this.fhead > 4096 && this.fhead * 2 > this.fidx.length) {
      this.fidx = this.fidx.slice(this.fhead);
      this.fhead = 0;
    }
  }

  push(raw: readonly string[], tag?: LogTag) {
    for (const r of raw) {
      const { ts, text } = splitTimestamp(r);
      const t = text.length > this.maxLineLen ? `${text.slice(0, this.maxLineLen)}… [${text.length - this.maxLineLen} more chars]` : text;
      this.add({ seq: this.nextSeq++, ts, text: t, ...(tag ? { tag } : {}) });
    }
    this.trimFilter();
  }

  /** A UI marker line ("stream ended"...); always passes the filter. */
  mark(text: string) {
    this.add({ seq: this.nextSeq++, ts: "", text, info: true });
    this.trimFilter();
  }

  clear() {
    this.ring = new Array(this.cap);
    this.head = 0;
    this.size = 0;
    this.fidx = [];
    this.fhead = 0;
  }

  /** Whether the filter reads the tags: what is not shown must not match. */
  setMatchTags(on: boolean) {
    this.tags = on;
    this.reindex();
  }

  setFilter(raw: string) {
    this.filter = parseFilter(raw);
    this.reindex();
  }

  reindex() {
    this.fidx = [];
    this.fhead = 0;
    if (!this.filter) return;
    for (let i = 0; i < this.size; i++) {
      const l = this.ring[(this.head + i) % this.cap]!;
      if (this.test(l)) this.fidx.push(l.seq);
    }
  }
}
