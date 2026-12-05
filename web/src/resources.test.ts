import { describe, expect, it } from "vitest";
import { isPods, Registry, titleOf } from "./resources";
import { DISCOVERY } from "./test/fixtures";

describe("frame titles: the Kind in CamelCase, plural (k9s)", () => {
  it.each([
    ["Pod", "pods", "Pods"],
    ["HorizontalPodAutoscaler", "horizontalpodautoscalers", "HorizontalPodAutoscalers"],
    ["ConfigMap", "configmaps", "ConfigMaps"],
    ["NetworkPolicy", "networkpolicies", "NetworkPolicies"], // y -> ies
    ["PriorityClass", "priorityclasses", "PriorityClasses"], // s -> ses
    ["Ingress", "ingresses", "Ingresses"],
    ["Endpoints", "endpoints", "Endpoints"], // the Kind is already plural
    ["ComponentStatus", "componentstatuses", "ComponentStatuses"],
    ["CustomResourceDefinition", "customresourcedefinitions", "CustomResourceDefinitions"],
    ["CronTab", "crontabs", "CronTabs"], // a CRD
    ["Leaf", "leaves", "Leaves"], // irregular, still grows from the Kind
    ["Widget", "gizmos", "Gizmos"], // a CRD whose plural is not the Kind's
    ["", "things", "Things"], // no Kind
  ])("%s / %s -> %s", (kind, resource, want) => {
    expect(titleOf({ kind, resource })).toBe(want);
  });

  it("the registry uses them", () => {
    const reg = new Registry(DISCOVERY);
    expect(reg.byUrlName("persistentvolumeclaims")?.title).toBe("PersistentVolumeClaims");
    expect(reg.byUrlName("statefulsets")?.title).toBe("StatefulSets");
    expect(reg.byUrlName("ingresses")?.title).toBe("Ingresses");
  });

  it("deduplicates resources, tolerates missing kind/shortNames, rejects bad paths, and identifies pods", () => {
    const reg = new Registry([
      ...DISCOVERY,
      { group: "", version: "v1", resource: "pods", kind: "Pod", shortNames: ["po"], namespaced: true, verbs: ["list"] },
      { group: "example.io", version: "v1", resource: "widgets", kind: "", shortNames: undefined as unknown as string[], namespaced: true, verbs: ["list"] },
    ]);
    expect(titleOf({ kind: undefined as unknown as string, resource: "widgets" })).toBe("Widgets");
    expect(reg.byUrlName("widgets")?.title).toBe("Widgets");
    expect(reg.byUrlName("widgets")?.shortNames).toEqual([]);
    expect(reg.resolve("   ")).toBeNull();
    expect(reg.resolve("a/b/c/d")).toBeNull();
    expect(reg.resolve("widgets.example.io")).toEqual({ ok: reg.byUrlName("widgets") });
    expect(reg.names()).toContain("widgets");
    expect(isPods(reg.byUrlName("pods"))).toBe(true);
    expect(isPods(reg.byUrlName("services"))).toBe(false);
    expect(isPods(undefined)).toBe(false);
  });
});
