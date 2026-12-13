/**
 * POSIX sh wrapper for pod shells (`s` on a pod/container).
 *
 * Sets an Ubuntu-style colored prompt (`user@host:cwd$ `, `#` for root, bold green
 * user@host, bold blue cwd) using the pod name passed as `$1` so cluster strings
 * are never interpolated into the shell script.
 *
 * Bash rc handling trade-off: instead of `bash --norc -i` (which skips aliases and
 * PATH setup in `/etc/bash.bashrc` and `~/.bashrc`), we start `bash -i` normally and
 * restore `PS1` from `K9W_PS1` via `PROMPT_COMMAND` before the first prompt, then
 * unset both helper variables. If a container's rc file overwrites `PROMPT_COMMAND`
 * itself, the container's prompt will take precedence. For `/bin/sh`, `ENV` is unset
 * so shinit files cannot clobber `PS1`; BusyBox ash receives the fancy ANSI prompt,
 * and shells without escape expansion (e.g. dash) fall back to a plain readable prompt.
 */
export const POD_SHELL_SCRIPT = [
  "h=${1:-}",
  "case $h in *[!A-Za-z0-9._-]*) h=$(printf '%s' \"$h\" | tr -cd 'A-Za-z0-9._-' 2>/dev/null) || h='' ;; esac",
  'hb=$h; [ -n "$hb" ] || hb="\\h"',
  "p='\\[\\033[01;32m\\]\\u@'\"${hb}\"'\\[\\033[00m\\]:\\[\\033[01;34m\\]\\w\\[\\033[00m\\]\\$ '",
  "if command -v bash >/dev/null 2>&1; then",
  '  export PS1="$p" K9W_PS1="$p" PROMPT_COMMAND=\'[ "${K9W_P:-}" = "$$" ] || { K9W_P=$$; PS1="$K9W_PS1"; alias ls >/dev/null 2>&1 || { command ls --color=auto -d / >/dev/null 2>&1 && alias ls="ls --color=auto"; }; alias ll >/dev/null 2>&1 || alias ll="ls -alF"; }\'',
  "  exec bash -i",
  "fi",
  "unset ENV",
  'if [ -n "${BASH_VERSION:-}" ]; then',
  '  export PS1="$p" K9W_PS1="$p" PROMPT_COMMAND=\'[ "${K9W_P:-}" = "$$" ] || { K9W_P=$$; PS1="$K9W_PS1"; alias ls >/dev/null 2>&1 || { command ls --color=auto -d / >/dev/null 2>&1 && alias ls="ls --color=auto"; }; alias ll >/dev/null 2>&1 || alias ll="ls -alF"; }\'',
  "  exec /bin/sh -i",
  "fi",
  "case $(/bin/sh --help 2>&1 || true) in",
  '  *BusyBox*) export PS1="$p" ;;',
  "  *)",
  "    u=$(id -un 2>/dev/null || printf '%s' \"${USER:-user}\")",
  "    case $u in *[!A-Za-z0-9._-]*) u=user ;; esac",
  '    s="$"; [ "$(id -u 2>/dev/null)" = 0 ] && s="#"',
  "    hn=${h:-$(hostname 2>/dev/null || printf k9w)}",
  "    case $hn in *[!A-Za-z0-9._-]*) hn=k9w ;; esac",
  '    export PS1="${u}@${hn}:\\${PWD}${s} "',
  "    ;;",
  "esac",
  "exec /bin/sh -i",
].join("\n");

/** Builds the argv for a pod shell exec with `host` (pod name) passed as `$1`. */
export function buildShellCommand(host: string): string[] {
  return ["/bin/sh", "-c", POD_SHELL_SCRIPT, "k9w", host];
}
