// The traffic map as a PNG. The SVG is drawn on a canvas shape by shape with the colours the page
// computed, so the whole map is in the picture (not only the part in view), in the current theme,
// and the content security policy needs no exception for a generated image.

const PAD = 16;
const HEAD = 46;
const MAX_SIDE = 8192;
const MAX_PIXELS = 40_000_000;

export interface MapBounds {
  x: number;
  y: number;
  width: number;
  height: number;
}

/** Twice the size of the screen for sharp text, less when the canvas would get too large. */
export const imageScale = (w: number, h: number): number => Math.min(2, MAX_SIDE / w, MAX_SIDE / h, Math.sqrt(MAX_PIXELS / (w * h)));

const num = (el: Element, name: string) => Number(el.getAttribute(name)) || 0;

export async function trafficPng(svg: SVGSVGElement, b: MapBounds, title: string, note: string): Promise<Blob> {
  const w = Math.max(b.width, 640) + 2 * PAD;
  const h = b.height + HEAD + PAD;
  const scale = imageScale(w, h);
  const canvas = document.createElement("canvas");
  canvas.width = Math.round(w * scale);
  canvas.height = Math.round(h * scale);
  const c = canvas.getContext("2d");
  if (!c) throw new Error("this browser cannot draw the image");
  const page = getComputedStyle(svg.parentElement!);
  c.scale(scale, scale);
  c.fillStyle = page.backgroundColor;
  c.fillRect(0, 0, w, h);

  c.textBaseline = "middle";
  c.fillStyle = page.color;
  c.font = `700 14px ${page.fontFamily}`;
  c.fillText(title, PAD, 18, w - 2 * PAD);
  c.font = `11px ${page.fontFamily}`;
  c.globalAlpha = 0.7;
  c.fillText(note, PAD, 36, w - 2 * PAD);
  c.globalAlpha = 1;

  c.translate(PAD - b.x, HEAD - b.y);
  draw(c, svg, 1);
  return new Promise((ok, fail) => canvas.toBlob((blob) => (blob ? ok(blob) : fail(new Error("the image could not be made"))), "image/png"));
}

function paint(c: CanvasRenderingContext2D, s: CSSStyleDeclaration, p: Path2D) {
  if (s.fill !== "none") {
    c.fillStyle = s.fill;
    c.fill(p);
  }
  if (s.stroke !== "none") {
    c.strokeStyle = s.stroke;
    c.lineWidth = parseFloat(s.strokeWidth) || 1;
    c.setLineDash(s.strokeDasharray === "none" ? [] : s.strokeDasharray.split(/[ ,]+/).map(parseFloat));
    c.stroke(p);
  }
}

/** The head of an arrow, which the page draws with an SVG marker. */
function arrowHead(c: CanvasRenderingContext2D, el: Element) {
  const id = /#([\w-]+)/.exec(el.getAttribute("marker-end") ?? "")?.[1];
  const shape = id && document.getElementById(id)?.firstElementChild;
  const n = (el.getAttribute("d") ?? "").match(/-?[\d.]+/g)?.map(Number) ?? [];
  if (!shape || n.length < 4) return;
  const [cx, cy, x, y] = n.slice(-4) as [number, number, number, number];
  c.save();
  c.translate(x, y);
  c.rotate(Math.atan2(y - cy, x - cx));
  c.setLineDash([]);
  c.fillStyle = getComputedStyle(shape).fill;
  c.fill(new Path2D("M -8 -2.8 L 1 0 L -8 2.8 Z"));
  c.restore();
}

function drawText(c: CanvasRenderingContext2D, el: Element, s: CSSStyleDeclaration) {
  let x = num(el, "x");
  const middle = s.dominantBaseline === "middle" || s.dominantBaseline === "central";
  c.textBaseline = middle ? "middle" : "alphabetic";
  c.textAlign = s.textAnchor === "middle" ? "center" : "left";
  for (const part of el.childNodes) {
    const own = part instanceof Element ? getComputedStyle(part) : s;
    if (part instanceof Element) x += num(part, "dx");
    const text = (part.textContent ?? "").trim();
    if (!text) continue;
    c.font = `${own.fontWeight} ${own.fontSize} ${own.fontFamily}`;
    if ("letterSpacing" in c) c.letterSpacing = own.letterSpacing === "normal" ? "0px" : own.letterSpacing;
    c.fillStyle = own.fill;
    c.fillText(text, x, num(el, "y"));
    x += c.measureText(text).width;
  }
}

function draw(c: CanvasRenderingContext2D, el: Element, alpha: number) {
  for (const k of el.children) {
    // The wide invisible line that takes clicks, the running dots and the buttons are not the map.
    if (k.matches("defs, title, .tm-edge-hit, .tm-edge-flow, .tm-zone-btn")) continue;
    const s = getComputedStyle(k);
    if (s.display === "none") continue;
    const a = alpha * Number(s.opacity);
    if (k.tagName === "g") {
      draw(c, k, a);
      continue;
    }
    c.globalAlpha = a;
    if (k.tagName === "text") {
      drawText(c, k, s);
      continue;
    }
    const p = k.tagName === "path" ? new Path2D(k.getAttribute("d") ?? "") : new Path2D();
    if (k.tagName === "circle") p.arc(num(k, "cx"), num(k, "cy"), num(k, "r"), 0, 7);
    if (k.tagName === "rect") p.roundRect(num(k, "x"), num(k, "y"), num(k, "width"), num(k, "height"), parseFloat(s.rx) || 0);
    paint(c, s, p);
    if (k.tagName === "path") arrowHead(c, k);
  }
}
