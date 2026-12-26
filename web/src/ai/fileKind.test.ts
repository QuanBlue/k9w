import { describe, expect, it } from "vitest";
import { fileKind } from "./FileChip";

describe("fileKind", () => {
  it("goes by the last extension, whatever its case", () => {
    expect(fileKind("Danh sách server 2026-12-26.CSV")).toBe("table");
    expect(fileKind("values.prod.yaml")).toBe("config");
    expect(fileKind(".env")).toBe("config");
    expect(fileKind("run.sh")).toBe("script");
    expect(fileKind("app.log.1")).toBe("log");
    expect(fileKind("sftp.txt")).toBe("text");
    expect(fileKind("Makefile")).toBe("text");
    expect(fileKind("constructor")).toBe("text");
  });
});
