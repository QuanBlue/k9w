// Lightweight, lossless highlighting for report snippets. The renderers escape the tokens.
type CodeTone = "key" | "string" | "literal" | "comment";
interface CodeToken {
  text: string;
  tone?: CodeTone;
}

export const CODE_COLORS: Record<CodeTone, string> = {
  key: "1F5F99",
  string: "23774A",
  literal: "8A3FB8",
  comment: "60666F",
};

const quoted = String.raw`"(?:\\[^\r\n]|[^"\\\r\n])*"|'(?:\\[^\r\n]|''|[^'\\\r\n])*'`;
const literal = String.raw`(?<![\w./-])(?:true|false|null|[+-]?\d+(?:\.\d+)?(?:[eE][+-]?\d+)?)(?![\w./-])`;
const yamlKeyEnd = String.raw`(?=[ \t]*:(?:[ \t\r\n]|$))`;

const yaml = new RegExp([
  String.raw`(?<comment>(?<!\S)#[^\r\n]*)`,
  `(?<key>(?:${quoted}|[a-zA-Z_][\\w./-]*)${yamlKeyEnd})`,
  `(?<string>${quoted})`,
  `(?<literal>${literal})`,
  String.raw`(?<plain>[a-zA-Z_][\w./-]*)`,
].join("|"), "g");
const json = new RegExp([
  `(?<key>(?:${quoted})(?=\\s*:))`,
  `(?<string>${quoted})`,
  `(?<literal>${literal})`,
].join("|"), "g");
const shell = new RegExp([
  String.raw`(?<comment>(?<!\S)#[^\r\n]*)`,
  String.raw`(?<key>\b[a-zA-Z_][\w]*(?==))`,
  `(?<string>${quoted})`,
  `(?<literal>${literal})`,
].join("|"), "g");

const languages = new Map([
  ["yaml", yaml], ["yml", yaml], ["json", json],
  ["sh", shell], ["bash", shell], ["shell", shell], ["zsh", shell],
]);

export function reportCodeTokens(text: string, language: string): CodeToken[] {
  const pattern = languages.get(language.toLowerCase());
  if (!pattern) return [{ text }];
  const tokens: CodeToken[] = [];
  let end = 0;
  for (const match of text.matchAll(pattern)) {
    if (match.index > end) tokens.push({ text: text.slice(end, match.index) });
    const group = Object.keys(match.groups!).find((key) => match.groups![key] !== undefined);
    tokens.push({ text: match[0], tone: group === "plain" ? "string" : group as CodeTone });
    end = match.index + match[0].length;
  }
  if (end < text.length) tokens.push({ text: text.slice(end) });
  return tokens;
}
