import { describe, expect, it } from "vitest";
import { shellErrorText, streamErrorText } from "./errors";

describe("stream errors", () => {
  it("drops the status number and keeps the reason", () => {
    expect(streamErrorText(400, 'container "a" in pod "b" is waiting to start: ContainerCreating')).toBe('container "a" in pod "b" is waiting to start: ContainerCreating');
    expect(streamErrorText(403, 'pods "b" is forbidden')).toBe('refused by Kubernetes (403): pods "b" is forbidden');
    expect(streamErrorText(502, "")).toBe("error 502");
    expect(streamErrorText(0, "")).toBe("unknown error");
  });
  it("says a container is not running in plain words", () => {
    expect(shellErrorText(502, 'exec failed: unable to upgrade connection: container not found ("main")')).toBe("cannot open a shell: the container is not running");
    expect(shellErrorText(400, "cannot exec into a container in a completed pod; current phase is Succeeded")).toBe("cannot open a shell: the container is not running");
    expect(shellErrorText(502, "exec failed: boom")).toBe("session ended: boom");
  });
});
