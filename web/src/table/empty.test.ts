import { describe, expect, it } from "vitest";
import { emptyText, whereOf } from "./empty";

describe("empty table text", () => {
  it("says the namespace is empty", () => {
    expect(emptyText({ total: 0, filter: "", what: "HorizontalPodAutoscalers", where: whereOf("team-a", true) })).toEqual({
      text: "No HorizontalPodAutoscalers in namespace team-a",
    });
  });
  it("says nothing exists in any namespace", () => {
    expect(emptyText({ total: 0, filter: "", what: "Ingresses", where: whereOf("all", true) }).text).toBe("No Ingresses in any namespace");
  });
  it("cluster-scoped lists have no place", () => {
    expect(emptyText({ total: 0, filter: "", what: "PersistentVolumes", where: whereOf(undefined, false) }).text).toBe("No PersistentVolumes");
  });
  it("a filter that hides every row says so, with how to clear it", () => {
    expect(emptyText({ total: 7, filter: "foo", what: "Pods", where: "namespace k9w-e2e" })).toEqual({
      text: "No match for /foo (7 rows hidden)",
      hint: "<esc> clears the filter",
    });
    expect(emptyText({ total: 1, filter: "!web", what: "Pods" }).text).toBe("No match for /!web (1 row hidden)");
  });
  it("a filter on an empty list is not the reason", () => {
    expect(emptyText({ total: 0, filter: "foo", what: "Pods", where: "namespace x" }).text).toBe("No Pods in namespace x");
  });
  it("other scopes are shown as they are", () => {
    expect(whereOf("k9w-e2e/multi", true)).toBe("k9w-e2e/multi");
    expect(whereOf("", true)).toBeUndefined();
  });
  it("reports missing namespaces and empty label-filtered results", () => {
    expect(emptyText({ missingNs: "ghost", total: 0, filter: "", what: "Pods" })).toEqual({
      text: 'Namespace "ghost" not found',
      hint: "<0> lists all namespaces, :ns the ones that exist",
    });
    expect(emptyText({ total: 0, filter: "-l app=web", what: "Pods", where: "namespace default" })).toEqual({
      text: "No Pods match /-l app=web in namespace default",
      hint: "<esc> clears the filter",
    });
  });
});
