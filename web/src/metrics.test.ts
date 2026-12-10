import { describe, expect, it } from "vitest";
import type { MetricsStored, MetricsTest, MetricsView } from "./api";
import { emptyMetricsForm, metricsBody, metricsForm, metricsProblem, metricsSourceText, metricsTestSummary } from "./metrics";

const stored: MetricsStored = { kind: "prometheus", url: "http://prom:9090", authType: "bearer", insecureSkipTLSVerify: false, secret: "set" };

describe("metrics source form", () => {
  it("starts empty and loads a stored source without its secret", () => {
    expect(emptyMetricsForm()).toMatchObject({ kind: "prometheus", url: "", authType: "none", secret: "", insecure: false });
    const f = metricsForm({ ...stored, tenant: "1:2", username: "u", caPEM: "PEM", timeout: "5s", insecureSkipTLSVerify: true });
    expect(f).toEqual({ kind: "prometheus", url: "http://prom:9090", tenant: "1:2", authType: "bearer", username: "u", secret: "", caPEM: "PEM", insecure: true, timeout: "5s" });
    expect(metricsForm(undefined)).toEqual(emptyMetricsForm());
    expect(metricsForm({ kind: "victoriametrics-single", url: "http://vm", authType: "none", insecureSkipTLSVerify: false })).toMatchObject({ tenant: "", username: "", caPEM: "", timeout: "" });
  });

  it("checks what the server would refuse", () => {
    const f = { ...emptyMetricsForm(), url: "http://prom:9090" };
    expect(metricsProblem({ ...f, url: "  " }, undefined)).toContain("required");
    expect(metricsProblem({ ...f, url: "prom:9090" }, undefined)).toContain("http");
    expect(metricsProblem({ ...f, url: "http://[bad" }, undefined)).toContain("not a valid URL");
    expect(metricsProblem(f, undefined)).toBe("");
    expect(metricsProblem({ ...f, authType: "basic", username: " " }, undefined)).toContain("user name");
    expect(metricsProblem({ ...f, authType: "basic", username: "u" }, undefined)).toContain("password");
    expect(metricsProblem({ ...f, authType: "bearer" }, undefined)).toContain("token");
    // The stored secret is kept for the same server and authentication, not for another address.
    expect(metricsProblem({ ...f, authType: "bearer" }, stored)).toBe("");
    expect(metricsProblem({ ...f, authType: "bearer", url: "http://other:9090" }, stored)).toContain("token");
    expect(metricsProblem({ ...f, authType: "basic", username: "u" }, stored)).toContain("password");
    expect(metricsProblem({ ...f, authType: "bearer", secret: "t" }, undefined)).toBe("");
    expect(metricsProblem({ ...f, kind: "victoriametrics-cluster", tenant: "a" }, undefined)).toContain("tenant");
    expect(metricsProblem({ ...f, kind: "victoriametrics-cluster", tenant: "1:2" }, undefined)).toBe("");
  });

  it("builds the request, with the secret only when typed", () => {
    const f = { ...emptyMetricsForm(), url: " http://prom:9090 " };
    expect(metricsBody(f)).toEqual({ kind: "prometheus", url: "http://prom:9090", authType: "none", insecureSkipTLSVerify: false });
    // A tenant only for a VictoriaMetrics cluster; a user only for basic.
    expect(metricsBody({ ...f, tenant: "3", username: "u" })).not.toHaveProperty("tenant");
    expect(metricsBody({ ...f, tenant: "3", username: "u" })).not.toHaveProperty("username");
    expect(metricsBody({ ...f, kind: "victoriametrics-cluster", tenant: " 3 " }).tenant).toBe("3");
    const b = metricsBody({ ...f, authType: "basic", username: " u ", secret: " pw ", caPEM: " PEM ", timeout: " 5s ", insecure: true });
    expect(b).toEqual({ kind: "prometheus", url: "http://prom:9090", authType: "basic", username: "u", secret: "pw", caPEM: "PEM", timeout: "5s", insecureSkipTLSVerify: true });
    expect(metricsBody({ ...f, authType: "bearer" })).not.toHaveProperty("secret");
    expect(metricsBody({ ...f, authType: "none", secret: "left over" })).not.toHaveProperty("secret");
  });

  it("summarises a test and the source in use", () => {
    const t: MetricsTest = { ok: true, tookMs: 12, version: "v2.50", targets: 14, has: { volumes: true, nodeExporter: false, containers: true }, source: "override" };
    expect(metricsTestSummary(t)).toBe("ok v2.50 in 12 ms, 14 targets; volumes yes, nodes no, containers yes");
    expect(metricsTestSummary({ ...t, version: undefined })).toContain("ok in 12 ms");
    expect(metricsTestSummary({ ...t, ok: false, error: "401" })).toBe("failed: 401");
    expect(metricsTestSummary({ ...t, ok: false })).toBe("failed: no answer");

    const v = (o: Partial<MetricsView>): MetricsView => ({ cluster: "default", source: "none", writable: true, ...o });
    expect(metricsSourceText(undefined)).toBe("");
    expect(metricsSourceText(v({ source: "override", override: stored }))).toBe("prometheus (set here)");
    expect(metricsSourceText(v({ source: "default" }))).toContain("deployment");
    expect(metricsSourceText(v({}))).toContain("metrics-server");
    expect(metricsSourceText(v({ source: "override" }))).toContain("metrics-server");
  });
});
