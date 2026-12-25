import { describe, expect, it } from "vitest";
import { cutFile, decodeFile, fileRefusal, filesToSend, jsonBytes, MAX_FILE_BYTES, MAX_READ_BYTES, readFile, sizeLabel, textBytes } from "./files";

const file = (name: string, body: BlobPart) => new File([body], name);

describe("files for the assistant", () => {
  it("refuses key material, as the server does (files_test.go)", () => {
    for (const [name, text, want] of [
      ["id_rsa", "x", "key or credentials"],
      ["server.KEY", "x", "key or credentials"],
      ["kubeconfig-prod", "x", "key or credentials"],
      [".pgpass", "x", "key or credentials"],
      ["a.txt", "x\n-----BEGIN RSA PRIVATE KEY-----\nabc", "private key"],
      ["a.txt", "abc\n-----END PRIVATE KEY-----", "private key"],
      ["config", "apiVersion: v1\ncurrent-context: prod\n", "kubeconfig"],
      ["a.yaml", "users:\n- user:\n    client-key-data: abc", "kubeconfig"],
      ["a.yaml", "a: b\n---\napiVersion: v1\nkind: Secret\r\ndata: {}", "Kubernetes Secret"],
      ["a.json", '{"apiVersion":"v1","kind":"Secret","data":{}}', "Kubernetes Secret"],
      ["a.txt", "a\0b", "not a plain text"],
    ] as const)
      expect(fileRefusal(name, text), `${name} ${text}`).toContain(want);
    expect(fileRefusal("a.yaml", "kind: SecretStore\nsecretRef:\n  kind: Deployment")).toBe("");
    expect(fileRefusal("app.log", "\x1b[31mred\x1b[0m\r\n")).toBe("");
  });

  it("decodes UTF-8 and UTF-16, and nothing else", () => {
    expect(decodeFile(new TextEncoder().encode("mật khẩu").buffer as ArrayBuffer)).toBe("mật khẩu");
    expect(decodeFile(new Uint8Array([0xff, 0xfe, 0x61, 0]).buffer)).toBe("a");
    expect(decodeFile(new Uint8Array([0xfe, 0xff, 0, 0x61]).buffer)).toBe("a");
    expect(decodeFile(new Uint8Array([0x89, 0x50, 0xff]).buffer)).toBeNull();
  });

  it("reads a file, or says why not", async () => {
    expect(await readFile(file("a.log", "hello"))).toEqual({ file: { name: "a.log", text: "hello" } });
    const err = async (f: File, folder?: boolean) => ((await readFile(f, folder)) as { error: string }).error;
    expect(await err(file("d", ""), true)).toContain("is a folder");
    expect(await err(file("a.pem", "x"))).toContain("key or credentials");
    expect(await err(file("a.txt", " \n"))).toContain("is empty");
    expect(await err(file("a.png", new Uint8Array([0x89, 0xff])))).toContain("not a plain text");
    expect(await err(file("a.txt", "-----BEGIN PRIVATE KEY-----"))).toContain("private key");
    expect(await err({ name: "big", size: MAX_READ_BYTES + 1 } as File)).toContain("too large");
    expect(await err({ name: "gone", size: 1, arrayBuffer: () => Promise.reject(new Error("x")) } as unknown as File)).toContain("cannot be read");
  });

  it("keeps the start and the end of a long file", () => {
    const text = Array.from({ length: 5000 }, (_, i) => `line ${i} "quoted"`).join("\n");
    const c = cutFile(text, 4096)!;
    expect(c.cut).toBe(true);
    expect(jsonBytes(c.text)).toBeLessThanOrEqual(4096);
    expect(c.text.startsWith("line 0 ")).toBe(true);
    expect(c.text.endsWith('line 4999 "quoted"')).toBe(true);
    const gone = Number(/\[\.\.\. (\d+) lines left out/.exec(c.text)![1]);
    expect(gone + c.text.split("\n").length - 1).toBe(5000);
    expect(cutFile("short", 4096)).toEqual({ text: "short", cut: false });
    expect(cutFile("x".repeat(9000), 4096)).toBeNull();
  });

  it("shares the room between the files, in their order", () => {
    const long = Array.from({ length: 9000 }, (_, i) => `é ${i}`).join("\n");
    const out = filesToSend([
      { name: "l1", text: long },
      { name: "s", text: "tiny" },
      { name: "l2", text: long },
    ])!;
    expect(out.map((f) => [f.name, f.cut])).toEqual([
      ["l1", true],
      ["s", false],
      ["l2", true],
    ]);
    expect(out.reduce((n, f) => n + jsonBytes(f.text), 0)).toBeLessThanOrEqual(MAX_FILE_BYTES);
    expect(jsonBytes(out[0]!.text)).toBeGreaterThan(MAX_FILE_BYTES / 3);
    expect(filesToSend([])).toEqual([]);
    expect(filesToSend([{ name: "one line", text: "x".repeat(99999) }])).toBeNull();
  });

  it("labels sizes", () => {
    expect([sizeLabel(5), sizeLabel(2048), sizeLabel(3 * 1024 * 1024), String(textBytes("é"))]).toEqual(["5 B", "2.0 KB", "3.0 MB", "2"]);
  });
});
