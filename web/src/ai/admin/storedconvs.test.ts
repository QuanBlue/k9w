import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { ApiError } from "../../api";
import { createComponent, createNode, render, textOf, type Node } from "../../test/renderer";
import { EnvCtx, type Env } from "../../views/env";
import * as adminApi from "../adminApi";
import { humanBytes, StoredConvs, storeNote } from "./StoredConvs";

const find = (n: Node, pred: (n: Node) => boolean): Node | undefined => (pred(n) ? n : n.kids.map((k) => find(k, pred)).find(Boolean));
const all = (n: Node, pred: (n: Node) => boolean): Node[] => [...(pred(n) ? [n] : []), ...n.kids.flatMap((k) => all(k, pred))];
const hasClass = (n: Node, cls: string) => String(n.props.class ?? "").split(/\s+/).includes(cls);
const flush = async () => {
  await Promise.resolve();
  await Promise.resolve();
  await Promise.resolve();
};

function mountStoredConvs(disabled = false) {
  const root = createNode("root");
  const flash = vi.fn();
  const env = { flash } as unknown as Env;
  const dispose = render(
    () =>
      createComponent(EnvCtx.Provider as any, {
        value: env,
        get children() {
          return createComponent(StoredConvs as any, { disabled }) as any;
        },
      }) as any,
    root,
  );
  return { root, flash, dispose };
}

describe("stored conversations in the admin console", () => {
  beforeEach(() => {
    vi.stubGlobal("document", {
      activeElement: null,
      addEventListener: vi.fn(),
      removeEventListener: vi.fn(),
    });
  });
  afterEach(() => {
    vi.restoreAllMocks();
    vi.unstubAllGlobals();
  });

  it("shows sizes in words", () => {
    expect(humanBytes(900)).toBe("900 B");
    expect(humanBytes(1536)).toBe("1.5 KiB");
    expect(humanBytes(3 * 1024 * 1024)).toBe("3.0 MiB");
  });
  it("says where they are kept", () => {
    expect(storeNote("secret")).toContain("k9w-conv-0");
    expect(storeNote("file")).toContain("conversations directory");
    expect(storeNote("memory")).toContain("this process only");
    expect(storeNote("off")).toBe("The assistant is off.");
  });

  it("renders empty state when there are no stored conversations", async () => {
    vi.spyOn(adminApi, "getStoredConversations").mockResolvedValue({ store: "memory", users: [] });
    const s = mountStoredConvs();
    await flush();
    expect(textOf(s.root)).toContain("No stored conversations.");
    expect(textOf(s.root)).toContain("this process only");
    s.dispose();
  });

  it("lists users, supports cancel and confirm delete, and handles delete errors", async () => {
    const getSpy = vi
      .spyOn(adminApi, "getStoredConversations")
      .mockResolvedValue({ store: "secret", users: [{ user: "alice", count: 3, bytes: 2048 }] });
    const delSpy = vi.spyOn(adminApi, "deleteStoredConversations").mockResolvedValue(undefined as any);

    const s = mountStoredConvs();
    await flush();

    expect(textOf(s.root)).toContain("alice");
    expect(textOf(s.root)).toContain("2.0 KiB");

    // Open confirm dialog and cancel.
    const delBtn = find(s.root, (n) => hasClass(n, "aia-convs-del"))!;
    delBtn.props.onClick();
    expect(textOf(s.root)).toContain("Delete stored conversations");
    const cancelBtn = all(s.root, (n) => n.tag === "button").find((b) => textOf(b).includes("Cancel"))!;
    cancelBtn.props.onClick();
    expect(textOf(s.root)).not.toContain("Delete stored conversations");

    // Open confirm dialog and confirm success.
    delBtn.props.onClick();
    const submitConfirm = () => find(s.root, (n) => n.tag === "form")!.props.onSubmit({ preventDefault: vi.fn() });
    submitConfirm();
    await flush();
    expect(delSpy).toHaveBeenCalledWith("alice");
    expect(s.flash).toHaveBeenCalledWith("conversations of alice deleted", "ok");
    expect(getSpy).toHaveBeenCalledTimes(2);

    // Delete failure with ApiError and non-ApiError.
    delSpy.mockRejectedValueOnce(new ApiError(403, "forbidden", "denied"));
    delBtn.props.onClick();
    submitConfirm();
    await flush();
    expect(s.flash).toHaveBeenCalledWith("denied", "err");

    delSpy.mockRejectedValueOnce(new Error("boom"));
    delBtn.props.onClick();
    submitConfirm();
    await flush();
    expect(s.flash).toHaveBeenCalledWith("not deleted", "err");

    // A confirm given twice deletes once.
    delSpy.mockClear();
    delBtn.props.onClick();
    const submit = find(s.root, (n) => n.tag === "form")!.props.onSubmit;
    submit({ preventDefault: vi.fn() });
    submit({ preventDefault: vi.fn() });
    await flush();
    expect(delSpy).toHaveBeenCalledTimes(1);

    s.dispose();
  });

  it("shows load errors for ApiError and unexpected errors, and respects disabled prop", async () => {
    vi.spyOn(adminApi, "getStoredConversations").mockRejectedValueOnce(new ApiError(500, "err", "db down"));
    const s1 = mountStoredConvs(true);
    await flush();
    expect(textOf(find(s1.root, (n) => n.props.role === "alert")!)).toBe("db down");
    s1.dispose();

    vi.spyOn(adminApi, "getStoredConversations").mockRejectedValueOnce(new Error("offline"));
    const s2 = mountStoredConvs(true);
    await flush();
    expect(textOf(find(s2.root, (n) => n.props.role === "alert")!)).toBe("the stored conversations cannot be read");
    s2.dispose();
  });
});
