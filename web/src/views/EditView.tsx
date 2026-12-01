// YAML editor (k9s "e"): CodeMirror with vim keys in the frame. Ctrl-s and :w apply with
// server-side apply (:w stays, Ctrl-s and :wq go back), only :q goes back (asking first when
// changed): Esc is vim's alone and never leaves the editor. A Secret is
// fetched with its values (reveal), which live only in this view.

import { createEffect, createSignal, onCleanup, onMount, Show, type JSX } from "solid-js";
import { ApiError, applyYaml, errorText, getObjectYaml, objectPath, revealSecret } from "../api";
import { withStepUp } from "../auth/stepup";
import { Banner, Frame } from "../components/Frame";
import { ConfirmDialog, LeaveDialog } from "../components/Dialogs";
import type { Editor } from "../editor/cm";
import type { Binding } from "../keys";
import type { ResourceInfo } from "../resources";
import type { Route } from "../router";
import { disabledReason, hiddenActions, isSecretRes, takeReveal, writeErrorText } from "../writes";
import { useEnv, wireNs } from "./env";

type Phase = "disabled" | "confirm" | "loading" | "ready" | "error";

export function EditView(props: { route: Route; res: ResourceInfo }): JSX.Element {
  const env = useEnv();
  const ns = wireNs(props.route.ns);
  const name = props.route.name!;
  const path = objectPath(props.res, ns, name);
  const scope = ns ? `${ns}/${name}` : name;
  const secret = isSecretRes(props.res);
  const reason = disabledReason("edit", props.res, env.me.features);

  const [phase, setPhase] = createSignal<Phase>(reason ? "disabled" : secret && !takeReveal(path) ? "confirm" : "loading");
  const [err, setErr] = createSignal<string | null>(reason);
  const [busy, setBusy] = createSignal(false);
  const [dirty, setDirty] = createSignal(false);
  const [mode, setMode] = createSignal("-- NORMAL --");
  // "then" and "go" are where the person was heading when the editor asked.
  const [dialog, setDialog] = createSignal<{ kind: "conflict"; message: string; then: () => void } | { kind: "leave"; go: () => void } | null>(null);
  let host!: HTMLDivElement;
  let ed: Editor | undefined;
  let original = "";
  let alive = true;
  onCleanup(() => {
    alive = false;
    ed?.destroy();
    ed = undefined;
    original = "";
  });

  async function fetchYaml(): Promise<string> {
    if (secret) return (await withStepUp(() => revealSecret(path))).yaml;
    const r = await getObjectYaml(path);
    if (r.masked) throw new Error("the server masked some values; this object cannot be edited here");
    return r.yaml;
  }

  async function load() {
    setPhase("loading");
    setErr(null);
    try {
      const [mod, text] = await Promise.all([import("../editor/cm"), fetchYaml()]);
      if (!alive) return;
      original = text;
      ed = mod.createEditor(host, text, {
        onSave: () => void save(false),
        onChange: () => setDirty(ed?.value() !== original),
        onWrite: () => void save(false, () => {}),
        onQuit: leave,
        onWriteQuit: () => void save(false),
        onMode: setMode,
      });
      setPhase("ready");
      ed.focus();
    } catch (e) {
      if (!alive) return;
      setPhase("error");
      setErr(secret ? writeErrorText("reveal", e) : `cannot read ${props.res.kind} ${scope}: ${errorText(e)}`);
    }
  }
  onMount(() => phase() === "loading" && void load());

  // Leaving with changes that were not applied, by any route (:q, a command, a breadcrumb,
  // the browser's back, signing out), asks first; closing the tab gets the browser's prompt.
  onMount(() => {
    const off = env.router.setGuard((_to, go) => {
      if (!dirty()) return true;
      setDialog({ kind: "leave", go });
      return false;
    });
    const unload = (e: BeforeUnloadEvent) => {
      if (!dirty()) return;
      e.preventDefault();
      e.returnValue = "";
    };
    window.addEventListener("beforeunload", unload);
    onCleanup(() => {
      off();
      window.removeEventListener("beforeunload", unload);
    });
  });

  /** Applies the text, then goes: back one level, or to where the person was heading. */
  async function save(force: boolean, then: () => void = env.back) {
    if (!ed || busy()) return;
    setBusy(true);
    setErr(null);
    const text = ed.value();
    try {
      await withStepUp(() => applyYaml(path, text, force));
      if (!alive) return;
      original = text;
      setDirty(false);
      env.flash(`applied ${props.res.kind} ${scope}${force ? " (forced)" : ""}`);
      then();
    } catch (e) {
      if (!alive) return;
      if (e instanceof ApiError && e.code === "apply_conflict") setDialog({ kind: "conflict", message: e.message, then });
      else if (e instanceof ApiError && e.code === "masked_values")
        setErr("The YAML holds masked values (********). Masked values cannot be applied: they would overwrite the real data. Reveal the Secret (open it with e) and edit the real values.");
      else setErr(writeErrorText("apply", e));
    } finally {
      if (alive) setBusy(false);
      if (!dialog()) ed?.focus();
    }
  }

  function leave() {
    if (dialog()) return;
    env.back(); // with changes, the router's guard asks first
  }

  function act(b: Binding) {
    switch (b.action) {
      case "apply":
        if (phase() === "ready") void save(false);
        return;
      case "reveal":
        if (phase() === "confirm") void load();
        return;
      case "escape":
        // The editor is vim: Esc never leaves it, only :q does. Before it (reveal, loading, error), Esc goes back.
        if (phase() !== "ready") env.back();
        return;
    }
  }

  createEffect(() =>
    env.setView({
      ctxs: phase() === "confirm" ? ["global", "reveal", "editor"] : ["global", "editor"],
      helpTitle: "Edit",
      act,
      hidden: phase() === "ready" ? hiddenActions(props.res, env.me.features) : ["apply", ...hiddenActions(props.res, env.me.features)],
    }),
  );

  const closeDialog = () => {
    setDialog(null);
    queueMicrotask(() => ed?.focus());
  };

  return (
    <Frame title={{ name: "Edit", scope, count: dirty() ? "modified" : undefined, hint: phase() === "ready" ? "<ctrl-s> Apply  <:wq> Apply+Back  <:q> Back" : undefined }} class="frame-edit">
      <Show when={err()}>
        <Banner level="err">{err()}</Banner>
      </Show>
      <Show when={phase() === "confirm"}>
        <Banner level="warn">
          Editing {props.res.kind} {scope} shows its values in clear. Press &lt;enter&gt; to reveal them and edit, or &lt;esc&gt; to go back.
        </Banner>
      </Show>
      <Show when={secret && phase() === "ready"}>
        <Banner level="warn">Secret values are shown in clear (base64 in data). They are not stored; leaving this view drops them.</Banner>
      </Show>
      <Show when={phase() === "loading"}>
        <Banner level="info">Loading…</Banner>
      </Show>
      <Show when={busy()}>
        <Banner level="info">Applying…</Banner>
      </Show>
      <div ref={host} class="editor-host" />
      <Show when={phase() === "ready"}>
        <div class="editor-mode" aria-live="off">
          {mode()}
        </div>
      </Show>
      <Show when={dialog()} keyed>
        {(d) =>
          d.kind === "conflict" ? (
            <ConfirmDialog
              title="Apply conflict"
              danger
              confirmLabel="Force apply"
              message={
                <>
                  <p>Other field managers own fields this edit changes:</p>
                  <pre class="conflict">{d.message}</pre>
                  <p>Force apply takes ownership of these fields. The other managers (kubectl, a controller) may change them back on their next apply.</p>
                </>
              }
              onCancel={closeDialog}
              onConfirm={() => {
                setDialog(null);
                void save(true, d.then);
              }}
            />
          ) : (
            <LeaveDialog
              title={`Unsaved changes in ${props.res.kind} ${scope}`}
              message="The YAML has changes that were not applied."
              saveLabel="Apply"
              onCancel={closeDialog}
              onSave={() => {
                setDialog(null);
                void save(false, d.go);
              }}
              onDiscard={() => {
                setDialog(null);
                setDirty(false);
                d.go();
              }}
            />
          )
        }
      </Show>
    </Frame>
  );
}
