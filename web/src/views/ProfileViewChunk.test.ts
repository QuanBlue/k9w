// A profile panel whose chunk cannot be fetched (a new version was deployed, or the network is gone).
import { expect, it, vi } from "vitest";
import { createComponent, createNode, findAll, render, textOf } from "../test/renderer";
import { EnvCtx, type Env } from "./env";
import ProfileView from "./ProfileView";

vi.mock("../components/Frame", () => ({
  Frame: (p: any) => p.children,
  Banner: (p: any) => p.children,
}));
vi.mock("../components/Splitter", () => ({ Splitter: () => null }));
vi.mock("../auth/telegram/TelegramPanel", () => {
  throw new Error("chunk gone");
});

it("offers a reload when a panel's chunk cannot be fetched", async () => {
  vi.stubGlobal("document", { activeElement: null, querySelector: () => null });
  const env = { me: { mode: "local", features: {} }, router: {}, setView() {}, flash() {}, back() {} } as unknown as Env;
  const root = createNode("root");
  const dispose = render(
    () =>
      createComponent(EnvCtx.Provider as any, {
        value: env,
        get children() {
          return createComponent(ProfileView as any, { section: "telegram" });
        },
      }) as any,
    root,
  );
  await vi.waitFor(() => expect(textOf(root)).toContain("Chat apps pairing"));
  const reload = vi.fn();
  vi.stubGlobal("location", { reload });
  findAll(root, "button").find((b) => textOf(b) === "reload")!.props.onClick();
  expect(reload).toHaveBeenCalled();
  dispose();
  vi.unstubAllGlobals();
});
