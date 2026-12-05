import { describe, expect, it } from "vitest";
import { classify, parts } from "./style";

describe("classify", () => {
  it("knows commands, keys, values and resources", () => {
    expect(classify(":rbac")).toBe("cmd");
    expect(classify(":<resource>")).toBe("cmd");
    for (const k of ["Esc", "Enter", "shift-n", "ctrl-c", "j", "←", "0-9", "PgUp", "F5"]) expect(classify(k)).toBe("key");
    for (const v of ["--flag", "a=b", "<ns>", "30s", '"x"']) expect(classify(v)).toBe("val");
    for (const r of ["Pods", "Deployments,", "Containers", "Anything"]) expect(classify(r)).toBe("res");
    for (const s of [".", ",", ";", "..."]) expect(classify(s)).toBe("sep");
  });
});

describe("parts", () => {
  it("splits a key cell into chips and separators", () => {
    expect(parts("j ↓ / k ↑").map((p) => p.kind)).toEqual(["key", "gap", "key", "gap", "sep", "gap", "key", "gap", "key"]);
    expect(parts("/")).toEqual([{ text: "/", kind: "key" }]);
    expect(parts(":ctx <id>").map((p) => p.kind)).toEqual(["cmd", "gap", "val"]);
  });
  it("keeps every character", () => {
    const s = "Deployments, StatefulSets, Jobs";
    expect(parts(s).map((p) => p.text).join("")).toBe(s);
  });
});
