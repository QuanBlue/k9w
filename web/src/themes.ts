// The named themes. Their colours live in styles.css ([data-theme="<id>"] blocks; k9s and
// k9w Light are the light-dark() pairs on :root); this list only names them.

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
  { id: "monokai-pro", name: "Monokai Pro", scheme: "dark" },
  { id: "monokai-pro-machine", name: "Monokai Pro Machine", scheme: "dark" },
  { id: "monokai-pro-ristretto", name: "Monokai Pro Ristretto", scheme: "dark" },
  { id: "monokai-pro-spectrum", name: "Monokai Pro Spectrum", scheme: "dark" },
  { id: "catppuccin-frappe", name: "Catppuccin Frappé", scheme: "dark" },
  { id: "catppuccin-macchiato", name: "Catppuccin Macchiato", scheme: "dark" },
  { id: "rose-pine", name: "Rosé Pine", scheme: "dark" },
  { id: "rose-pine-moon", name: "Rosé Pine Moon", scheme: "dark" },
  { id: "everforest-dark", name: "Everforest Dark", scheme: "dark" },
  { id: "kanagawa", name: "Kanagawa", scheme: "dark" },
  { id: "ayu-dark", name: "Ayu Dark", scheme: "dark" },
  { id: "ayu-mirage", name: "Ayu Mirage", scheme: "dark" },
  { id: "night-owl", name: "Night Owl", scheme: "dark" },
  { id: "material-palenight", name: "Material Palenight", scheme: "dark" },
  { id: "tokyo-night-storm", name: "Tokyo Night Storm", scheme: "dark" },
  { id: "github-dark", name: "GitHub Dark", scheme: "dark" },
  { id: "horizon", name: "Horizon", scheme: "dark" },
  { id: "oxocarbon", name: "Oxocarbon", scheme: "dark" },
  { id: "iceberg", name: "Iceberg", scheme: "dark" },
  { id: "cobalt2", name: "Cobalt2", scheme: "dark" },
  { id: "teleport", name: "Teleport", scheme: "dark" },
  { id: "k9w-light", name: "k9w Light", scheme: "light" },
  { id: "solarized-light", name: "Solarized Light", scheme: "light" },
  { id: "gruvbox-light", name: "Gruvbox Light", scheme: "light" },
  { id: "catppuccin-latte", name: "Catppuccin Latte", scheme: "light" },
  { id: "github-light", name: "GitHub Light", scheme: "light" },
  { id: "rose-pine-dawn", name: "Rosé Pine Dawn", scheme: "light" },
  { id: "everforest-light", name: "Everforest Light", scheme: "light" },
  { id: "ayu-light", name: "Ayu Light", scheme: "light" },
  { id: "one-light", name: "One Light", scheme: "light" },
  { id: "tokyo-night-day", name: "Tokyo Night Day", scheme: "light" },
  { id: "monokai-pro-light", name: "Monokai Pro Light", scheme: "light" },
  { id: "papercolor-light", name: "PaperColor Light", scheme: "light" },
  { id: "alabaster", name: "Alabaster", scheme: "light" },
  { id: "kanagawa-lotus", name: "Kanagawa Lotus", scheme: "light" },
  { id: "teleport-light", name: "Teleport Light", scheme: "light" },
];

export const DEFAULT_AUTO: Readonly<Record<Scheme, string>> = { dark: "k9s", light: "k9w-light" };

export const themeById = (id: string): ThemeInfo | undefined => THEMES.find((t) => t.id === id);

/** A theme id, "auto", or the names of the old two-theme model. */
export function themeId(v: unknown): string | undefined {
  if (typeof v !== "string") return undefined;
  const s = v.toLowerCase();
  if (s === "dark") return "k9s";
  if (s === "light") return "k9w-light";
  return s === "auto" || themeById(s) ? s : undefined;
}
