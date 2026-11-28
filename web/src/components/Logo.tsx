// The W9S wordmark: solid block letters of even height, slanted like the k9s logo, drawn
// as one SVG path in the theme's logo colour (crisp at any zoom, no font involved).

import type { JSX } from "solid-js";
import { logoRects, SLANT } from "./logo-shape";

const RECTS = logoRects();
const W = Math.max(...RECTS.map(([x, , w]) => x + w));
const H = Math.max(...RECTS.map(([, y, , h]) => y + h));
// Adjacent runs share edges; one path avoids hairline seams between them.
const D = RECTS.map(([x, y, w, h]) => `M${x} ${y}h${w}v${h}h${-w}z`).join("");

export function Logo(props: { class?: string }): JSX.Element {
  return (
    <svg class={`logo ${props.class ?? ""}`} viewBox={`0 0 ${W + H * SLANT} ${H}`} aria-hidden="true">
      <path d={D} transform={`translate(${H * SLANT} 0) skewX(${(-Math.atan(SLANT) * 180) / Math.PI})`} />
    </svg>
  );
}
