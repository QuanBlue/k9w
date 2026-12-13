import { describe, expect, it } from "vitest";
import { buildShellCommand, POD_SHELL_SCRIPT } from "./shellCommand";

describe("buildShellCommand", () => {
  it("matches the golden POSIX sh wrapper argv with pod name passed as $1", () => {
    const cmd = buildShellCommand("web-0");
    expect(cmd).toEqual(["/bin/sh", "-c", POD_SHELL_SCRIPT, "k9w", "web-0"]);
    expect(cmd[2]).toContain("p='\\[\\033[01;32m\\]\\u@'\"${hb}\"'\\[\\033[00m\\]:\\[\\033[01;34m\\]\\w\\[\\033[00m\\]\\$ '");
    expect(cmd[2]).toContain("PROMPT_COMMAND=");
    expect(cmd[2]).toContain("*BusyBox*)");
    expect(cmd[2]).toContain('export PS1="${u}@${hn}:\\${PWD}${s} "');
  });

  it("never interpolates hostile pod names into the wrapper script", () => {
    const hostile = "pod$(touch /tmp/pwn)`id`;rm -rf /'\"\\";
    const cmd = buildShellCommand(hostile);
    expect(cmd[0]).toBe("/bin/sh");
    expect(cmd[1]).toBe("-c");
    expect(cmd[2]).toBe(POD_SHELL_SCRIPT);
    expect(cmd[2]).not.toContain(hostile);
    expect(cmd[2]).not.toContain("touch /tmp/pwn");
    expect(cmd[3]).toBe("k9w");
    expect(cmd[4]).toBe(hostile);
  });
});
