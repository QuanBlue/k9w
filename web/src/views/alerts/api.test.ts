// The Alerts section's calls: their paths, methods and bodies.
import { beforeEach, describe, expect, it, vi } from "vitest";

const h = vi.hoisted(() => ({ calls: [] as [string, unknown][] }));
vi.mock("../../api", () => ({
  request: async (path: string, o?: unknown) => {
    h.calls.push([path, o]);
    return { path };
  },
}));

import { deleteAlertToken, getAlerts, newLinkCode, putAlertSettings, putAlertToken, sendTest, setAlertsEnabled, unlinkGroup, type AlertSettings } from "./api";

beforeEach(() => (h.calls.length = 0));

describe("alerts api", () => {
  it("calls each endpoint with its method and body", async () => {
    const s = { repeatHours: 4 } as AlertSettings;
    await getAlerts();
    await getAlerts({ background: true });
    await setAlertsEnabled(true);
    await putAlertToken("123456:ABC-token");
    await deleteAlertToken();
    await putAlertSettings(s);
    await newLinkCode();
    await unlinkGroup();
    await sendTest();
    expect(h.calls).toEqual([
      ["/api/admin/alerts", {}],
      ["/api/admin/alerts", { background: true }],
      ["/api/admin/alerts/enabled", { method: "PUT", body: { enabled: true } }],
      ["/api/admin/alerts/token", { method: "PUT", body: { token: "123456:ABC-token" } }],
      ["/api/admin/alerts/token", { method: "DELETE" }],
      ["/api/admin/alerts/settings", { method: "PUT", body: s }],
      ["/api/admin/alerts/link-code", { method: "POST", body: {} }],
      ["/api/admin/alerts/link", { method: "DELETE" }],
      ["/api/admin/alerts/test", { method: "POST", body: {} }],
    ]);
  });
});
