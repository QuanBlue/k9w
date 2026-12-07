import { afterEach, describe, expect, it, vi } from "vitest";
import { createPortForward, listPortForwards, stopPortForward, type PortForward } from "./api";
import { isClusterScoped } from "./cluster";
import { forgetLinks, FORWARD_COLS, forwardRows, humanBytes, isServiceRes, linkOf, localPortFor, parsePort, podPorts, rememberLink, safeLink, servicePorts, tunnelCommand } from "./portforward";
import { TableData } from "./table/data";

const pod = {
  spec: {
    initContainers: [
      { name: "setup", ports: [{ containerPort: 1111 }] },
      { name: "proxy", restartPolicy: "Always", ports: [{ containerPort: 15001, name: "mesh" }] },
    ],
    containers: [
      { name: "web", ports: [{ containerPort: 80, name: "http", protocol: "TCP" }, { containerPort: 53, protocol: "UDP" }] },
      { name: "quiet" },
    ],
  },
};

describe("the ports offered", () => {
  it("lists a pod's TCP ports, with sidecars and without one-off init containers or UDP", () => {
    expect(podPorts(pod)).toEqual([
      { port: 15001, label: "proxy: 15001 (mesh)" },
      { port: 80, label: "web: 80 (http)" },
    ]);
  });

  it("keeps to one container when asked", () => {
    expect(podPorts(pod, "web")).toEqual([{ port: 80, label: "web: 80 (http)" }]);
    expect(podPorts(pod, "quiet")).toEqual([]);
    expect(podPorts({})).toEqual([]);
  });

  it("lists a Service's TCP ports and where they lead", () => {
    const svc = {
      spec: {
        ports: [
          { port: 80, targetPort: "http", name: "web" },
          { port: 443, targetPort: 8443 },
          { port: 9000, targetPort: 9000 },
          { port: 53, protocol: "UDP" },
        ],
      },
    };
    expect(servicePorts(svc)).toEqual([
      { port: 80, label: "web: 80 → http" },
      { port: 443, label: "443 → 8443" },
      { port: 9000, label: "9000" },
    ]);
    expect(servicePorts({})).toEqual([]);
  });

  it.each([
    ["80", 80],
    [" 8080 ", 8080],
    ["65535", 65535],
    ["0", null],
    ["65536", null],
    ["-1", null],
    ["1.5", null],
    ["0x50", null],
    ["1e3", null],
    ["http", null],
    ["", null],
  ])("reads the typed port %j as %j", (text, want) => {
    expect(parsePort(text)).toBe(want);
  });
});

const forward = (over: Partial<PortForward> = {}): PortForward => ({
  id: "0123456789abcdef",
  cluster: "default",
  namespace: "team-a",
  pod: "web-0",
  port: 80,
  createdAt: "2026-12-01T10:00:00Z",
  expiresAt: "2026-12-01T22:00:00Z",
  lastActiveAt: "2026-12-01T10:04:00Z",
  bytesIn: 12,
  bytesOut: 3 * 1024 * 1024,
  ...over,
});

describe("the :pf list", () => {
  it("formats bytes", () => {
    expect(humanBytes(0)).toBe("0B");
    expect(humanBytes(1023)).toBe("1023B");
    expect(humanBytes(1024)).toBe("1.0Ki");
    expect(humanBytes(150 * 1024)).toBe("150Ki");
    expect(humanBytes(3 * 1024 * 1024)).toBe("3.0Mi");
    expect(humanBytes(2 ** 50)).toBe("1024Ti");
  });

  it("makes one row per forward, even to one pod", () => {
    const now = Date.parse("2026-12-01T10:05:00Z");
    const rows = forwardRows([forward(), forward({ id: "fedcba9876543210", port: 8080, service: "web", lastActiveAt: "" })], now);
    expect(rows.map((r) => [r.uid, r.ns, r.name])).toEqual([
      ["0123456789abcdef", "team-a", "web-0"],
      ["fedcba9876543210", "team-a", "web-0"],
    ]);
    expect(rows[0]!.cells).toEqual(["web-0", "80", "", "http", "default", "60s", "12B", "3.0Mi", "5m"]);
    expect(rows[1]!.cells[2]).toBe("web");
    expect(rows[1]!.cells[5]).toBe("<unknown>");
    for (const r of rows) expect(r.cells).toHaveLength(FORWARD_COLS.length);
    const table = new TableData(true);
    table.apply({ id: "", t: "cols", cols: FORWARD_COLS });
    table.apply({ id: "", t: "rows", rows });
    expect(table.order).toHaveLength(2);
    expect(table.cols[0]!.name).toBe("NAMESPACE");
  });
});

