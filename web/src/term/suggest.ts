// Client-side terminal command suggestions: conservative line tracker,
// in-memory per-target history, built-in command lists, and buffer verification.
// Imported only inside the lazy xterm chunk so it never affects initial JS size.

export type SuggestContext = "container" | "node";

export const CONTAINER_SUGGESTIONS: readonly string[] = [
  "ls -la",
  "cat /etc/os-release",
  "env",
  "ps aux",
  "df -h",
  "ip a",
  "netstat -tulpn",
  "ss -tulpn",
  "nslookup",
  "curl -v",
  "wget -qO-",
  "top",
  "free -h",
  "id",
  "pwd",
  "kubectl get pods -A",
  "kubectl get nodes",
  "kubectl get svc -A",
  "kubectl describe pod",
  "kubectl logs -f",
  "uname -a",
  "hostname",
  "whoami",
  "cat /etc/resolv.conf",
  "cat /etc/hosts",
  "printenv",
  "mount",
  "dig",
  "ping -c 3",
  "nc -zv",
  "traceroute",
  "du -sh *",
  "find / -name",
  "grep -r",
  "tail -f",
  "less",
  "head -n 50",
  "openssl s_client -connect",
  "exit",
];

export const NODE_SUGGESTIONS: readonly string[] = [
  "chroot /host",
  "systemctl status kubelet",
  "journalctl -u kubelet -f",
  "crictl ps",
  "crictl logs",
  "cat /host/etc/os-release",
  "df -h",
  "ls -la /host",
  "ip a",
  "ps aux",
  "top",
  "kubectl --kubeconfig /etc/kubernetes/admin.conf get nodes",
  "kubectl --kubeconfig /etc/kubernetes/admin.conf get pods -A",
  "kubectl --kubeconfig /etc/kubernetes/admin.conf get events -A --sort-by=.lastTimestamp",
  "kubectl --kubeconfig /etc/kubernetes/admin.conf describe node",
  "systemctl restart kubelet",
  "systemctl status containerd",
  "systemctl list-units --failed",
  "journalctl -u containerd -f",
  "journalctl -xe",
  "crictl pods",
  "crictl images",
  "crictl inspect",
  "crictl stats",
  "ls /etc/kubernetes/manifests",
  "cat /etc/kubernetes/manifests/kube-apiserver.yaml",
  "cat /var/lib/kubelet/config.yaml",
  "ls /var/log/pods",
  "ls /var/log/containers",
  "free -h",
  "uptime",
  "uname -a",
  "lsblk",
  "du -sh /var/lib/containerd",
  "ss -tulpn",
  "ip route",
  "iptables -L -n -v",
  "dmesg -T | tail -50",
  "exit",
];

export function builtinsForContext(ctx: SuggestContext): readonly string[] {
  return ctx === "node" ? NODE_SUGGESTIONS : CONTAINER_SUGGESTIONS;
}

const MAX_HISTORY_PER_TARGET = 200;
const historyByTarget = new Map<string, string[]>();

/** Records a command in memory for targetKey (newest first, never persisted). */
export function recordCommand(targetKey: string, cmd: string): void {
  const trimmed = cmd.trim();
  if (!targetKey || !trimmed) return;
  const prev = historyByTarget.get(targetKey) ?? [];
  const next = [trimmed, ...prev.filter((c) => c !== trimmed)];
  if (next.length > MAX_HISTORY_PER_TARGET) next.length = MAX_HISTORY_PER_TARGET;
  historyByTarget.set(targetKey, next);
}

/** Returns recorded commands for targetKey, newest first. */
export function historyForTarget(targetKey: string): readonly string[] {
  return historyByTarget.get(targetKey) ?? [];
}

/** Clears all in-memory command history. */
export function clearShellHistory(): void {
  historyByTarget.clear();
}

/**
 * Cuts a suggestion down to its next step: leading spaces and slashes, then up to the next space
 * or slash. "c/os-release" -> "c", " /etc/os-release" -> " /etc", "/kubernetes/x" -> "/kubernetes".
 */
export function nextSegment(rest: string): string {
  const m = /^[ /]*[^ /]*/.exec(rest);
  return m ? m[0] : rest;
}

/** Returns the remaining characters to suggest for typed, or "" if none match. */
export function matchSuggestion(typed: string, history: readonly string[], builtins: readonly string[]): string {
  if (!typed || /^\s+$/.test(typed)) return "";
  for (const cand of history) {
    if (cand.startsWith(typed) && cand.length > typed.length) {
      return cand.slice(typed.length);
    }
  }
  for (const cand of builtins) {
    if (cand.startsWith(typed) && cand.length > typed.length) {
      return cand.slice(typed.length);
    }
  }
  return "";
}

const BRACKET_START = "\x1b[200~";
const BRACKET_END = "\x1b[201~";

