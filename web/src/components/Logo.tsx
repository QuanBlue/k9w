// The W9s wordmark in the figlet "Graffiti" font, like the k9s logo: the "9s" is
// k9s's own, after a Graffiti W. Drawn as text in the theme's logo colour.

import type { JSX } from "solid-js";

export const LOGO: readonly string[] = [
  " __      __   ________",
  "/  \\    /  \\ /   __   \\______",
  "\\   \\/\\/   / \\____    /  ___/",
  " \\        /     /    /\\___ \\",
  "  \\__/\\  /     /____//____  >",
  "       \\/                  \\/",
];

export function Logo(props: { class?: string }): JSX.Element {
  return (
    <pre class={`logo ${props.class ?? ""}`} aria-label="w9s" role="img">
      {LOGO.join("\n")}
    </pre>
  );
}
