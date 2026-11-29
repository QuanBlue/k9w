// The K9w wordmark in the figlet "Graffiti" font, like the k9s logo: the "9" is
// k9s's own, between a Graffiti K and a lowercase Graffiti w. Drawn as text in the
// theme's logo colour.

import type { JSX } from "solid-js";

export const LOGO: readonly string[] = [
  " ____  __.  ________           ",
  "|    |/ _| /   __   \\ __  _  __",
  "|      <   \\____    / \\ \\/ \\/ /",
  "|    |  \\     /    /   \\     / ",
  "|____|__ \\   /____/     \\/\\_/  ",
  "        \\/                     ",
];

export function Logo(props: { class?: string }): JSX.Element {
  return (
    <pre class={`logo ${props.class ?? ""}`} aria-label="k9w" role="img">
      {LOGO.join("\n")}
    </pre>
  );
}
