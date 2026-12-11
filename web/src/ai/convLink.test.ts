import { afterEach, describe, expect, it, vi } from "vitest";
import { ApiError } from "../api";
import { convLinkError, linkedConv, setLinkedConv, takeConvLink } from "./convLink";

const at = (hash: string) => ({ hash, pathname: "/c/prod/", search: "?x=1" });

describe("conversation link", () => {
  afterEach(() => setLinkedConv(""));

  it("takes the conversation out of the address", () => {
    const history = { state: { a: 1 }, replaceState: vi.fn() };
    takeConvLink(at("#ai=Conv_1-x"), history);
    expect(linkedConv()).toBe("Conv_1-x");
    expect(history.replaceState).toHaveBeenCalledWith({ a: 1 }, "", "/c/prod/?x=1");
  });

  it("leaves other fragments alone and drops an id that cannot be one", () => {
    const history = { state: null, replaceState: vi.fn() };
    takeConvLink(at("#enroll=abc"), history);
    expect(history.replaceState).not.toHaveBeenCalled();
    takeConvLink(at("#ai=../../x"), history);
    expect(history.replaceState).toHaveBeenCalledOnce();
    expect(linkedConv()).toBe("");
  });

  it("says why it did not open", () => {
    expect(convLinkError(new ApiError(404, "not_found", "no"))).toContain("another account");
    expect(convLinkError(new Error("boom"))).toContain("boom");
  });
});
