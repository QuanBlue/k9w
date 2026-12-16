import { describe, expect, it, vi } from "vitest";
import { parseCommand } from "../command";
import { takeTgSecretToken } from "./tgSecretLink";
import { reduce } from "./machine";

describe("Telegram Secret links", () => {
  it("takes the token out of the address fragment at once", () => {
    const history = { state: { k: 1 }, replaceState: vi.fn() };
    expect(takeTgSecretToken({ hash: "#tgsecret=tok_abc-123", pathname: "/k9w/", search: "?c=prod" }, history)).toBe("tok_abc-123");
    expect(history.replaceState).toHaveBeenCalledWith({ k: 1 }, "", "/k9w/?c=prod");
  });

  it("leaves every other hash alone", () => {
    const history = { state: null, replaceState: vi.fn() };
    expect(takeTgSecretToken({ hash: "#enroll=abc", pathname: "/", search: "" }, history)).toBe("");
    expect(takeTgSecretToken({ hash: "", pathname: "/", search: "" }, history)).toBe("");
    expect(history.replaceState).not.toHaveBeenCalled();
  });

  it("transitions from tgSecret to loading on retry and ignores background expired", () => {
    const st = { s: "tgSecret", token: "tok" } as const;
    expect(reduce(st, { e: "retry" })).toEqual({ s: "loading" });
    expect(reduce(st, { e: "expired", code: "unauthenticated" })).toBe(st);
  });

  it("parses :telegram, :tg, and :chat commands", () => {
    expect(parseCommand("telegram", { list: [] } as never)).toEqual({ kind: "telegram" });
    expect(parseCommand("tg", { list: [] } as never)).toEqual({ kind: "telegram" });
    expect(parseCommand("chat", { list: [] } as never)).toEqual({ kind: "telegram" });
    expect(parseCommand("telegram extra", { list: [] } as never)).toEqual({ kind: "error", message: "usage: :telegram" });
    expect(parseCommand("chat extra", { list: [] } as never)).toEqual({ kind: "error", message: "usage: :chat" });
  });
});
