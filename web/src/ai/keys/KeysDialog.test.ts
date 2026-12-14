import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { setCsrfToken } from "../../api";
import { createComponent, createNode, findAll, render, textOf, type Node } from "../../test/renderer";
import KeysDialog from "./KeysDialog";

function patchDom(root: Node) {
  const walk = (n: Node): Node[] => [n, ...n.kids.flatMap(walk)];
  for (const n of walk(root)) {
    (n as any).querySelector = () => null;
    if (n.tag === "input" && (n as any).value === undefined) (n as any).value = "";
  }
}

describe("KeysDialog", () => {
  beforeEach(() => {
    setCsrfToken("csrf-1");
    vi.stubGlobal("document", {
      activeElement: null,
      addEventListener: vi.fn(),
      removeEventListener: vi.fn(),
    });
    vi.stubGlobal("window", {
      addEventListener: vi.fn(),
      removeEventListener: vi.fn(),
    });
  });
  afterEach(() => {
    setCsrfToken("");
    vi.unstubAllGlobals();
  });

  it("loads providers, saves valid/invalid/failing keys, deletes own key, and reports changed on close", async () => {
    let providers = [
      { id: "openai", label: "OpenAI", type: "openai", allowUserKeys: true, hasOwnKey: false, hasSharedKey: true },
      { id: "shared", label: "SharedOnly", type: "openai", allowUserKeys: false, hasOwnKey: false, hasSharedKey: true },
    ];
    let putFail = false;
    let delFail = false;
    vi.stubGlobal("fetch", async (url: string, init?: RequestInit) => {
      const m = init?.method ?? "GET";
      if (m === "GET" && url.includes("/api/ai/keys")) return new Response(JSON.stringify({ providers }), { status: 200 });
      if (m === "PUT") {
        if (putFail) return new Response(JSON.stringify({ error: { code: "bad", message: "save failed" } }), { status: 400 });
        providers = providers.map((p) => (p.id === "openai" ? { ...p, hasOwnKey: true } : p));
        return new Response("{}", { status: 200 });
      }
      if (m === "DELETE") {
        if (delFail) return new Response(JSON.stringify({ error: { code: "bad", message: "delete failed" } }), { status: 500 });
        providers = providers.map((p) => (p.id === "openai" ? { ...p, hasOwnKey: false } : p));
        return new Response("{}", { status: 200 });
      }
      return new Response("{}", { status: 200 });
    });

    const onClose = vi.fn();
    const root = createNode("root");
    const dispose = render(() => createComponent(KeysDialog as any, { onClose }) as any, root);
    patchDom(root);

    await vi.waitFor(() => expect(textOf(root)).toContain("OpenAI"));
    patchDom(root);

    const forms = findAll(root, "form");
    expect(forms).toHaveLength(2);
    const input = findAll(forms[0]!, "input")[0]! as any;

    // 1) empty key -> shows validation problem
    input.value = "   ";
    forms[0]!.props.onSubmit({ preventDefault: vi.fn() });
    await vi.waitFor(() => expect(textOf(forms[0]!)).toContain("enter the key"));

    // 2) valid key -> server error
    putFail = true;
    input.value = "sk-bad";
    forms[0]!.props.onSubmit({ preventDefault: vi.fn() });
    await vi.waitFor(() => expect(textOf(forms[0]!)).toContain("save failed"));
    expect(input.value).toBe("");

    // 3) valid key -> success, reloads list, shows Delete button (and ignores concurrent submit while busy)
    putFail = false;
    let releasePut: (() => void) | null = null;
    const origFetch = globalThis.fetch;
    vi.stubGlobal("fetch", async (url: string, init?: RequestInit) => {
      if (init?.method === "PUT" && !releasePut) {
        await new Promise<void>((r) => (releasePut = r));
      }
      return origFetch(url, init);
    });
    input.value = "sk-good";
    forms[0]!.props.onSubmit({ preventDefault: vi.fn() });
    // Concurrent submit while busy() is non-empty is ignored
    forms[0]!.props.onSubmit({ preventDefault: vi.fn() });
    await vi.waitFor(() => expect(releasePut).not.toBeNull());
    releasePut!();
    vi.stubGlobal("fetch", origFetch);
    await vi.waitFor(() => expect(textOf(root)).toContain("key saved"));
    await vi.waitFor(() => expect(textOf(root)).toContain("••••••••••••"));
    expect(findAll(root, "input").some((n) => n.props.id === "aikey-openai")).toBe(false);
    // Edit -> Cancel toggles back to masked view; Edit reveals input again
    findAll(root, "button").find((b) => b.props.class === "btn aikeys-edit")!.props.onClick();
    expect(findAll(root, "input").some((n) => n.props.id === "aikey-openai")).toBe(true);
    findAll(root, "button").find((b) => b.props.class === "btn btn-dim aikeys-cancel")!.props.onClick();
    expect(findAll(root, "input").some((n) => n.props.id === "aikey-openai")).toBe(false);
    await vi.waitFor(() => expect(findAll(root, "button").some((b) => textOf(b).includes("Delete"))).toBe(true));

    // 4) delete failure
    delFail = true;
    const delBtn = () => findAll(root, "button").find((b) => textOf(b).includes("Delete"))!;
    delBtn().props.onClick();
    await vi.waitFor(() => expect(textOf(root)).toContain("delete failed"));

    // 5) delete success from inside Edit mode (and ignores concurrent delete while busy)
    findAll(root, "button").find((b) => b.props.class === "btn aikeys-edit")!.props.onClick();
    expect(findAll(root, "input").some((n) => n.props.id === "aikey-openai")).toBe(true);
    delFail = false;
    let releaseDel: (() => void) | null = null;
    vi.stubGlobal("fetch", async (url: string, init?: RequestInit) => {
      if (init?.method === "DELETE" && !releaseDel) {
        await new Promise<void>((r) => (releaseDel = r));
      }
      return origFetch(url, init);
    });
    delBtn().props.onClick();
    delBtn().props.onClick();
    await vi.waitFor(() => expect(releaseDel).not.toBeNull());
    releaseDel!();
    vi.stubGlobal("fetch", origFetch);
    await vi.waitFor(() => expect(textOf(root)).toContain("key deleted"));

    // 6) submitting shared-only form is a no-op
    findAll(root, "form")[1]!.props.onSubmit({ preventDefault: vi.fn() });

    // 7) close button passes changed = true
    const closeBtn = findAll(root, "button").find((b) => textOf(b).includes("Close"))!;
    closeBtn.props.onClick();
    expect(onClose).toHaveBeenCalledWith(true);
    // Modal backdrop mousedown calls onCancel -> onClose(true)
    const modal = findAll(root, "div").find((d) => "data-modal" in d.props)!;
    modal.props.onMouseDown({ target: modal, preventDefault: vi.fn() });
    expect(onClose).toHaveBeenCalledTimes(2);
    dispose();
  });

  it("sends the results of the key calls to the toast when it has one", async () => {
    let putFail = true;
    vi.stubGlobal("fetch", async (url: string, init?: RequestInit) => {
      const m = init?.method ?? "GET";
      if (m === "GET" && url.includes("/api/ai/keys")) {
        return new Response(JSON.stringify({ providers: [{ id: "openai", label: "OpenAI", type: "openai", allowUserKeys: true, hasOwnKey: false, hasSharedKey: true }] }), { status: 200 });
      }
      if (m === "PUT" && putFail) return new Response(JSON.stringify({ error: { code: "bad", message: "save failed" } }), { status: 400 });
      return new Response("{}", { status: 200 });
    });
    const onFlash = vi.fn();
    const root = createNode("root");
    const dispose = render(() => createComponent(KeysDialog as any, { onClose: vi.fn(), onFlash }) as any, root);
    patchDom(root);
    await vi.waitFor(() => expect(textOf(root)).toContain("OpenAI"));
    patchDom(root);
    const form = findAll(root, "form")[0]!;
    const input = findAll(form, "input")[0]! as any;

    input.value = "   ";
    form.props.onSubmit({ preventDefault: vi.fn() });
    await vi.waitFor(() => expect(onFlash).toHaveBeenLastCalledWith("OpenAI: enter the key", "warn"));
    input.value = "sk-bad";
    form.props.onSubmit({ preventDefault: vi.fn() });
    await vi.waitFor(() => expect(onFlash).toHaveBeenLastCalledWith(expect.stringMatching(/^OpenAI: .*save failed/), "err"));
    putFail = false;
    input.value = "sk-good";
    form.props.onSubmit({ preventDefault: vi.fn() });
    await vi.waitFor(() => expect(onFlash).toHaveBeenLastCalledWith("OpenAI: key saved", "ok"));
    expect(textOf(root)).not.toContain("key saved");
    expect(JSON.stringify(onFlash.mock.calls)).not.toContain("sk-");
    dispose();
  });

  it("shows load error and empty user-keys message", async () => {
    // load error
    vi.stubGlobal("fetch", async () => new Response(JSON.stringify({ error: { code: "err", message: "cannot load" } }), { status: 500 }));
    const onClose = vi.fn();
    const root = createNode("root");
    const d1 = render(() => createComponent(KeysDialog as any, { onClose }) as any, root);
    patchDom(root);
    await vi.waitFor(() => expect(textOf(root)).toContain("cannot load"));
    d1();

    // no providers allow user keys
    vi.stubGlobal("fetch", async () =>
      new Response(JSON.stringify({ providers: [{ id: "s", label: "S", type: "openai", allowUserKeys: false, hasOwnKey: false, hasSharedKey: true }] }), { status: 200 }),
    );
    const root2 = createNode("root");
    const d2 = render(() => createComponent(KeysDialog as any, { onClose }) as any, root2);
    patchDom(root2);
    await vi.waitFor(() => expect(textOf(root2)).toContain("No provider on this server lets you add your own key"));
    d2();
  });
});
