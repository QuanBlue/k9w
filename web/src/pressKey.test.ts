import { afterEach, describe, expect, it, vi } from "vitest";
import { pressKey } from "./pressKey";

afterEach(() => vi.unstubAllGlobals());

describe("pressKey", () => {
  it("dispatches keydown events with ctrl and shift modifiers derived from the key notation", () => {
    const dispatched: { type: string; init: KeyboardEventInit }[] = [];
    vi.stubGlobal(
      "KeyboardEvent",
      class {
        type: string;
        init: KeyboardEventInit;
        constructor(type: string, init: KeyboardEventInit) {
          this.type = type;
          this.init = init;
        }
      },
    );
    vi.stubGlobal("document", {
      dispatchEvent: (e: { type: string; init: KeyboardEventInit }) => {
        dispatched.push(e);
        return true;
      },
    });

    pressKey("d");
    pressKey("D");
    pressKey("Enter");
    pressKey("C-d");
    pressKey("C-S-k");

    expect(dispatched).toEqual([
      { type: "keydown", init: { key: "d", ctrlKey: false, shiftKey: false, bubbles: true, cancelable: true } },
      { type: "keydown", init: { key: "D", ctrlKey: false, shiftKey: true, bubbles: true, cancelable: true } },
      { type: "keydown", init: { key: "Enter", ctrlKey: false, shiftKey: false, bubbles: true, cancelable: true } },
      { type: "keydown", init: { key: "d", ctrlKey: true, shiftKey: false, bubbles: true, cancelable: true } },
      { type: "keydown", init: { key: "k", ctrlKey: true, shiftKey: true, bubbles: true, cancelable: true } },
    ]);
  });
});