/**
 * Conservatively tracks the current input line from user keystrokes sent to the pty.
 * Suggestions are suppressed whenever cursor position or line contents become uncertain
 * (arrows, escape sequences, remote Tab completion, control editing, multi-line paste,
 * or alternate screen apps such as vi/top/less).
 */
export class LineTracker {
  line = "";
  confident = true;
  dismissed = false;
  alternate = false;
  private readonly onCommit?: (cmd: string) => void;

  constructor(onCommit?: (cmd: string) => void) {
    this.onCommit = onCommit;
  }

  /** Returns the tracked line when confident, visible, and in normal screen; else "". */
  get activeLine(): string {
    return !this.alternate && this.confident && !this.dismissed ? this.line : "";
  }

  setAlternate(active: boolean): void {
    if (this.alternate === active) return;
    this.alternate = active;
    this.line = "";
    this.dismissed = false;
    // Leaving a full-screen app returns to a fresh prompt; entering one disables tracking.
    this.confident = !active;
  }

  dismiss(): void {
    this.dismissed = true;
  }

  accept(rest: string): void {
    if (this.alternate || !this.confident || !rest) return;
    this.line += rest;
    this.dismissed = false;
  }

  onBinary(): void {
    this.confident = false;
    this.dismissed = false;
  }

  onInput(data: string): void {
    if (this.alternate || !data) return;

    if (data.startsWith(BRACKET_START) && data.endsWith(BRACKET_END)) {
      this.handlePaste(data.slice(BRACKET_START.length, data.length - BRACKET_END.length));
      return;
    }

    if (data.includes("\x1b")) {
      this.confident = false;
      this.dismissed = false;
      return;
    }

    if (data.length > 1 && (data.includes("\r") || data.includes("\n"))) {
      this.line = "";
      this.confident = false;
      this.dismissed = false;
      return;
    }

    for (const ch of data) {
      if (ch === "\r" || ch === "\n") {
        const cmd = this.line.trim();
        if (this.confident && cmd) this.onCommit?.(cmd);
        this.line = "";
        this.confident = true;
        this.dismissed = false;
      } else if (ch === "\x03") {
        // Ctrl-C interrupts and gives a fresh prompt.
        this.line = "";
        this.confident = true;
        this.dismissed = false;
      } else if (ch === "\x15") {
        // Ctrl-U clears before the cursor; stay confident only if cursor was already at line end.
        this.line = "";
        this.dismissed = false;
      } else if (ch === "\x7f" || ch === "\b") {
        if (this.confident) {
          const chars = Array.from(this.line);
          chars.pop();
          this.line = chars.join("");
          this.dismissed = false;
        }
      } else if (ch === "\t" || ch < " ") {
        // Remote tab completion or readline control keys mutate the line out-of-band.
        this.confident = false;
        this.dismissed = false;
      } else if (this.confident) {
        this.line += ch;
        this.dismissed = false;
      }
    }
  }

  private handlePaste(text: string): void {
    if (!text) return;
    for (const ch of text) {
      if (ch === "\r" || ch === "\n" || ch === "\x1b" || ch < " " || ch === "\x7f") {
        this.line = "";
        this.confident = false;
        this.dismissed = false;
        return;
      }
    }
    if (this.confident) {
      this.line += text;
      this.dismissed = false;
    }
  }
}

export interface BufferLineLike {
  isWrapped: boolean;
  translateToString(trimRight?: boolean, startColumn?: number, endColumn?: number): string;
}

export interface BufferLike {
  type: "normal" | "alternate";
  cursorX: number;
  cursorY: number;
  baseY: number;
  viewportY: number;
  getLine(y: number): BufferLineLike | undefined;
}

/**
 * Verifies against xterm's buffer that the terminal is in the normal screen at the bottom
 * of scrollback, the cursor is at the end of the logical line, and the echoed text before
 * the cursor ends with typedLine (suppressing suggestions on no-echo prompts or output).
 */
export function bufferReadyForLine(buf: BufferLike, cols: number, typedLine: string): boolean {
  if (!typedLine || buf.type !== "normal" || buf.viewportY !== buf.baseY) return false;
  if (buf.cursorX < 0 || buf.cursorX >= cols) return false;

  const absY = buf.baseY + buf.cursorY;
  const cur = buf.getLine(absY);
  if (!cur) return false;
  if (cur.translateToString(true, buf.cursorX).length > 0) return false;

  const next = buf.getLine(absY + 1);
  if (next?.isWrapped && next.translateToString(true).length > 0) return false;

  let y = absY;
  const parts: string[] = [cur.translateToString(false, 0, buf.cursorX)];
  while (y > 0 && buf.getLine(y)?.isWrapped) {
    y--;
    const prev = buf.getLine(y);
    if (!prev) break;
    parts.unshift(prev.translateToString(false));
  }
  return parts.join("").endsWith(typedLine);
}