describe("the links", () => {
  it("keeps a link until it is told to forget", () => {
    rememberLink("a", "https://k9w.example.com/_pf/t/");
    expect(linkOf("a")).toBe("https://k9w.example.com/_pf/t/");
    expect(linkOf("b")).toBeUndefined();
    forgetLinks();
    expect(linkOf("a")).toBeUndefined();
  });

  it("offers only web links", () => {
    expect(safeLink("https://pf.example.com/_pf/t/")).toBe(true);
    expect(safeLink("http://localhost:8080/_pf/t/")).toBe(true);
    for (const bad of ["", "javascript:alert(1)", "data:text/html,x", "/_pf/t/", "//evil.example.com/"]) expect(safeLink(bad)).toBe(false);
  });
});

describe("the API calls", () => {
  afterEach(() => vi.unstubAllGlobals());

  it("names the cluster of the page", () => {
    expect(isClusterScoped("/api/portforward")).toBe(true);
    expect(isClusterScoped("/api/portforward/0123456789abcdef")).toBe(true);
  });

  it("creates, lists in the background and stops", async () => {
    const calls: [string, RequestInit][] = [];
    vi.stubGlobal("fetch", async (url: string, init: RequestInit) => {
      calls.push([url, init]);
      return new Response(init.method === "DELETE" ? null : "{}", { status: init.method === "DELETE" ? 204 : 200, headers: { "Content-Type": "application/json" } });
    });
    await createPortForward({ namespace: "team-a", service: "web", port: 80 });
    await listPortForwards({ background: true });
    await stopPortForward("0123456789abcdef");
    expect(calls.map(([u, i]) => [i.method, u.replace(/^\./, "")])).toEqual([
      ["POST", expect.stringMatching(/\/?api\/portforward$/)],
      ["GET", expect.stringMatching(/\/?api\/portforward$/)],
      ["DELETE", expect.stringMatching(/\/?api\/portforward\/0123456789abcdef$/)],
    ]);
    expect(JSON.parse(calls[0]![1].body as string)).toEqual({ namespace: "team-a", service: "web", port: 80 });
    expect((calls[1]![1].headers as Record<string, string>)["X-K9w-Background"]).toBe("1");
  });

  it("identifies services, handles unnamed pod ports, tcp forwards, and tunnel commands", () => {
    expect(isServiceRes({ group: "", resource: "services" })).toBe(true);
    expect(isServiceRes({ group: "apps", resource: "services" })).toBe(false);
    expect(podPorts({ spec: { containers: [{ name: "app", ports: [{ containerPort: 8080 }] }] } })).toEqual([{ port: 8080, label: "app: 8080" }]);
    const rows = forwardRows([{ id: "f1", namespace: "ns", pod: "p1", port: 80, tcp: true, cluster: "default", createdAt: "bad", lastActiveAt: "bad", expiresAt: "bad", bytesIn: 0, bytesOut: 0 }], 0);
    expect(rows[0]!.cells[3]).toBe("tcp");
    expect(localPortFor(80)).toBe(8080);
    expect(localPortFor(5432)).toBe(5432);
    expect(tunnelCommand(80)).toBe("k9w port-forward --local-port 8080");
  });
});
