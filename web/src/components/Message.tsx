// A warning or an error, laid out to be read: what it is about in bold, then one sentence a
// line. Only the layout changes: the text of the element is the message itself, to the space.

import { For, Show, type JSX } from "solid-js";

/** The subject of a message ("delete", "cannot save cluster prod") and its sentences. */
export function splitMessage(text: string): { subject: string; lines: string[] } {
  const m = /^([^:.;([{\n]{1,60}:) (?=\S)/.exec(text);
  const subject = m ? m[0] : "";
  // After ";" whatever follows; after "." only a new sentence (not "e.g. x" nor "v1.2"), and
  // nothing inside brackets.
  const lines: string[] = [];
  let depth = 0;
  let from = subject.length;
  for (let i = from; i < text.length; i++) {
    const c = text[i]!;
    if ("([{".includes(c)) depth++;
    else if (")]}".includes(c)) depth = Math.max(0, depth - 1);
    else if (c === "\n" || (depth === 0 && text[i + 1] === " " && (c === ";" || (c === "." && /[A-Z]/.test(text[i + 2] ?? ""))))) {
      const end = c === "\n" ? i + 1 : i + 2;
      if (end >= text.length) break;
      lines.push(text.slice(from, end));
      from = end;
      i = end - 1;
    }
  }
  lines.push(text.slice(from));
  return { subject, lines };
}

export function Message(props: { text: string }): JSX.Element {
  const parts = () => splitMessage(props.text);
  return (
    <span class="msg">
      <Show when={parts().subject}>
        <b class="msg-subject">{parts().subject}</b>
      </Show>
      <For each={parts().lines}>{(l) => <span class="msg-line">{l}</span>}</For>
    </span>
  );
}
