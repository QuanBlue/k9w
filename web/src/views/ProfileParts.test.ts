import { describe, expect, it } from "vitest";
import { createComponent, createNode, findAll, render, textOf } from "../test/renderer";
import { ProfileGroup, ProfileRow } from "./ProfileParts";

describe("ProfileGroup and ProfileRow without an id", () => {
  it("makes no ids or aria links that point nowhere", () => {
    const root = createNode("root");
    const dispose = render(
      () =>
        createComponent(ProfileGroup as any, {
          title: "Security",
          get children() {
            return createComponent(ProfileRow as any, { name: "Password", help: "Change it often" });
          },
        }) as any,
      root,
    );
    expect(textOf(root)).toContain("Security");
    expect(textOf(root)).toContain("Password");
    const section = findAll(root, "section")[0]!;
    expect(section.props["aria-labelledby"]).toBeUndefined();
    expect(findAll(root, "h2")[0]!.props.id).toBeUndefined();
    const ids = findAll(root, "div").map((d) => String(d.props.id ?? "")).filter((id) => /-(name|help)$/.test(id));
    expect(ids).toEqual([]);
    dispose();
  });
});
