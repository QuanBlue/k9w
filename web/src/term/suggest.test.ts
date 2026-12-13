import { afterEach, describe, expect, it, vi } from "vitest";
import {
  bufferReadyForLine,
  builtinsForContext,
  nextSegment,
  clearShellHistory,
  CONTAINER_SUGGESTIONS,
  historyForTarget,
  LineTracker,
  matchSuggestion,
  NODE_SUGGESTIONS,
  recordCommand,
  type BufferLike,
} from "./suggest";

afterEach(() => {
  clearShellHistory();
  vi.unstubAllGlobals();
});

describe("LineTracker", () => {
  it("tracks typing, backspace (including unicode), Ctrl-U, Ctrl-C, and Enter commit/reset", () => {
    const committed: string[] = [];
    const t = new LineTracker((cmd) => committed.push(cmd));

    t.onInput("l");
    t.onInput("s");
    expect(t.activeLine).toBe("ls");

    // Backspace removes last character
    t.onInput("\x7f");
    expect(t.activeLine).toBe("l");
    t.onInput("s -la");
    expect(t.activeLine).toBe("ls -la");

    // Enter commits and resets for next line
    t.onInput("\r");
    expect(committed).toEqual(["ls -la"]);
    expect(t.activeLine).toBe("");
    expect(t.confident).toBe(true);

    // Unicode backspace pops full codepoint
    t.onInput("echo 🚀");
    t.onInput("\x7f");
    expect(t.activeLine).toBe("echo ");

    // Ctrl-U clears the line and stays confident
    t.onInput("wrong");
    expect(t.activeLine).toBe("echo wrong");
    t.onInput("\x15");
    expect(t.activeLine).toBe("");
    expect(t.confident).toBe(true);

    // Ctrl-C resets and stays confident
    t.onInput("sleep 10");
    t.onInput("\x03");
    expect(t.activeLine).toBe("");
    expect(t.confident).toBe(true);
    expect(committed).toEqual(["ls -la"]);
  });

  it("supports single-line paste and disables suggestions on multi-line or control paste", () => {
    const t = new LineTracker();
    t.onInput("\x1b[200~cat /etc/os\x1b[201~");
    expect(t.activeLine).toBe("cat /etc/os");

    t.onInput("\x15");
    expect(t.activeLine).toBe("");

    // Multi-line bracketed paste turns suggestions off until next Enter/Ctrl-C
    t.onInput("\x1b[200~ls\necho hi\x1b[201~");
    expect(t.confident).toBe(false);
    expect(t.activeLine).toBe("");

    t.onInput("ls");
    expect(t.activeLine).toBe("");

    // Enter resets confidence for the next prompt without committing unknown lines
    t.onInput("\r");
    expect(t.confident).toBe(true);
    t.onInput("env");
    expect(t.activeLine).toBe("env");

    // Unbracketed multi-line paste also turns suggestions off
    t.onInput("foo\nbar");
    expect(t.confident).toBe(false);
    expect(t.activeLine).toBe("");
  });

  it("turns suggestions off on arrows, escape sequences, remote Tab, and binary input", () => {
    for (const seq of ["\x1b[A", "\x1b[B", "\x1b[C", "\x1b[D", "\x1b", "\x1bOH", "\t", "\x01"]) {
      const committed: string[] = [];
      const t = new LineTracker((cmd) => committed.push(cmd));
      t.onInput("ls");
      expect(t.activeLine).toBe("ls");
      t.onInput(seq);
      expect(t.confident, `sequence ${JSON.stringify(seq)}`).toBe(false);
      expect(t.activeLine).toBe("");
      // Further typing stays off and Enter does not commit uncertain line
      t.onInput(" -la");
      t.onInput("\r");
      expect(committed).toEqual([]);
      expect(t.confident).toBe(true);
    }

    const tBin = new LineTracker();
    tBin.onInput("ls");
    tBin.onBinary();
    expect(tBin.confident).toBe(false);
    expect(tBin.activeLine).toBe("");
  });

  it("suppresses suggestions in alternate screen and restores on normal screen return", () => {
    const t = new LineTracker();
    t.onInput("vi");
    t.onInput("\r");
    t.setAlternate(true);
    expect(t.activeLine).toBe("");
    t.onInput(":wq");
    expect(t.activeLine).toBe("");

    t.setAlternate(false);
    expect(t.confident).toBe(true);
    t.onInput("df");
    expect(t.activeLine).toBe("df");
  });

  it("handles dismiss and accept cleanly", () => {
    const committed: string[] = [];
    const t = new LineTracker((cmd) => committed.push(cmd));
    t.onInput("ls");
    t.dismiss();
    expect(t.activeLine).toBe("");
    // Typing another character clears dismissed
    t.onInput(" ");
    expect(t.activeLine).toBe("ls ");
    t.accept("-la");
    expect(t.activeLine).toBe("ls -la");
    t.onInput("\r");
    expect(committed).toEqual(["ls -la"]);
  });
});

