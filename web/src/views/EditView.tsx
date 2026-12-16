// YAML editor (k9s "e"): CodeMirror with vim keys in the frame. Ctrl-s and :w replace the
// object, as kubectl edit does (:w stays, Ctrl-s and :wq go back), only :q goes back (asking
// first when changed): Esc is vim's alone and never leaves the editor. A save refused because
// the object changed meanwhile offers a reload or a diff, never an overwrite. A Secret is
// fetched with its values (reveal), which live only in this view.

import { createEffect, createSignal, onCleanup, onMount, Show, type JSX } from "solid-js";
import { ApiError, applyYaml, getObjectYaml, objectPath, revealSecret } from "../api";
import { classifyApiError, isAbortError, type ViewProblemInfo } from "../apiProblem";
import { withStepUp } from "../auth/stepup";
import { Banner, Frame } from "../components/Frame";
import { LeaveDialog } from "../components/Dialogs";
import { ViewProblem, ViewWaiting } from "../components/ViewStatus";
import type { Editor } from "../editor/cm";
import type ConflictDialogType from "../editor/ConflictDialog";
import { readVim, writeVim } from "../editor/vimPref";
import { withRetryCtx, type Binding } from "../keys";
import { onPrefsApplied } from "../prefsBus";
import type { ResourceInfo } from "../resources";
import type { Route } from "../router";
import { trackViewLoading, useSlowWait } from "../viewLoad";
import { disabledReason, hiddenActions, isSecretRes, takeReveal, writeErrorText } from "../writes";
import { useEnv, wireNs } from "./env";
import { goneText, useGone } from "./gone";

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
  const [loadProblem, setLoadProblem] = createSignal<ViewProblemInfo | null>(null);
  const [busy, setBusy] = createSignal(false);
  const [dirty, setDirty] = createSignal(false);
  const [vimOn, setVimOn] = createSignal(readVim());
  const [mode, setMode] = createSignal(vimOn() ? "-- NORMAL --" : "");
  onCleanup(
    onPrefsApplied(() => {
      const next = readVim();
      setVimOn(next);
      ed?.setVim(next);
      if (!next) setMode("");
    }),
  );
  // "then" and "go" are where the person was heading when the editor asked.
  const [dialog, setDialog] = createSignal<
    { kind: "conflict"; message: string; theirs: string; mine: string; View: typeof ConflictDialogType } | { kind: "leave"; go: () => void } | null
  >(null);
  const gone = useGone(env, props.res, ns, name, !reason);
  const isWaiting = () => phase() === "loading";
  trackViewLoading(isWaiting);
  const wait = useSlowWait(isWaiting);
  let host!: HTMLDivElement;
  let ed: Editor | undefined;
  let original = "";
  let alive = true;
  let loadCtrl: AbortController | undefined;
  onCleanup(() => {
    alive = false;
    loadCtrl?.abort();
    ed?.destroy();
    ed = undefined;
    original = "";
  });

  async function fetchYaml(signal?: AbortSignal): Promise<string> {
    if (secret) return (await withStepUp(() => revealSecret(path, { signal }), `reveal ${props.res.kind} ${scope}`)).yaml;
    const r = await getObjectYaml(path, { signal });
    if (r.masked) throw new Error("the server masked some values; this object cannot be edited here");
    return r.yaml;
  }

  async function load() {
    loadCtrl?.abort();
    const ctrl = new AbortController();
    loadCtrl = ctrl;
    setPhase("loading");
    setErr(null);
    setLoadProblem(null);
    try {
      const [mod, text] = await Promise.all([import("../editor/cm"), fetchYaml(ctrl.signal)]);
      if (!alive || ctrl.signal.aborted) return;
      original = text;
      ed = mod.createEditor(
        host,
        text,
        {
          onSave: () => void save(env.back),
          onChange: () => setDirty(ed?.value() !== original),
          onWrite: () => void save(null),
          onQuit: leave,
          onWriteQuit: () => void save(env.back),
          onMode: setMode,
        },
        { vim: vimOn() },
      );
      setPhase("ready");
      ed.focus();
    } catch (e) {
      if (!alive || ctrl.signal.aborted || isAbortError(e)) return;
      setPhase("error");
      const p = classifyApiError(e, { prefix: `cannot read ${props.res.kind} ${scope}: ` });
      const finalProb: ViewProblemInfo = secret && p.kind === "error" ? { kind: "error", title: writeErrorText("reveal", e) } : p;
      setLoadProblem(finalProb);
      setErr(finalProb.title);
    } finally {
      if (loadCtrl === ctrl) loadCtrl = undefined;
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

  /** Saves the text, then goes: back one level, or to where the person was heading.
   * then null: stays in the editor (:w). */
  async function save(then: (() => void) | null) {
    if (!ed || busy()) return;
    if (ed.value() === original) {
      env.flash("no changes to apply");
      if (then) then();
      return;
    }
    setBusy(true);
    setErr(null);
    try {
      for (let attempt = 0; ; attempt++) {
        const text = ed.value();
        try {
          const res = await withStepUp(() => applyYaml(path, text), `apply ${props.res.kind} ${scope}`);
          if (!alive) return;
          env.flash(`applied ${props.res.kind} ${scope}`, "ok");
          if (then) {
            original = text;
            setDirty(false);
            then();
          } else await adopt(text, res);
          return;
        } catch (e) {
          if (!alive) return;
          if (!(e instanceof ApiError) || e.code !== "edit_conflict") throw e;
          const { rebase } = await import("../editor/conflict");
          const theirs = await fetchYaml();
          if (!alive) return;
          // Only the status or bookkeeping moved (a controller at work): save on top of it.
          const moved = attempt < 3 ? rebase(original, ed.value(), theirs) : null;
          if (moved !== null) {
            original = theirs;
            ed.setValue(moved);
            continue;
          }
          const View = (await import("../editor/ConflictDialog")).default;
          if (alive) setDialog({ kind: "conflict", message: e.message, theirs, mine: ed.value(), View });
          return;
        }
      }
    } catch (e) {
      if (!alive) return;
      if (e instanceof ApiError && e.code === "masked_values")
        setErr("The YAML holds masked values (********). Masked values cannot be applied: they would overwrite the real data. Reveal the Secret (open it with e) and edit the real values.");
      else if (e instanceof ApiError && (e.code === "object_deleted" || e.code === "missing_resource_version")) setErr(`apply failed: ${e.message}`);
      else setErr(writeErrorText("apply", e));
    } finally {
      if (alive) setBusy(false);
      if (!dialog()) ed?.focus();
    }
  }

  /** After :w, the buffer becomes the object the server stored, so that the next save
   * builds on its version. Text typed meanwhile is kept. */
  async function adopt(sent: string, res: { yaml: string; masked?: boolean }) {
    let stored = res.yaml;
    try {
      if (res.masked || secret) stored = await fetchYaml(); // the answer to a Secret hides its values
    } catch {
      if (alive) setErr("applied, but the object could not be read again: reload the view before the next save");
      original = sent;
      setDirty(ed?.value() !== original);
      return;
    }
    if (!alive || !ed) return;
    original = stored;
    if (ed.value() === sent) ed.setValue(stored);
    else {
      const { withVersionOf } = await import("../editor/conflict");
      const next = ed && withVersionOf(ed.value(), stored);
      if (next) ed?.setValue(next);
    }
    setDirty(ed?.value() !== original);
  }

  /** The conflict dialog's reload: their object replaces the buffer. */
  function reload(theirs: string) {
    original = theirs;
    ed?.setValue(theirs);
    setDirty(false);
    setErr(null);
    closeDialog();
    env.flash(`reloaded ${props.res.kind} ${scope}: your edits were dropped`, "warn");
  }

  function toggleVim() {
    const next = !vimOn();
    setVimOn(next);
    writeVim(next);
    ed?.setVim(next);
    if (!next) setMode("");
    ed?.focus();
  }

  /** Re-fetches the latest resourceVersion and applies the user's YAML on top. */
  async function overwriteCluster(mine: string) {
    if (!ed || busy()) return;
    setBusy(true);
    setErr(null);
    let readyToSave = false;
    try {
      const [{ withVersionOf }, latest] = await Promise.all([import("../editor/conflict"), fetchYaml()]);
      if (!alive || !ed) return;
      const merged = withVersionOf(mine, latest);
      if (!merged) {
        setErr("cannot overwrite automatically: add or update metadata.resourceVersion manually and apply again");
        closeDialog();
        return;
      }
      original = latest;
      ed.setValue(merged);
      setDirty(ed.value() !== original);
      closeDialog();
      readyToSave = true;
    } catch (e) {
      if (alive) setErr(writeErrorText("apply", e));
      closeDialog();
    } finally {
      if (alive) setBusy(false);
    }
    if (readyToSave && alive) await save(null);
  }

  function leave() {
    if (dialog()) return;
    env.back(); // with changes, the router's guard asks first
  }

  function act(b: Binding) {
    switch (b.action) {
      case "apply":
        if (phase() === "ready") void save(env.back);
        return;
      case "exWrite":
        if (phase() === "ready") void save(null);
        return;
      case "exWriteQuit":
        if (phase() === "ready") void save(env.back);
        return;
      case "exQuit":
        if (phase() === "ready") leave();
        else env.back();
        return;
      case "reveal":
        if (phase() === "confirm") void load();
        return;
      case "retry":
        if (phase() === "error") void load();
        return;
      case "escape":
        // In Vim mode Esc stays in Vim while editing; in standard mode (or non-ready phases) Esc goes back.
        if (phase() !== "ready" || !vimOn()) leave();
        return;
    }
  }

  createEffect(() =>
    env.setView({
      ctxs: withRetryCtx(phase() === "confirm" ? ["global", "reveal", "editor"] : ["global", "editor"], phase() === "error"),
      helpTitle: "Edit",
      act,
      hidden: phase() === "ready" ? hiddenActions(props.res, env.me.features) : ["apply", ...hiddenActions(props.res, env.me.features)],
    }),
  );

  function closeDialog() {
    setDialog(null);
    queueMicrotask(() => ed?.focus());
  }

  return (
    <Frame title={{ name: "Edit", scope, count: dirty() ? "modified" : undefined, extra: gone() ? "[deleted]" : undefined, hint: phase() === "ready" ? (vimOn() ? "<ctrl-s> Apply  <:w> Save  <:wq> Apply+Back  <:q> Back" : "<ctrl-s> Apply & Back  <esc> Back") : undefined }} class="frame-edit">
      <Show when={err() && phase() !== "error"}>
        <Banner level="err">{err()}</Banner>
      </Show>
      <Show when={phase() === "error" && loadProblem()}>
        {(p) => <ViewProblem problem={p()} onRetry={() => void load()} retryKey backHint />}
      </Show>
      <Show when={gone()}>
        {(g) => <Banner level="warn">{goneText(g(), `${props.res.kind} ${scope}`)} The text is kept so you can copy it; it cannot be saved. &lt;:q&gt; leaves.</Banner>}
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
        <ViewWaiting slow={wait.slow()} elapsed={wait.elapsed()} label="Loading…" skeleton />
      </Show>
      <Show when={busy()}>
        <Banner level="info">Applying…</Banner>
      </Show>
      <div ref={host} class="editor-host" />
      <Show when={phase() === "ready"}>
        <div class="editor-bar">
          <div class="editor-mode" aria-live="off">
            {vimOn() ? mode() : "-- STANDARD --"}
          </div>
          <div class="editor-acts" role="toolbar" aria-label="Editor actions">
            <button type="button" class="btn btn-dim editor-vim" aria-pressed={vimOn()} title="Toggle Vim keybindings" onClick={toggleVim}>
              Vim: <span class={vimOn() ? "set-val-on" : "set-val-off"}>{vimOn() ? "On" : "Off"}</span>
            </button>
            <button type="button" class="btn btn-save editor-apply" disabled={!dirty() || busy()} title="Apply changes and stay (:w)" onClick={() => void save(null)}>
              &lt;Apply&gt;
            </button>
            <button type="button" class="btn editor-apply-back" disabled={!dirty() || busy()} title="Apply changes and go back (Ctrl+S / :wq)" onClick={() => void save(env.back)}>
              &lt;Apply &amp; Back&gt;
            </button>
            <button type="button" class="btn btn-dim editor-cancel" onClick={leave}>
              &lt;Cancel&gt;
            </button>
          </div>
        </div>
      </Show>
      <Show when={dialog()} keyed>
        {(d) =>
          d.kind === "conflict" ? (
            <d.View
              title={`${props.res.kind} ${scope} changed`}
              message={d.message}
              theirs={d.theirs}
              mine={d.mine}
              onReload={() => reload(d.theirs)}
              onCopyMine={() =>
                void navigator.clipboard?.writeText(d.mine).then(
                  () => env.flash("copied your YAML"),
                  () => env.flash("could not copy YAML", "warn"),
                )
              }
              onOverwrite={() => void overwriteCluster(d.mine)}
              onClose={closeDialog}
            />
          ) : (
            <LeaveDialog
              title={`Unsaved changes in ${props.res.kind} ${scope}`}
              message="The YAML has changes that were not applied."
              saveLabel="Apply"
              onCancel={closeDialog}
              onSave={() => {
                setDialog(null);
                void save(d.go);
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
