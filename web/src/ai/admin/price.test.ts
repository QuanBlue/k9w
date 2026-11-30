import { describe, expect, it } from "vitest";
import { appendModel, editModel, fromDoc, parsePrice, toDoc, validate, type AIConfigDoc } from "./form";

const doc = (): AIConfigDoc =>
  ({
    providers: [{ id: "p1", label: "", type: "anthropic", baseURL: "", allowInsecure: false, redact: true, allowUserKeys: false, models: [{ id: "m1", label: "", effort: "", maxTokens: 0, priceIn: 3, priceOut: 15.5 }] }],
  }) as unknown as AIConfigDoc;

describe("model prices", () => {
  it("parses a price", () => {
    expect([parsePrice(""), parsePrice(undefined), parsePrice("3"), parsePrice(" 15.5 "), parsePrice("100000")]).toEqual([0, 0, 3, 15.5, 100000]);
    for (const s of ["-1", "1e3", "abc", "1,5", "100001", "1.1234567", ".5"]) expect(parsePrice(s), s).toBeNull();
  });
  it("goes from the document to the form and back", () => {
    const f = fromDoc(doc());
    expect(f.providers[0]!.models[0]).toMatchObject({ priceIn: "3", priceOut: "15.5" });
    const back = toDoc(editModel(f, 0, 0, { priceIn: "4" }));
    expect(back.providers[0]!.models[0]).toMatchObject({ priceIn: 4, priceOut: 15.5 });
    const blank = toDoc(editModel(f, 0, 0, { priceIn: "", priceOut: "" }));
    expect(blank.providers[0]!.models[0]).toEqual({ id: "m1", label: "", effort: "", maxTokens: 0 });
  });
  it("flags a bad price on the field", () => {
    const paths = (f: ReturnType<typeof fromDoc>) => validate(f).map((p) => p.path);
    expect(paths(editModel(fromDoc(doc()), 0, 0, { priceOut: "-2" }))).toContain("providers.0.models.0.priceOut");
    expect(paths(editModel(fromDoc(doc()), 0, 0, { priceIn: "0.25" }))).toEqual([]);
  });
  it("keeps the price of an appended model", () => {
    const f = appendModel(fromDoc(doc()), 0, { id: "m2", label: "", effort: "", maxTokens: "", priceIn: " 1 ", priceOut: "2" });
    expect(f.providers[0]!.models[1]).toMatchObject({ id: "m2", priceIn: "1", priceOut: "2" });
  });
});
