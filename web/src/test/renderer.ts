// A Solid renderer without a DOM, so that tests can mount real views in node:
// vite.config.ts compiles .tsx against it when Vitest runs.
import { createRenderer } from "solid-js/universal";

export interface Node {
  tag: string;
  text?: string;
  props: Record<string, any>;
  kids: Node[];
  parent?: Node;
  focus(): void;
}

export const createNode = (tag: string, text?: string): Node => ({ tag, text, props: {}, kids: [], focus() {} });

const renderer = createRenderer<Node>({
  createElement: (tag) => createNode(tag),
  createTextNode: (v) => createNode("#text", String(v)),
  replaceText: (n, v) => void (n.text = String(v)),
  isTextNode: (n) => n.tag === "#text",
  setProperty: (n, k, v) => void (n.props[k] = v),
  insertNode: (p, n, anchor) => {
    n.parent = p;
    const i = anchor ? p.kids.indexOf(anchor) : -1;
    if (i < 0) p.kids.push(n);
    else p.kids.splice(i, 0, n);
  },
  removeNode: (p, n) => {
    const i = p.kids.indexOf(n);
    if (i >= 0) p.kids.splice(i, 1);
  },
  getParentNode: (n) => n.parent,
  getFirstChild: (n) => n.kids[0],
  getNextSibling: (n) => n.parent?.kids[n.parent.kids.indexOf(n) + 1],
});

export const { render, effect, memo, createComponent, createElement, createTextNode, insertNode, insert, spread, setProp, mergeProps, use } = renderer;

export const textOf = (n: Node): string => (n.text ?? "") + n.kids.map(textOf).join("");

export function findAll(n: Node, tag: string): Node[] {
  return [...(n.tag === tag ? [n] : []), ...n.kids.flatMap((k) => findAll(k, tag))];
}
