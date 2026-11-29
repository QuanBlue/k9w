import { describe, expect, it } from "vitest";
import { codeDigits, codeEnd, editCode, type CodeEdit } from "./CodeInput";

describe("codeDigits", () => {
  it("keeps digits only and caps at 6", () => {
    expect(codeDigits("12 3-45a6789")).toBe("123456");
    expect(codeDigits("123 456")).toBe("123456");
    expect(codeDigits("aerad")).toBe("");
    expect(codeDigits("")).toBe("");
    expect(codeDigits("42")).toBe("42");
  });
});

const run = (s: CodeEdit, ...keys: string[]) => keys.reduce(editCode, s);

describe("editCode", () => {
  it("appends at the end and stops at 6 digits", () => {
    expect(run(codeEnd(""), "1", "2", "3")).toEqual({ v: "123", i: 3 });
    expect(run(codeEnd("12345"), "6")).toEqual({ v: "123456", i: 5 });
    expect(run(codeEnd("123456"), "7")).toEqual({ v: "123457", i: 5 });
  });
  it("replaces a digit under the caret and moves right", () => {
    expect(run(codeEnd("12345"), "ArrowLeft", "ArrowLeft", "9")).toEqual({ v: "12395", i: 4 });
    expect(run(codeEnd("12345"), "ArrowLeft", "ArrowLeft", "9", "8")).toEqual({ v: "12398", i: 5 });
    expect(run({ v: "123", i: 0 }, "9")).toEqual({ v: "923", i: 1 });
  });
  it("moves with arrows, Home and End within the filled boxes plus the next empty one", () => {
    expect(run(codeEnd("123"), "ArrowRight")).toEqual({ v: "123", i: 3 });
    expect(run(codeEnd("123"), "ArrowLeft", "ArrowLeft", "ArrowLeft", "ArrowLeft")).toEqual({ v: "123", i: 0 });
    expect(run(codeEnd("123456"), "ArrowRight")).toEqual({ v: "123456", i: 5 });
    expect(run(codeEnd("123456"), "Home")).toEqual({ v: "123456", i: 0 });
    expect(run({ v: "1234", i: 1 }, "End")).toEqual({ v: "1234", i: 4 });
  });
  it("Backspace removes the digit before the caret and shifts left", () => {
    expect(run(codeEnd("123"), "Backspace")).toEqual({ v: "12", i: 2 });
    expect(run({ v: "12345", i: 2 }, "Backspace")).toEqual({ v: "1345", i: 1 });
    expect(run({ v: "12345", i: 0 }, "Backspace")).toEqual({ v: "12345", i: 0 });
    expect(run(codeEnd(""), "Backspace")).toEqual({ v: "", i: 0 });
  });
  it("Backspace on the filled last box removes that digit", () => {
    expect(run(codeEnd("123456"), "Backspace")).toEqual({ v: "12345", i: 5 });
  });
  it("Delete removes the digit under the caret", () => {
    expect(run({ v: "12345", i: 1 }, "Delete")).toEqual({ v: "1345", i: 1 });
    expect(run(codeEnd("123"), "Delete")).toEqual({ v: "123", i: 3 });
    expect(run({ v: "12", i: 1 }, "Delete")).toEqual({ v: "1", i: 1 });
  });
  it("ignores other keys", () => {
    const s = codeEnd("12");
    expect(editCode(s, "a")).toBe(s);
  });
});
