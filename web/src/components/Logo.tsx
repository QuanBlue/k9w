// The K9w wordmark: "K9w" in the figlet "Graffiti" font with its default
// (smushed) layout, exactly as figlet draws it, like the k9s logo. Drawn as text
// in the theme's logo colour.

import type { JSX } from "solid-js";

export const LOGO: readonly string[] = [
  " ____  __ ________           ",
  "|    |/  /   __   \\__  _  ___",
  "|       /\\____    /\\ \\/ \\/  /",
  "|    \\  \\   /    /  \\      / ",
  "|____|\\_ \\ /____/    \\/\\  /  ",
  "        \\/              \\/   ",
];

export function Logo(props: { class?: string }): JSX.Element {
  return (
    <pre class={`logo ${props.class ?? ""}`} aria-label="k9w" role="img">
      {LOGO.join("\n")}
    </pre>
  );
}
