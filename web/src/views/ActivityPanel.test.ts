import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { createComponent, createNode, findAll, render, textOf } from "../test/renderer";
import { noteServerTimezone, setPersonalTimezone } from "../timezone";
import ActivityPanel from "./ActivityPanel";

const flush = () => new Promise<void>((r) => setImmediate(r));

function jsonRes(body: unknown, status = 200) {
  return new Response(JSON.stringify(body), { status, headers: { "Content-Type": "application/json" } });
}

describe("ActivityPanel", () => {
  beforeEach(() => {
    const store = new Map<string, string>();
    vi.stubGlobal("localStorage", {
      getItem: (k: string) => store.get(k) ?? null,
      setItem: (k: string, v: string) => store.set(k, v),
      removeItem: (k: string) => store.delete(k),
    });
    vi.stubGlobal("document", {
      activeElement: null,
      getElementById: () => null,
      querySelector: () => null,
      querySelectorAll: () => [],
      addEventListener: vi.fn(),
      removeEventListener: vi.fn(),
    });
    noteServerTimezone("UTC");
    setPersonalTimezone("");
  });

  afterEach(() => {
    noteServerTimezone("");
    setPersonalTimezone("");
    vi.unstubAllGlobals();
    vi.restoreAllMocks();
  });

  it("renders events, pod memory note, 2FA login label, admin actor without IP, filters, Load more and timezone updates", async () => {
    const calls: string[] = [];
    vi.stubGlobal(
      "fetch",
      vi.fn(async (url: string) => {
        const u = String(url);
        calls.push(u);
        if (u.includes("/api/auth/webauthn/credentials")) {
          return jsonRes({ available: true, reason: "", rpId: "k9w.local", max: 10, totp: true, recoveryCodes: 8, credentials: [] });
        }
        if (u.includes("before=")) {
          return jsonRes({
            source: "memory",
            since: "2026-06-15T08:00:00Z",
            more: false,
            events: [
              {
                time: "2026-06-15T09:00:00Z",
                user: "alice",
                sourceIP: "203.0.113.10",
                action: "apply",
                resource: "deployments",
                namespace: "prod",
                name: "api",
                outcome: "success",
              },
            ],
          });
        }
        return jsonRes({
          source: "memory",
          since: "2026-06-15T08:00:00Z",
          more: true,
          events: [
            {
              time: "2026-06-15T12:00:00Z",
              user: "alice",
              sourceIP: "203.0.113.10",
              action: "totp_verify",
              resource: "auth",
              outcome: "success",
            },
            {
              time: "2026-06-15T11:59:55Z",
              user: "alice",
              sourceIP: "203.0.113.10",
              action: "login",
              resource: "auth",
              outcome: "success",
            },
            {
              time: "2026-06-15T11:00:00Z",
              user: "superadmin",
              sourceIP: "198.51.100.99",
              action: "user_reset_2fa",
              resource: "users",
              name: "alice",
              outcome: "success",
              detail: "secret-admin-detail",
            },
          ],
        });
      }),
    );

    const root = createNode("root");
    const dispose = render(() => createComponent(ActivityPanel as any, { username: "alice" }) as any, root);
    await vi.waitFor(() => expect(textOf(root)).toContain("Signed in (authenticator)"));

    // Only limit param on first call
    const firstActCall = calls.find((u) => u.includes("/api/auth/activity"))!;
    expect(firstActCall).toBe("/api/auth/activity?limit=200");

    // Memory note, 2FA password step not called "Signed in", admin actor shows name and NO IP/detail
    const txt = textOf(root);
    expect(txt).toContain("Showing only what this k9w pod has kept since 2026-06-15 08:00:00.");
    expect(txt).toContain("Password check (2FA required)");
    expect(txt).toContain("by superadmin");
    expect(txt).not.toContain("198.51.100.99");
    expect(txt).not.toContain("secret-admin-detail");
    expect(txt).toContain("2026-06-15 12:00:00");

    // Timezone change re-renders times immediately in the open view
    setPersonalTimezone("Asia/Tokyo");
    expect(textOf(root)).toContain("2026-06-15 21:00:00");
    expect(textOf(root)).toContain("kept since 2026-06-15 17:00:00.");

    // Keyboard navigation + Enter opens detail modal on admin row without leaking IP or detail
    const listBox = findAll(root, "div").find((d) => d.props.class === "prof-act-list")!;
    const key = (k: string) =>
      listBox.props["on:keydown"]({ key: k, ctrlKey: false, metaKey: false, altKey: false, preventDefault: vi.fn(), stopPropagation: vi.fn() });
    key("j");
    key("j");
    key("Enter");
    expect(textOf(root)).toContain("Activity details");
    expect(textOf(root)).toContain("by superadmin");
    expect(textOf(root)).not.toContain("198.51.100.99");
    expect(textOf(root)).not.toContain("secret-admin-detail");
    findAll(root, "button")
      .find((b) => textOf(b).includes("Close"))!
      .props.onClick();
    await flush();

    // Filter to Changes: hides all 3 loaded security events and honestly explains older events exist
    findAll(root, "button")
      .find((b) => textOf(b) === "Changes")!
      .props.onClick();
    expect(textOf(root)).toContain("No matching events in the 3 loaded so far. Older events exist");

    // Clicking Load more requests before=<oldest loaded time> and reveals the older change event
    findAll(root, "button")
      .find((b) => textOf(b).includes("Load more"))!
      .props.onClick();
    await vi.waitFor(() => expect(textOf(root)).toContain("Applied manifest"));
    const secondActCall = calls.filter((u) => u.includes("/api/auth/activity"))[1]!;
    expect(secondActCall).toBe("/api/auth/activity?limit=200&before=2026-06-15T11%3A00%3A00Z");
    expect(textOf(root)).toContain("deployments prod/api");

    dispose();
  });

  it("shows a clean notice on 501 audit_unavailable", async () => {
    vi.stubGlobal(
      "fetch",
      vi.fn(async (url: string) => {
        if (String(url).includes("/api/auth/activity")) {
          return jsonRes({ error: { code: "audit_unavailable", message: "activity log is not kept on this server" } }, 501);
        }
        return jsonRes({ available: true, reason: "", rpId: "k9w.local", max: 10, totp: true, recoveryCodes: 10, credentials: [] });
      }),
    );

    const root = createNode("root");
    const dispose = render(() => createComponent(ActivityPanel as any, { username: "alice" }) as any, root);
    await vi.waitFor(() => expect(textOf(root)).toContain("not kept on this server"));
    expect(findAll(root, "table")).toHaveLength(0);
    dispose();
  });
});
