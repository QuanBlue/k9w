import { describe, expect, it } from "vitest";
import { isClusterScoped } from "./cluster";

describe("isClusterScoped", () => {
  it("scopes the assistant conversations, not its configuration or keys", () => {
    expect(isClusterScoped("/api/ai/conversations")).toBe(true);
    expect(isClusterScoped("/api/ai/conversations/abc")).toBe(true);
    expect(isClusterScoped("/api/ai/config")).toBe(false);
    expect(isClusterScoped("/api/ai/keys")).toBe(false);
    expect(isClusterScoped("/api/admin/clusters")).toBe(false);
    expect(isClusterScoped("/api/namespaces")).toBe(true);
  });
});
