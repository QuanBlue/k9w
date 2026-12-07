import { describe, expect, it, vi } from "vitest";
import { createComponent, createNode, render } from "../test/renderer";
import { EnvCtx, scopeOf, useEnv, wireNs, type Env } from "./env";
import { goneText, useGone } from "./gone";
import { hasSecondFactor, userStatus } from "./userStatus";
import type { AdminUser } from "../api";
import type { ResourceInfo } from "../resources";
import type { TableFrame } from "../ws/protocol";

describe("env helpers", () => {
  it("throws when EnvCtx is missing and returns value when provided", () => {
    const root = createNode("root");
    expect(() =>
      render(() => {
        useEnv();
        return createNode("div");
      }, root),
    ).toThrow("EnvCtx missing");

    const env = { flash: vi.fn() } as unknown as Env;
    let got: Env | undefined;
    const dispose = render(
      () =>
        createComponent(EnvCtx.Provider as any, {
          value: env,
          get children() {
            got = useEnv();
            return null;
          },
        }) as any,
      root,
    );
    expect(got).toBe(env);
    dispose();
  });

  it("maps namespace segments for wire and title scope", () => {
    expect(wireNs("_all")).toBe("");
    expect(wireNs("_")).toBe("");
    expect(wireNs("default")).toBe("default");

    expect(scopeOf("_all")).toBe("all");
    expect(scopeOf("_")).toBeUndefined();
    expect(scopeOf("kube-system")).toBe("kube-system");
  });
});

describe("gone helpers", () => {
  it("formats goneText for deleted and replaced", () => {
    expect(goneText("deleted", "Pod web-0")).toBe("Pod web-0 was deleted.");
    expect(goneText("replaced", "Pod web-0")).toBe("Pod web-0 was deleted and created again: this view is of the old one.");
  });

  it("useGone subscribes when enabled and skips when disabled", () => {
    const unsub = vi.fn();
    let onFrame: ((f: TableFrame) => void) | undefined;
    const subscribe = vi.fn((_gvr: string, _ns: string, cb: (f: TableFrame) => void) => {
      onFrame = cb;
      return unsub;
    });
    const env = { ws: { subscribe } } as unknown as Env;
    const res = { gvr: "/v1/pods" } as ResourceInfo;
    const root = createNode("root");

    let g1: (() => string) | undefined;
    const d1 = render(() => {
      g1 = useGone(env, res, "default", "web-0", false);
      return createNode("div");
    }, root);
    expect(subscribe).not.toHaveBeenCalled();
    expect(g1!()).toBe("");
    d1();

    let g2: (() => string) | undefined;
    const d2 = render(() => {
      g2 = useGone(env, res, "default", "web-0", true);
      return createNode("div");
    }, root);
    expect(subscribe).toHaveBeenCalledWith("/v1/pods", "default", expect.any(Function), { fieldSelector: "metadata.name=web-0" });
    onFrame!({ id: "1", t: "rows", rows: [{ uid: "u1", ns: "default", name: "web-0", cells: [] }] });
    expect(g2!()).toBe("");
    onFrame!({ id: "1", t: "diff", del: ["u1"] });
    expect(g2!()).toBe("deleted");
    d2();
    expect(unsub).toHaveBeenCalled();
  });
});

describe("userStatus", () => {
  const base: AdminUser = { username: "alice", groups: [], totp: false, passkeys: 0, recoveryCodes: 0, disabled: false };

  it("handles passkeys undefined, link pending/expired, and suspectPasskeys", () => {
    const noPk = { ...base, passkeys: undefined } as unknown as AdminUser;
    expect(hasSecondFactor(noPk)).toBe(false);
    expect(userStatus(noPk)).toBe("Pending 2FA");

    const now = Date.parse("2026-12-05T12:00:00Z");
    expect(userStatus({ ...base, linkExpiresAt: "2026-12-05T13:00:00Z" }, now)).toBe("Link pending");
    expect(userStatus({ ...base, linkExpiresAt: "2026-12-05T11:00:00Z" }, now)).toBe("Link expired");
    expect(userStatus({ ...base, totp: true, suspectPasskeys: 1 }, now)).toBe("Active, passkey disabled");
    expect(userStatus({ ...base, totp: false, suspectPasskeys: 1 }, now)).toBe("Pending 2FA, passkey disabled");
  });
});
