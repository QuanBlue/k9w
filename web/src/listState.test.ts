import { describe, expect, it } from "vitest";
import { filterKeys, fuzzyMatch, fuzzyRuns, parseTableFilter } from "./filter";
import { emptyText } from "./table/empty";
import { parseSort, sortParam } from "./table/sort";
import { deriveStack, formatRoute, parseRoute, resolve, withoutListState, type Route } from "./router";

describe("parseTableFilter", () => {
  it("reads the substring filter as before", () => {
    expect(parseTableFilter("web")).toEqual({ kind: "text", text: { needle: "web", invert: false } });
    expect(parseTableFilter("!web")).toEqual({ kind: "text", text: { needle: "web", invert: true } });
    // Not a mode: no space after the letter.
    expect(parseTableFilter("-lock")).toMatchObject({ kind: "text" });
    expect(parseTableFilter("")).toBeNull();
  });
  it("reads -l as a label selector and says what is wrong with it", () => {
    expect(parseTableFilter("-l app=web, tier!=db")).toEqual({ kind: "label", selector: "app=web,tier!=db" });
    expect(parseTableFilter("-l env in (a,b),!x")).toEqual({ kind: "label", selector: "env in (a,b),!x" });
    expect(parseTableFilter("-l app=(")).toMatchObject({ kind: "label-error" });
  });
  it("reads -f as a fuzzy match", () => {
    expect(parseTableFilter("-f WeB 7")).toEqual({ kind: "fuzzy", needle: "web7" });
  });
  it.each(["-l", "-l ", "-f", "-f  "])("waits for what follows %j", (v) => {
    expect(parseTableFilter(v)).toBeNull();
  });
});

describe("fuzzy match", () => {
  it("prefers the run of characters, else a subsequence", () => {
    expect(fuzzyMatch("my-web-web", "web")).toEqual([3, 4, 5]);
    expect(fuzzyMatch("web-5c8-abc", "wbc")).toEqual([0, 2, 5]);
    expect(fuzzyMatch("Web", "web")).toEqual([0, 1, 2]);
    expect(fuzzyMatch("web", "bw")).toBeNull();
  });
  it("cuts a name into marked and plain runs", () => {
    expect(fuzzyRuns("web-1", [0, 1, 4])).toEqual([
      { text: "we", hit: true },
      { text: "b-", hit: false },
      { text: "1", hit: true },
    ]);
  });
  it("filters by the name only; a label filter hides nothing here", () => {
    const order = ["a", "b"];
    const text = new Map([
      ["a", "default web-1 running"],
      ["b", "default scaler-2 running"],
    ]);
    const name = (k: string) => ({ a: "web-1", b: "scaler-2" })[k]!;
    expect(filterKeys(order, text, "-f sr", name)).toEqual(["b"]);
    expect(filterKeys(order, text, "-f running", name)).toEqual([]);
    expect(filterKeys(order, text, "-l app=web", name)).toEqual(order);
  });
  it("says an empty label result came from the filter", () => {
    expect(emptyText({ total: 0, filter: "-l app=x", what: "Pods", where: "namespace a" })).toEqual({
      text: "No Pods match /-l app=x in namespace a",
      hint: "<esc> clears the filter",
    });
    expect(emptyText({ total: 0, filter: "web", what: "Pods" })).toEqual({ text: "No Pods" });
  });
});

describe("filter and order in the address", () => {
  const list: Route = { ns: "default", resource: "pods", filter: "-l app=web,tier!=db", sort: "-AGE" };
  it("round-trips", () => {
    const path = formatRoute(list);
    expect(path).toBe("/ns/default/pods?filter=-l%20app%3Dweb%2Ctier!%3Ddb&sort=-AGE");
    const [p, q] = path.split("?");
    expect(parseRoute(p!, `?${q}`)).toEqual(list);
    expect(resolve(p!, `?${q}`).redirect).toBeUndefined();
  });
  it("survives the characters a browser re-encodes", () => {
    const r: Route = { ns: "_all", resource: "pods", filter: "it's #1 ? & + % <a>" };
    const u = new URL(`http://x${formatRoute(r)}`);
    expect(u.pathname + u.search).toBe(formatRoute(r));
    expect(resolve(u.pathname, u.search)).toEqual({ route: r });
  });
  it("belongs to lists and to the pods and containers of an object", () => {
    expect(parseRoute("/ns/a/deployments/web/pods", "?filter=x")).toMatchObject({ filter: "x" });
    expect(parseRoute("/ns/a/pods/web/containers", "?filter=x")).toMatchObject({ filter: "x" });
    expect(parseRoute("/ns/a/pods/web/describe", "?filter=x")).not.toHaveProperty("filter");
    expect(formatRoute({ ns: "a", resource: "pods", name: "w", view: "yaml", filter: "x" })).toBe("/ns/a/pods/w/yaml");
  });
  it("drops a value that cannot be one", () => {
    expect(parseRoute("/ns/a/pods", "?filter=a%00b")).toEqual({ ns: "a", resource: "pods" });
    expect(parseRoute("/ns/a/pods", `?filter=${"x".repeat(1101)}`)).toEqual({ ns: "a", resource: "pods" });
    expect(parseRoute("/ns/a/pods", `?sort=${"X".repeat(80)}`)).toEqual({ ns: "a", resource: "pods" });
  });
  it("is not part of the page's identity or of derived ancestors", () => {
    expect(withoutListState(list)).toEqual({ ns: "default", resource: "pods" });
    expect(deriveStack({ ns: "a", resource: "pods", name: "w", view: "containers", filter: "x" })).toEqual(["/ns/a/pods"]);
  });
  it("writes the order as a word", () => {
    expect(sortParam({ col: "AGE", desc: true })).toBe("-AGE");
    expect(sortParam({ col: "", desc: false })).toBe("");
    expect(parseSort("-LAST SEEN")).toEqual({ col: "LAST SEEN", desc: true });
    expect(parseSort("")).toEqual({ col: "", desc: false });
  });
});
