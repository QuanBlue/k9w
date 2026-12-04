import { beforeEach, describe, expect, it } from "vitest";
import { favourites, forgetRecent, recentKey, setRecentCluster, useNamespace } from "./favs";

describe("recent namespaces", () => {
  beforeEach(() => {
    setRecentCluster("default");
    forgetRecent();
  });

  it("are kept per cluster", () => {
    useNamespace("team-a");
    setRecentCluster("lab");
    expect(favourites()).toEqual(["", "default"]);
    useNamespace("staging");
    expect(favourites()).toEqual(["", "default", "staging"]);
    setRecentCluster("default");
    expect(favourites()).toEqual(["", "default", "team-a"]);
    expect(JSON.parse(localStorage.getItem(recentKey("lab")) ?? "[]")).toEqual(["staging"]);
  });

  it("are all forgotten at sign-out", () => {
    useNamespace("team-a");
    setRecentCluster("lab");
    useNamespace("staging");
    forgetRecent();
    expect(localStorage.getItem(recentKey("default"))).toBeNull();
    expect(localStorage.getItem(recentKey("lab"))).toBeNull();
  });
});