describe("session history and matchSuggestion", () => {
  it("matches newest in-memory history first, then context built-ins, never persisting to web storage", () => {
    const getItem = vi.fn();
    const setItem = vi.fn();
    vi.stubGlobal("localStorage", { getItem, setItem });
    vi.stubGlobal("sessionStorage", { getItem, setItem });

    recordCommand("pod-a", "ls -l /var/log");
    recordCommand("pod-a", "ls -lh /etc");
    recordCommand("pod-b", "cat /etc/hosts");

    expect(historyForTarget("pod-a")).toEqual(["ls -lh /etc", "ls -l /var/log"]);
    expect(historyForTarget("pod-b")).toEqual(["cat /etc/hosts"]);

    // Newest history wins over older history and over built-in "ls -la"
    expect(matchSuggestion("ls", historyForTarget("pod-a"), builtinsForContext("container"))).toBe(" -lh /etc");
    // Built-in matches when no history matches
    expect(matchSuggestion("cat /et", historyForTarget("pod-a"), builtinsForContext("container"))).toBe("c/os-release");
    // Exact match or empty/whitespace yields no ghost
    expect(matchSuggestion("ls -lh /etc", historyForTarget("pod-a"), builtinsForContext("container"))).toBe("");
    expect(matchSuggestion("", historyForTarget("pod-a"), builtinsForContext("container"))).toBe("");
    expect(matchSuggestion("   ", historyForTarget("pod-a"), builtinsForContext("container"))).toBe("");

    // Node context includes node-specific commands
    expect(matchSuggestion("chr", [], NODE_SUGGESTIONS)).toBe("oot /host");
    expect(matchSuggestion("sys", [], NODE_SUGGESTIONS)).toBe("temctl status kubelet");
    expect(matchSuggestion("jour", [], NODE_SUGGESTIONS)).toBe("nalctl -u kubelet -f");
    expect(matchSuggestion("cri", [], NODE_SUGGESTIONS)).toBe("ctl ps");
    expect(CONTAINER_SUGGESTIONS).toContain("nslookup");
    // The ghost shows one step at a time
    expect(nextSegment("at /host/etc/os-release")).toBe("at");
    expect(nextSegment("c/kubernetes/manifests/kube-apiserver.yaml")).toBe("c");
    expect(nextSegment("/kubernetes/manifests/kube-apiserver.yaml")).toBe("/kubernetes");
    expect(nextSegment("ernetes/manifests")).toBe("ernetes");
    expect(nextSegment(" /etc/os-release")).toBe(" /etc");
    expect(nextSegment(" --kubeconfig /etc/kubernetes/admin.conf get nodes")).toBe(" --kubeconfig");
    expect(nextSegment("la")).toBe("la");
    expect(nextSegment("")).toBe("");
    // kubectl on a node needs the admin kubeconfig; the suggestion carries it
    expect(matchSuggestion("kube", [], NODE_SUGGESTIONS)).toBe("ctl --kubeconfig /etc/kubernetes/admin.conf get nodes");
    expect(matchSuggestion("kubectl --kubeconfig /etc/kubernetes/admin.conf get p", [], NODE_SUGGESTIONS)).toBe("ods -A");
    expect(matchSuggestion("kube", [], CONTAINER_SUGGESTIONS)).toBe("ctl get pods -A");
    for (const list of [CONTAINER_SUGGESTIONS, NODE_SUGGESTIONS]) expect(new Set(list).size).toBe(list.length);

    expect(getItem).not.toHaveBeenCalled();
    expect(setItem).not.toHaveBeenCalled();
  });
});

describe("bufferReadyForLine", () => {
  function makeBuffer(opts: {
    type?: "normal" | "alternate";
    cursorX: number;
    cursorY: number;
    baseY?: number;
    viewportY?: number;
    lines: { text: string; isWrapped?: boolean }[];
  }): BufferLike {
    return {
      type: opts.type ?? "normal",
      cursorX: opts.cursorX,
      cursorY: opts.cursorY,
      baseY: opts.baseY ?? 0,
      viewportY: opts.viewportY ?? opts.baseY ?? 0,
      getLine(y: number) {
        const l = opts.lines[y];
        if (!l) return undefined;
        return {
          isWrapped: !!l.isWrapped,
          translateToString(trimRight?: boolean, startColumn = 0, endColumn?: number) {
            const slice = l.text.slice(startColumn, endColumn);
            return trimRight ? slice.replace(/\s+$/, "") : slice;
          },
        };
      },
    };
  }

  it("verifies cursor at end of echoed line, normal buffer, bottom viewport, and wrapped lines", () => {
    // Normal echoed prompt + typed prefix
    const b1 = makeBuffer({ cursorX: 14, cursorY: 0, lines: [{ text: "root@web-0:/# ls" }] });
    expect(bufferReadyForLine(b1, 80, "ls")).toBe(false); // cursorX 14 -> "root@web-0:/# "
    const b2 = makeBuffer({ cursorX: 16, cursorY: 0, lines: [{ text: "root@web-0:/# ls" }] });
    expect(bufferReadyForLine(b2, 80, "ls")).toBe(true);

    // Non-space text after cursor -> cursor not at end of line
    const bMid = makeBuffer({ cursorX: 15, cursorY: 0, lines: [{ text: "root@web-0:/# ls" }] });
    expect(bufferReadyForLine(bMid, 80, "l")).toBe(false);

    // No-echo password prompt (echo never appeared)
    const bPw = makeBuffer({ cursorX: 10, cursorY: 0, lines: [{ text: "Password: " }] });
    expect(bufferReadyForLine(bPw, 80, "ls")).toBe(false);

    // Alternate screen or scrolled up -> false
    expect(bufferReadyForLine({ ...b2, type: "alternate" }, 80, "ls")).toBe(false);
    expect(bufferReadyForLine({ ...b2, baseY: 10, viewportY: 5 }, 80, "ls")).toBe(false);

    // Wrapped line continuation
    const bWrap = makeBuffer({
      cursorX: 3,
      cursorY: 1,
      lines: [
        { text: "root@web-0:/# cat /etc/", isWrapped: false },
        { text: "os-", isWrapped: true },
      ],
    });
    expect(bufferReadyForLine(bWrap, 40, "cat /etc/os-")).toBe(true);
  });
});
