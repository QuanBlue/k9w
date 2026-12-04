// ":about": what k9w is, which build is running, where the code lives, and a nudge to
// star it. Rendered as terminal output inside the shared Modal; s, c and Esc work.

import { For, onCleanup, onMount, Show, type JSX } from "solid-js";
import type { ClusterInfo, Me } from "../api";
import { ClusterMark } from "./ClusterMark";
import { Modal } from "./Dialogs";
import { Hint } from "./MenuBox";
import { LOGO } from "./Logo";

export const REPO_URL = "https://github.com/QuanBlue/k9w";
export const AUTHOR_URL = "https://github.com/QuanBlue";
const SITE_URL = "https://k9w.thanhquan.dev/";
const K9S_URL = "https://k9scli.io";

type Row = { key: string; value: string; href?: string };

export function aboutRows(me: Pick<Me, "version" | "k8sVersion" | "cluster" | "mode">): Row[] {
  const rows: Row[] = [
    { key: "tagline", value: "k9s for the web: the keyboard-first k9s workflow for Kubernetes, in a browser tab" },
    { key: "version", value: me.version || "unknown" },
  ];
  if (me.k8sVersion) rows.push({ key: "kubernetes", value: me.k8sVersion });
  if (me.cluster) rows.push({ key: "cluster", value: me.cluster });
  if (me.mode) rows.push({ key: "mode", value: me.mode });
  rows.push(
    { key: "license", value: "Apache-2.0" },
    { key: "repository", value: REPO_URL, href: REPO_URL },
    { key: "issues", value: `${REPO_URL}/issues`, href: `${REPO_URL}/issues` },
    { key: "releases", value: `${REPO_URL}/releases`, href: `${REPO_URL}/releases` },
    { key: "website", value: SITE_URL, href: SITE_URL },
    { key: "author", value: "QuanBlue", href: AUTHOR_URL },
    { key: "built with", value: "Go, client-go, SolidJS, xterm.js, CodeMirror" },
    { key: "inspired by", value: "k9s (k9scli.io)", href: K9S_URL },
  );
  return rows;
}

export function About(props: { me: Me; cluster?: ClusterInfo; onClose: () => void; onFlash?: (text: string) => void }): JSX.Element {
  let el!: HTMLDivElement;
  onMount(() => {
    // Opened from the command bar, which hands the focus back to the view as it
    // closes: take the focus after that, and close on Esc wherever the focus is.
    el.focus();
    const raf = requestAnimationFrame(() => el.isConnected && el.focus());
    const onKey = (e: KeyboardEvent) => {
      if (e.key !== "Escape" || e.defaultPrevented || el.contains(e.target as Node)) return;
      e.preventDefault();
      e.stopPropagation();
      props.onClose();
    };
    document.addEventListener("keydown", onKey, true);
    onCleanup(() => {
      cancelAnimationFrame(raf);
      document.removeEventListener("keydown", onKey, true);
    });
  });
  const star = () => window.open(REPO_URL, "_blank", "noopener,noreferrer");
  const copy = () => {
    navigator.clipboard.writeText(REPO_URL).then(
      () => props.onFlash?.("copied the repository URL"),
      () => props.onFlash?.("could not copy: select the URL and copy it by hand"),
    );
  };
  return (
    <Modal
      title="About"
      onCancel={props.onClose}
      foot={
        <>
          <button type="button" class="link" tabindex="-1" onMouseDown={(e) => e.preventDefault()} onClick={star}>
            <Hint k="s">star on GitHub</Hint>
          </button>
          <button type="button" class="link" tabindex="-1" onMouseDown={(e) => e.preventDefault()} onClick={copy}>
            <Hint k="c">copy repo URL</Hint>
          </button>
          <button type="button" class="link" tabindex="-1" onMouseDown={(e) => e.preventDefault()} onClick={props.onClose}>
            <Hint k="esc">close</Hint>
          </button>
        </>
      }
    >
      <div
        class="about"
        tabindex="-1"
        ref={el}
        onKeyDown={(e) => {
          if (e.ctrlKey || e.metaKey || e.altKey) return;
          if (e.key === "s") {
            e.preventDefault();
            star();
          } else if (e.key === "c") {
            e.preventDefault();
            copy();
          } else if (e.key === "q") {
            e.preventDefault();
            props.onClose();
          }
        }}
      >
        <div class="about-cmd">$ k9w --about</div>
        <pre class="logo about-logo" aria-label="k9w" role="img">
          {LOGO.join("\n")}
        </pre>
        <dl class="about-rows">
          <For each={aboutRows(props.me)}>
            {(r) => (
              <div class="about-row">
                <dt>{r.key}</dt>
                <dd>
                  {r.href ? (
                    <a href={r.href} target="_blank" rel="noopener noreferrer">
                      {r.value}
                    </a>
                  ) : (
                    r.value
                  )}
                  <Show when={r.key === "cluster"}>
                    {" "}
                    <ClusterMark cluster={props.cluster} />
                  </Show>
                </dd>
              </div>
            )}
          </For>
        </dl>
        <div class="about-star">★ If k9w helps you, star it on GitHub — it helps others find it.</div>
        <div class="about-actions">
          <a class="about-btn" href={REPO_URL} target="_blank" rel="noopener noreferrer">
            ★ Star on GitHub
          </a>
        </div>
      </div>
    </Modal>
  );
}
