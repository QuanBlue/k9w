// The named themes. Their colours live in styles.css ([data-theme="<id>"] blocks; k9s and
// w9s Light are the light-dark() pairs on :root); this list only names them.

export type Scheme = "light" | "dark";

export interface ThemeInfo {
  id: string;
  name: string;
  scheme: Scheme;
}

export const THEMES: readonly ThemeInfo[] = [
  { id: "k9s", name: "k9s", scheme: "dark" },
  { id: "dracula", name: "Dracula", scheme: "dark" },
  { id: "nord", name: "Nord", scheme: "dark" },
  { id: "gruvbox-dark", name: "Gruvbox Dark", scheme: "dark" },
  { id: "solarized-dark", name: "Solarized Dark", scheme: "dark" },
  { id: "catppuccin-mocha", name: "Catppuccin Mocha", scheme: "dark" },
  { id: "one-dark", name: "One Dark", scheme: "dark" },
  { id: "tokyo-night", name: "Tokyo Night", scheme: "dark" },
  { id: "monokai-pro-octagon", name: "Monokai Pro Octagon", scheme: "dark" },
  { id: "w9s-light", name: "w9s Light", scheme: "light" },
  { id: "solarized-light", name: "Solarized Light", scheme: "light" },
  { id: "gruvbox-light", name: "Gruvbox Light", scheme: "light" },
  { id: "catppuccin-latte", name: "Catppuccin Latte", scheme: "light" },
  { id: "github-light", name: "GitHub Light", scheme: "light" },
];

export const DEFAULT_AUTO: Readonly<Record<Scheme, string>> = { dark: "k9s", light: "w9s-light" };

export const themeById = (id: string): ThemeInfo | undefined => THEMES.find((t) => t.id === id);

/** A theme id, "auto", or the names of the old two-theme model. */
export function themeId(v: unknown): string | undefined {
  if (typeof v !== "string") return undefined;
  const s = v.toLowerCase();
  if (s === "dark") return "k9s";
  if (s === "light") return "w9s-light";
  return s === "auto" || themeById(s) ? s : undefined;
}
