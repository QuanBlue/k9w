// Per-cluster Alerts API calls: paths, methods, bodies, and helpers.
import { beforeEach, describe, expect, it, vi } from "vitest";

const h = vi.hoisted(() => ({ calls: [] as [string, unknown][] }));
vi.mock("../../api", () => ({
  request: async (path: string, o?: unknown) => {
    h.calls.push([path, o]);
    return { path };
  },
}));

import {
  defaultRule,
  deleteClusterAlertToken,
  deleteClusterMattermost,
  getClusterAlerts,
  KINDS,
  listAlertsOverview,
  muteClusterAlert,
  newClusterLinkCode,
  parseList,
  putClusterAlertChannels,
  putClusterAlertSettings,
  putClusterAlertToken,
  putClusterMattermost,
  sendClusterAlertTest,
  setClusterAlertsEnabled,
  testClusterAlertToken,
  testClusterMattermost,
  unlinkClusterGroup,
  unmuteClusterAlert,
  type AlertSettingsPatch,
} from "./api";

beforeEach(() => (h.calls.length = 0));

describe("alerts api", () => {
  it("sends mute and unmute to the cluster's mutes endpoint", async () => {
    const object = { kind: "crashloop", namespace: "web", name: "api" } as const;
    const mute = { ...object, duration: "resolved" } as const;
    await muteClusterAlert("prod/a", mute);
    await unmuteClusterAlert("prod/a", object);
    expect(h.calls).toEqual([
      ["/api/admin/clusters/prod%2Fa/alerts/mutes", { method: "POST", body: mute }],
      ["/api/admin/clusters/prod%2Fa/alerts/mutes", { method: "DELETE", body: object }],
    ]);
  });

  it("calls overview and every per-cluster endpoint with its method and body", async () => {
    const s: AlertSettingsPatch = { repeatHours: 4, maxPerHour: 15 };
    await listAlertsOverview();
    await listAlertsOverview({ background: true });
    await getClusterAlerts("default");
    await getClusterAlerts("prod/a", { background: true });
    await setClusterAlertsEnabled("prod", true);
    await putClusterAlertToken("prod", "123456:ABC-token");
    await testClusterAlertToken("prod", "123456:ABC-token");
    await deleteClusterAlertToken("prod");
    await putClusterAlertSettings("prod", s);
    await newClusterLinkCode("prod");
    await newClusterLinkCode("prod", "mattermost");
    await unlinkClusterGroup("prod");
    await unlinkClusterGroup("prod", "mattermost");
    await sendClusterAlertTest("prod");
    await putClusterMattermost("prod", {
      apiUrl: "https://bot-gateway.example.com",
      wsUrl: "wss://chat.example.com/api/v4/websocket",
      channelId: "chan000000000000000alerts0",
      token: "mm-secret",
    });
    await deleteClusterMattermost("prod");
    await testClusterMattermost("prod");
    await testClusterMattermost("prod", {
      apiUrl: "https://chat.example.com",
      channelId: "chan000000000000000alerts0",
      token: "mm-secret",
      alertChannelId: "mm-2",
    });
    await putClusterAlertChannels("prod", [
      { id: "tg-1", name: "Ops TG", type: "telegram", enabled: true, token: "123:ABC" },
      { name: "Sec MM", type: "mattermost", enabled: true, apiUrl: "https://chat.example.com", token: "mm-tok" },
    ]);
    await testClusterAlertToken("prod", "", "tg-1");
    await newClusterLinkCode("prod", "telegram", "tg-1");
    await unlinkClusterGroup("prod", "telegram", "tg-1");
    await sendClusterAlertTest("prod", "mm-2");
    expect(h.calls).toEqual([
      ["/api/admin/alerts", {}],
      ["/api/admin/alerts", { background: true }],
      ["/api/admin/clusters/default/alerts", {}],
      ["/api/admin/clusters/prod%2Fa/alerts", { background: true }],
      ["/api/admin/clusters/prod/alerts/enabled", { method: "PUT", body: { enabled: true } }],
      ["/api/admin/clusters/prod/alerts/token", { method: "PUT", body: { token: "123456:ABC-token" } }],
      ["/api/admin/clusters/prod/alerts/token/test", { method: "POST", body: { token: "123456:ABC-token" } }],
      ["/api/admin/clusters/prod/alerts/token", { method: "DELETE" }],
      ["/api/admin/clusters/prod/alerts/settings", { method: "PUT", body: s }],
      ["/api/admin/clusters/prod/alerts/link-code", { method: "POST", body: {} }],
      ["/api/admin/clusters/prod/alerts/link-code?channel=mattermost", { method: "POST", body: {} }],
      ["/api/admin/clusters/prod/alerts/link", { method: "DELETE" }],
      ["/api/admin/clusters/prod/alerts/link?channel=mattermost", { method: "DELETE" }],
      ["/api/admin/clusters/prod/alerts/test", { method: "POST", body: {} }],
      [
        "/api/admin/clusters/prod/alerts/mattermost",
        {
          method: "PUT",
          body: {
            apiUrl: "https://bot-gateway.example.com",
            wsUrl: "wss://chat.example.com/api/v4/websocket",
            channelId: "chan000000000000000alerts0",
            token: "mm-secret",
          },
        },
      ],
      ["/api/admin/clusters/prod/alerts/mattermost", { method: "DELETE" }],
      ["/api/admin/clusters/prod/alerts/mattermost/test", { method: "POST", body: {} }],
      [
        "/api/admin/clusters/prod/alerts/mattermost/test",
        {
          method: "POST",
          body: {
            apiUrl: "https://chat.example.com",
            channelId: "chan000000000000000alerts0",
            token: "mm-secret",
            alertChannelId: "mm-2",
          },
        },
      ],
      [
        "/api/admin/clusters/prod/alerts/channels",
        {
          method: "PUT",
          body: {
            channels: [
              { id: "tg-1", name: "Ops TG", type: "telegram", enabled: true, token: "123:ABC" },
              { name: "Sec MM", type: "mattermost", enabled: true, apiUrl: "https://chat.example.com", token: "mm-tok" },
            ],
          },
        },
      ],
      ["/api/admin/clusters/prod/alerts/token/test", { method: "POST", body: { token: "", channelId: "tg-1" } }],
      ["/api/admin/clusters/prod/alerts/link-code?channel=telegram&channelId=tg-1", { method: "POST", body: {} }],
      ["/api/admin/clusters/prod/alerts/link?channel=telegram&channelId=tg-1", { method: "DELETE" }],
      ["/api/admin/clusters/prod/alerts/test", { method: "POST", body: { channelId: "mm-2" } }],
    ]);
  });

  it("parses comma/space namespace lists and constructs default rules", () => {
    expect(parseList(" prod, staging  prod \n dev ")).toEqual(["prod", "staging", "dev"]);
    expect(parseList("")).toEqual([]);
    for (const k of KINDS) {
      const r = defaultRule(k);
      expect(typeof r.enabled).toBe("boolean");
      expect(r.include).toEqual([]);
      expect(r.exclude).toEqual([]);
    }
    expect(defaultRule("pvcusage")).toEqual({ enabled: false, threshold: 90, include: [], exclude: [] });
    expect(defaultRule("crashloop")).toEqual({ enabled: true, include: [], exclude: [] });
    expect(defaultRule("disk-fill-forecast")).toMatchObject({ enabled: false, threshold: 24 });
    expect(defaultRule("disk-fill-forecast", true)).toMatchObject({ enabled: true, threshold: 24 });
  });
});
