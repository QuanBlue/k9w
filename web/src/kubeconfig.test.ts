import { describe, expect, it } from "vitest";
import { parseKubeconfig } from "./kubeconfig";

const KIND = `apiVersion: v1
clusters:
- cluster:
    certificate-authority-data: AAAA
    server: https://127.0.0.1:34783
  name: kind-w9s-dev
contexts:
- context:
    cluster: kind-w9s-dev
    user: kind-w9s-dev
  name: kind-w9s-dev
current-context: kind-w9s-dev
kind: Config
preferences: {}
users:
- name: kind-w9s-dev
  user:
    client-certificate-data: BBBB
    client-key-data: CCCC
`;

describe("parseKubeconfig", () => {
  it("reads the context of a kind kubeconfig, and not the cluster or user names", () => {
    expect(parseKubeconfig(KIND)).toEqual({ contexts: ["kind-w9s-dev"], current: "kind-w9s-dev" });
  });

  it("reads several contexts, indented lists, quotes, comments and CRLF", () => {
    const text = [
      "apiVersion: v1",
      "contexts:",
      "  - name: first   # the first",
      "    context:",
      "      cluster: a",
      "      user: u",
      "  - context:",
      "      cluster: b",
      "      name: not-a-context-name",
      '    name: "second one"',
      "  - name: 'third'",
      'current-context: "second one"',
      "users:",
      "- name: u",
      "",
    ].join("\r\n");
    expect(parseKubeconfig(text)).toEqual({ contexts: ["first", "second one", "third"], current: "second one" });
  });

  it("reads a context list that follows other keys, and an empty one", () => {
    expect(parseKubeconfig("current-context: x\ncontexts: []\n")).toEqual({ contexts: [], current: "x" });
    expect(parseKubeconfig("users: []\ncontexts:\n- name: z\n  context: {cluster: a, user: b}\n")).toEqual({ contexts: ["z"], current: "" });
  });

  it("reads a JSON kubeconfig", () => {
    const json = JSON.stringify({ contexts: [{ name: "j1", context: {} }, { name: "j2" }], "current-context": "j2" });
    expect(parseKubeconfig(json)).toEqual({ contexts: ["j1", "j2"], current: "j2" });
  });

  it("gives null for what it cannot read, so the user types the context", () => {
    expect(parseKubeconfig("")).toBeNull();
    expect(parseKubeconfig("just some text")).toBeNull();
    expect(parseKubeconfig("{ not json")).toBeNull();
    expect(parseKubeconfig("contexts: [{name: a}, {name: b}]")).toBeNull();
    expect(parseKubeconfig("contexts: not-a-list")).toBeNull();
  });

  it("handles unclosed quotes, empty values, and sparse JSON", () => {
    expect(parseKubeconfig("current-context:\ncontexts:\n- name:\n- context:\n    cluster: a\n  name:\n- name: 'unclosed\n")).toEqual({
      contexts: ["unclosed"],
      current: "",
    });
    expect(parseKubeconfig(JSON.stringify({ "current-context": 42 }))).toEqual({ contexts: [], current: "" });
  });
});
