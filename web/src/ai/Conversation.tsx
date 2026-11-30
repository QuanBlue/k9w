// The assistant's conversation: status line, transcript, context chip, input. One component
// for both shells (the panel next to a view, and the full-screen view); the conversation
// itself lives in the store, so nothing here owns state worth losing.

import { NO_PROVIDER, hasProvider } from "./visibility";
import { createEffect, createMemo, createSignal, For, Index, on, onCleanup, onMount, Show, type Accessor, type JSX } from "solid-js";
import { isTypingTarget } from "../keys";
import { Banner, Frame } from "../components/Frame";
import { BlockLogo } from "../components/BlockLogo";
import type { Registry } from "../resources";
import type { Route } from "../router";
import { shownTracker } from "./guard";
import { aiKey, optionKey, type KeyState } from "./input";
import { toolFacts } from "./tool";
import { cardRoute, toolLink } from "./links";
import { keyNote, UNAVAILABLE, usable } from "./models";
import { Markdown } from "./Markdown";
import { ProposalCard } from "./Proposal";
import { confirmBlock } from "./propose";
import { visible } from "./safe";
import { pendingProposal, pendingQuestion, shownItems } from "./state";
import type { Store } from "./store";
import type { Item, ToolEvent, ViewContext } from "./wire";

export type Mode = "panel" | "full";

/** One is shown on the welcome screen. */
const TIPS = [
  "The row selected in the view goes with your question as context; x drops it.",
  "Every change is a proposal: nothing happens until you confirm it with y.",
  "ctrl-l starts a new conversation.",
  "Ask about a failing pod: it reads the events and logs for you.",
  "tab goes back to the view and keeps the panel open.",
];

export interface ConversationProps {
  store: Store;
  mode: Mode;
  /** What the person is looking at, for the context chip. */
  context: Accessor<ViewContext | null>;
  reg: Accessor<Registry | null>;
  /** Jump to an object's view. */
  open: (r: Route) => void;
  onClose: () => void;
  onToggleSize: () => void;
  /** Give the keyboard back to the view, leaving the panel open. */
  onFocusView: () => void;
  /** The keyboard focus moved into or out of the assistant. */
  onFocusChange: (inside: boolean) => void;
  /** Open "My API keys" (:aikeys); offered in the model list when a provider takes personal keys. */
  onKeys?: () => void;
}

/** When each proposal card was first on screen: its confirm keys wait (guard.ts). Survives panel/full toggles. */
const shownCards = shownTracker();

/** The sentence behind the read-only badge. */
const READ_ONLY_NOTE = "server is read-only: proposals are advice only";

/** Braille frames of the spinner of a read that is running. */
const SPIN = ["⠋", "⠙", "⠹", "⠸", "⠼", "⠴", "⠦", "⠧", "⠇", "⠏"];
const reducedMotion = () => typeof matchMedia === "function" && matchMedia("(prefers-reduced-motion: reduce)").matches;

const MAX_INPUT = 8000;
const INPUT_MAX_PX = 160;

function chipLabel(c: ViewContext): string {
  const res = c.gvr.split("/").pop() ?? "";
  const what = [c.namespace, res, c.name].filter(Boolean).join("/");
  return `${what || "cluster"} · ${c.view}`;
}

export function Conversation(props: ConversationProps): JSX.Element {
  const st = props.store;
  const s = st.state;
  let root!: HTMLDivElement;
  let logEl!: HTMLDivElement;
  let input: HTMLTextAreaElement | undefined;
  const [draft, setDraft] = createSignal("");
  const [stick, setStick] = createSignal(true);
  const [picking, setPicking] = createSignal(false);
  const [pickAt, setPickAt] = createSignal(0);
  const [typed, setTyped] = createSignal("");
  const [hint, setHint] = createSignal("");
  const [now, setNow] = createSignal(Date.now());
  const [dismissed, setDismissed] = createSignal("");
  /** Every tool line shows its details (t). */
  const [toolsOpen, setToolsOpen] = createSignal(false);
  const [inside, setInside] = createSignal(false);
  /** The pending card has been on screen long enough to be confirmed. */
  const [armed, setArmed] = createSignal(false);

  const info = () => st.info();
  const ready = () => !!info() && st.noticeAccepted();
  const chip = createMemo(() => {
    const c = props.context();
    return c && JSON.stringify(c) !== dismissed() ? c : null;
  });
  const card = createMemo(() => pendingProposal(s()));
  const question = createMemo(() => pendingQuestion(s()));
  const shown = createMemo(() => {
    const { from, hidden } = shownItems(s().items);
    return { hidden, items: s().items.slice(from) };
  });

  // ---- focus ----
  function focusInput() {
    queueMicrotask(() => (input?.isConnected ? input.focus({ preventScroll: true }) : root?.focus({ preventScroll: true })));
  }
  function setInsideNow(v: boolean) {
    if (inside() === v) return;
    setInside(v);
    props.onFocusChange(v);
  }
  onMount(() => {
    const fin = () => setInsideNow(true);
    const fout = (e: FocusEvent) => setInsideNow(!!e.relatedTarget && root.contains(e.relatedTarget as Node));
    root.addEventListener("focusin", fin);
    root.addEventListener("focusout", fout);
    document.addEventListener("keydown", onKey, true);
    onCleanup(() => {
      root.removeEventListener("focusin", fin);
      root.removeEventListener("focusout", fout);
      document.removeEventListener("keydown", onKey, true);
      props.onFocusChange(false);
    });
    void st.load();
    focusInput();
  });
  // The input exists once the notice is accepted.
  createEffect(on(ready, (r) => r && focusInput()));

  // ---- transcript scrolling ----
  function onScroll() {
    setStick(logEl.scrollTop + logEl.clientHeight >= logEl.scrollHeight - 8);
  }
  createEffect(() => {
    s();
    if (stick()) queueMicrotask(() => logEl && (logEl.scrollTop = logEl.scrollHeight));
  });

  // ---- proposal clock and focus ----
  createEffect(() => {
    if (!card()) return;
    setNow(Date.now());
    const t = setInterval(() => setNow(Date.now()), 1000);
    onCleanup(() => clearInterval(t));
  });
  createEffect(
    on(
      () => card()?.id,
      (id) => {
        setTyped("");
        setHint("");
        if (id) {
          shownCards.see(id);
          const wait = shownCards.waitMs(id);
          setArmed(wait === 0);
          if (wait > 0) {
            const t = setTimeout(() => setArmed(true), wait + 20); // a timer may fire a hair early: allowed() would still say no
            onCleanup(() => clearTimeout(t));
          }
        }
        if (!id || !inside()) return;
        const c = card()!;
        // y and n need the input out of the way; a name to type needs its own field.
        queueMicrotask(() => {
          const name = root.querySelector<HTMLInputElement>(".ai-name");
          if (c.typeName && c.executable && name) name.focus({ preventScroll: true });
          else if (draft() === "") root.focus({ preventScroll: true });
        });
      },
    ),
  );

  // ---- actions ----
  function clearDraft() {
    setDraft("");
    if (input) {
      input.value = "";
      input.style.height = "auto";
    }
  }

  function submit() {
    const text = draft().trim();
    const cur = s();
    setHint("");
    if (cur.running) return setHint("an answer is on its way: wait for it, or press ctrl-c to stop it");
    if (cur.waiting === "proposal") {
      if (!text) return setHint("press y to confirm or n to reject; typed text is sent as the reason for rejecting");
      st.reject(text);
      return clearDraft();
    }
    if (!text) return;
    if (cur.waiting === "question") {
      st.answer(text);
      return clearDraft();
    }
    if (!cur.model) return setHint("no model is configured on this server");
    if (model() && !usable(model()!)) return setHint(UNAVAILABLE);
    st.ask(text, chip() ?? undefined);
    clearDraft();
    setStick(true);
  }

  /** A confirm or force that may not act yet (the card just appeared, or the key is repeating) does nothing. */
  function tooSoon(id: string, repeat: boolean): boolean {
    if (shownCards.allowed(id, repeat)) return false;
    if (!repeat) setHint("this proposal just appeared: read it, then press again");
    return true;
  }

  function confirm(repeat = false) {
    const c = card();
    if (!c || tooSoon(c.id, repeat)) return;
    const why = confirmBlock(c, typed(), Date.now());
    if (why) {
      setHint(why === "expired" ? "this proposal has expired" : why);
      if (c.typeName && c.executable) root.querySelector<HTMLInputElement>(".ai-name")?.focus({ preventScroll: true });
      return;
    }
    setHint("");
    setTyped("");
    void st.confirm();
  }

  /** The second, explicit confirmation of an apply that conflicted with another field manager. */
  function force(repeat = false) {
    const c = card();
    if (!c || tooSoon(c.id, repeat)) return;
    if (!st.conflicts()[c.id]) return setHint("nothing to force: f applies over a field conflict after y reported one");
    setHint("");
    void st.confirm(true);
  }

  function scroll(by: "down" | "up" | "top" | "bottom" | "pageDown" | "pageUp") {
    const page = Math.max(40, logEl.clientHeight - 36);
    const line = 36;
    const to = { down: logEl.scrollTop + line, up: logEl.scrollTop - line, pageDown: logEl.scrollTop + page, pageUp: logEl.scrollTop - page, top: 0, bottom: logEl.scrollHeight }[by];
    logEl.scrollTop = to;
  }

  function openCard() {
    const c = card();
    const r = c ? cardRoute(c, props.reg()!) : null;
    if (r) props.open(r);
  }

  // ---- keys: the assistant's own, in the capture phase so the page's shortcuts never see them ----
  function onKey(e: KeyboardEvent) {
    if (e.defaultPrevented || e.isComposing) return;
    if (!(props.mode === "full" || inside())) return;
    // A dialog, the help, the guide or the theme picker on top owns the keys.
    if (document.querySelector("[data-modal], [data-stepup], .overlay")) return;
    const consume = () => (e.preventDefault(), e.stopPropagation());

    // The one-time notice about where the data goes.
    if (info() && !st.noticeAccepted()) {
      if (e.key === "Enter") (consume(), st.acceptNotice());
      else if (e.key === "Escape") (consume(), props.onClose());
      return;
    }
    // The model list.
    if (picking()) {
      const ms = info()?.models ?? [];
      const n = ms.length;
      let handled = true;
      if (e.ctrlKey || e.metaKey || e.altKey) return;
      if (e.key === "j" || e.key === "ArrowDown") setPickAt((i) => Math.min(n - 1, i + 1));
      else if (e.key === "k" || e.key === "ArrowUp") setPickAt((i) => Math.max(0, i - 1));
      else if (e.key === "Enter") choose(pickAt());
      else if (e.key === "Escape" || e.key === "m") setPicking(false);
      else if (e.key === "a" && offerKeys()) (setPicking(false), props.onKeys?.());
      else if (/^[1-9]$/.test(e.key) && Number(e.key) <= n) choose(Number(e.key) - 1);
      else handled = false;
      if (handled) consume();
      return;
    }
    const t = e.target as HTMLElement | null;
    // The name field of a proposal: Enter confirms, Esc steps out, the rest types.
    if (t?.classList?.contains("ai-name")) {
      if (e.key === "Enter") (consume(), confirm(e.repeat));
      else if (e.key === "Escape") (consume(), root.focus({ preventScroll: true }));
      return;
    }
    // A tool line has the focus: Enter and Space open its details (its own handler).
    if (t?.classList?.contains("ai-tool-row") && (e.key === "Enter" || e.key === " ")) return;
    const typing = t === input;
    if (!typing && isTypingTarget(t)) return; // the command bar, a dialog field...
    if (!ready()) {
      if (e.key === "Escape") (consume(), props.onClose());
      return;
    }
    const ks: KeyState = {
      typing,
      empty: draft() === "",
      selection: !!input && input.selectionStart !== input.selectionEnd,
      running: s().running,
      waiting: s().waiting,
      options: question()?.options.length ?? 0,
    };
    const cmd = aiKey(e, ks);
    if (!cmd) return;
    consume();
    switch (cmd.cmd) {
      case "send":
        return submit();
      case "leave":
        input?.blur();
        return root.focus({ preventScroll: true });
      case "close":
        return props.onClose();
      case "stop":
        return st.stop();
      case "pick":
        return st.answer("", cmd.n - 1);
      case "yes":
        if (card() && st.conflicts()[card()!.id]) return setHint("a field conflict: press f to force apply, or n to reject");
        return confirm(e.repeat);
      case "force":
        return force(e.repeat);
      case "no":
        return st.reject();
      case "new":
        st.newConversation();
        clearDraft();
        setStick(true);
        return focusInput();
      case "model":
        setPickAt(Math.max(0, (info()?.models ?? []).findIndex((m) => m.ref === s().model)));
        return setPicking(true);
      case "size":
        return props.onToggleSize();
      case "tools":
        return setToolsOpen((v) => !v);
      case "chip":
        return void (chip() && setDismissed(JSON.stringify(chip())));
      case "input":
        return focusInput();
      case "view":
        return props.onFocusView();
      case "scroll":
        return scroll(cmd.by);
    }
  }

  /** The person may add their own API key from the model list. */
  const offerKeys = () => !!props.onKeys && !!info()?.userKeys;

  function choose(i: number) {
    const m = info()?.models[i];
    // A greyed-out model cannot be picked: the list stays open and says why.
    if (m && !usable(m)) return setHint(UNAVAILABLE);
    if (m) st.setModel(m.ref);
    setHint("");
    setPicking(false);
    focusInput();
  }

  function autosize() {
    if (!input) return;
    input.style.height = "auto";
    input.style.height = `${Math.min(INPUT_MAX_PX, input.scrollHeight)}px`;
  }

  // ---- pieces ----
  const model = () => st.model();

  /** The server is read-only: a small badge, the sentence is its tooltip. On the welcome screen the model line has it instead of the status line. */
  function ReadOnlyBadge(): JSX.Element {
    return (
      <Show when={info()?.readOnly}>
        <span class="ai-ro" title={READ_ONLY_NOTE} aria-label={READ_ONLY_NOTE}>
          read-only
        </span>
      </Show>
    );
  }

  function ToolLine(p: { t: ToolEvent }): JSX.Element {
    const reg = props.reg();
    const link = createMemo(() => (reg ? toolLink(p.t.target, reg) : null));
    const verb = () => (p.t.name === "ask_user" || p.t.name === "propose_action" ? "" : p.t.state === "start" ? "reading " : p.t.state === "error" ? "could not read " : "read ");
    const [open, setOpen] = createSignal(toolsOpen());
    const [frame, setFrame] = createSignal(0);
    createEffect(on(toolsOpen, (v) => setOpen(v), { defer: true }));
    // A read that runs shows a spinner (a pulsing dot when the person prefers less motion).
    createEffect(() => {
      if (p.t.state !== "start" || reducedMotion()) return;
      const t = setInterval(() => setFrame((f) => (f + 1) % SPIN.length), 80);
      onCleanup(() => clearInterval(t));
    });
    const glyph = () => (p.t.state === "error" ? "✕" : p.t.state === "start" && !reducedMotion() ? SPIN[frame()] : "●");
    const toggle = () => setOpen((o) => !o);
    return (
      <div class={`ai-tool ai-tool-${p.t.state}`} classList={{ "ai-tool-open": open() }}>
        <div
          class="ai-tool-row"
          role="button"
          tabindex="0"
          aria-expanded={open()}
          title={open() ? "Hide the details" : "Show the details (t: all)"}
          onMouseDown={(e) => e.preventDefault()}
          onClick={(e) => {
            if (!(e.target as HTMLElement).closest(".ai-link")) toggle();
          }}
          on:keydown={(e) => {
            if (e.target !== e.currentTarget || (e.key !== "Enter" && e.key !== " ")) return;
            e.preventDefault();
            e.stopPropagation();
            toggle();
          }}
        >
          <span class="ai-dot" aria-hidden="true">
            {glyph()}
          </span>{" "}
          <span class="ai-tool-text">
            {verb()}
            <Show when={link()} fallback={visible(p.t.target)}>
              {(l) => (
                <>
                  {visible(l().before)}
                  <button type="button" class="link ai-link" tabindex="-1" title="Open this object" onClick={() => props.open(l().route)}>
                    {visible(l().label)}
                  </button>
                  {visible(l().after)}
                </>
              )}
            </Show>
            <Show when={p.t.state === "start"}>…</Show>
          </span>
          <Show when={p.t.note}>
            <span class="ai-dim">{"  " + visible(p.t.note ?? "")}</span>
          </Show>
        </div>
        <Show when={open()}>
          <dl class="ai-tool-detail">
            <For each={toolFacts(p.t)}>
              {(f) => (
                <div class="ai-fact">
                  <dt class="ai-fk">{f.k}</dt>
                  <dd class="ai-fv" classList={{ "ai-fv-err": f.k === "error" || (f.k === "status" && f.v === "failed") }}>
                    {visible(f.v)}
                  </dd>
                </div>
              )}
            </For>
          </dl>
        </Show>
      </div>
    );
  }

  function ItemView(p: { it: Item; last: boolean }): JSX.Element {
    const it = () => p.it;
    /** The turn is over and this is its last text: a closing question is the assistant waiting for you. */
    const closing = () => p.last && !s().running && s().waiting === "";
    return (
      <>
        <Show when={it().kind === "user" || it().kind === "answer"}>
          <div class="ai-user" classList={{ "ai-answer": it().kind === "answer" }}>
            <span class="ai-prompt" aria-hidden="true">
              ›
            </span>{" "}
            {visible(it().text ?? "")}
          </div>
        </Show>
        <Show when={it().kind === "text"}>
          <Markdown text={it().text ?? ""} callout={closing()} />
        </Show>
        <Show when={it().kind === "tool" && it().tool}>{(t) => <ToolLine t={t()} />}</Show>
        <Show when={it().kind === "question" && it().question}>
          {(q) => {
            const active = () => question()?.id === q().id;
            return (
              <div class="ai-question" classList={{ "ai-question-active": active() }} role="group" aria-label="The assistant asks">
                <div class="ai-q">
                  <span class="ai-qmark" aria-hidden="true">
                    ?
                  </span>{" "}
                  {visible(q().text)}
                </div>
                <For each={q().options}>
                  {(o, i) => (
                    <button type="button" class="ai-opt" disabled={!active() || s().running} tabindex="-1" onMouseDown={(e) => e.preventDefault()} onClick={() => st.answer("", i())}>
                      <span class="mk mk-num">&lt;{optionKey(i())}&gt;</span> {visible(o)}
                    </button>
                  )}
                </For>
                <Show when={active()}>
                  <div class="ai-dim ai-q-hint">
                    <Show when={q().options.length > 0} fallback="type your answer below and press enter">
                      press 1-{q().options.length}, or type your own answer and press enter
                    </Show>
                  </div>
                </Show>
              </div>
            );
          }}
        </Show>
        <Show when={it().kind === "proposal" && it().proposal}>
          {(c) => {
            const pending = () => !it().outcome && card()?.id === c().id;
            return (
              <ProposalCard
                card={c()}
                outcome={it().outcome}
                detail={st.details()[c().id]}
                pending={pending()}
                now={now()}
                busy={st.executing()}
                armed={armed()}
                typed={typed()}
                onTyped={setTyped}
                onConfirm={() => confirm()}
                conflict={st.conflicts()[c().id]}
                onForce={() => force()}
                onReject={() => st.reject()}
                onOpen={props.reg() && cardRoute(c(), props.reg()!) ? () => openCard() : undefined}
                hint={pending() ? hint() : undefined}
              />
            );
          }}
        </Show>
        <Show when={it().kind === "note"}>
          <div class="ai-note">! {visible(it().text ?? "")}</div>
        </Show>
        <Show when={it().kind === "notice"}>
          <div class="ai-sysnote" role="status">
            <span class="ai-sysnote-mark" aria-hidden="true">
              ⊘
            </span>
            <span class="ai-sysnote-text">{visible(it().text ?? "")}</span>
          </div>
        </Show>
      </>
    );
  }

  const placeholder = () => {
    const c = s();
    if (c.running) return "working…  ctrl-c stops";
    if (c.waiting === "question") return "type your answer, or press 1-4";
    if (c.waiting === "proposal") return card() && st.conflicts()[card()!.id] ? "f force apply · n reject · or type why you reject" : "y confirm · n reject · or type why you reject";
    return "ask about this cluster (enter sends, shift-enter new line)";
  };

  /** No message yet: the welcome screen (not while the model list is open). */
  const fresh = () => s().items.length === 0 && !s().running && !picking();
  const tip = TIPS[Math.floor(Math.random() * TIPS.length)];

  // ctrl-e, not z: the input has the focus most of the time, and there z is just a letter.
  const frameHint = () => (props.mode === "panel" ? "<ctrl-e> Full screen" : "<ctrl-e> Panel");

  return (
    <Frame title={{ name: "Assistant", scope: model()?.label, hint: frameHint() }} class="ai-frame">
      <div ref={root} class="ai-root" tabindex="-1">
        <Show when={info() !== null} fallback={<Banner level="warn">The assistant is not available for this account.</Banner>}>
          <Show
            when={!st.loadError()}
            fallback={
              <Banner level="err">
                Cannot reach the assistant: {st.loadError()}{" "}
                <button type="button" class="link ai-retry" onClick={() => void st.load()}>
                  retry
                </button>
              </Banner>
            }
          >
            <Show when={info()} fallback={<Banner level="info">Loading…</Banner>}>
              <Show when={hasProvider(info())} fallback={<Banner level="warn">{NO_PROVIDER}</Banner>}>
              <div class="ai-status" role="status">
                <Show when={model()} fallback={<span>no model is configured on this server</span>}>
                  {(m) => (
                    <>
                      <span>
                        data goes to: <b>{m().provider}</b>
                      </span>
                      {" · "}
                      <span>
                        secret filter: <b classList={{ "ai-on": m().redact, "ai-off": !m().redact }}>{m().redact ? "on" : "off"}</b>
                      </span>
                      {" · "}
                      <button type="button" class="link ai-model" tabindex="-1" title="Choose the model (m)" onMouseDown={(e) => e.preventDefault()} onClick={() => setPicking(true)}>
                        {m().label}
                      </button>
                      <Show when={!fresh()}>
                        <ReadOnlyBadge />
                      </Show>
                    </>
                  )}
                </Show>
              </div>

              <Show when={picking()}>
                <div class="ai-models" role="listbox" aria-label="Models">
                  <For each={info()?.models ?? []}>
                    {(m, i) => (
                      <div
                        role="option"
                        class="picker-item ai-model-item"
                        classList={{ sel: pickAt() === i(), "ai-model-off": !usable(m) }}
                        aria-selected={pickAt() === i()}
                        aria-disabled={!usable(m)}
                        title={usable(m) ? undefined : UNAVAILABLE}
                        onClick={() => choose(i())}
                      >
                        <span class="mk mk-num">&lt;{i() + 1}&gt;</span> {s().model === m.ref ? "* " : ""}
                        {m.label} <span class="picker-note">{m.provider}</span>
                        <Show when={keyNote(m)}>
                          <span class="picker-note ai-model-key">{" · " + keyNote(m)}</span>
                        </Show>
                        <Show when={!usable(m)}>
                          <span class="ai-model-why">{" · " + UNAVAILABLE}</span>
                        </Show>
                      </div>
                    )}
                  </For>
                  <div class="dialog-foot">
                    &lt;j/k&gt; move · &lt;enter&gt; select · <Show when={offerKeys()}>&lt;a&gt; my API keys (:aikeys) · </Show>&lt;esc&gt; back
                  </div>
                </div>
              </Show>

              <Show
                when={st.noticeAccepted()}
                fallback={
                  <div class="ai-notice" role="alertdialog" aria-label="Where your data goes">
                    <p>
                      The assistant sends cluster data that you can read (YAML, events, logs, metrics) to <b>{model()?.provider ?? "the model provider"}</b> to answer your questions.
                    </p>
                    <p>
                      Secret values are never read, and a filter masks common secret patterns{model() && !model()!.redact ? " (it is off for this provider)" : ""}. The filter is best effort: logs and
                      objects can still hold sensitive data.
                    </p>
                    <p>It never changes anything by itself: every change is a proposal you confirm.</p>
                    <button type="button" class="btn" tabindex="-1" onMouseDown={(e) => e.preventDefault()} onClick={() => st.acceptNotice()}>
                      &lt;enter&gt; Accept
                    </button>{" "}
                    <button type="button" class="btn btn-dim" tabindex="-1" onMouseDown={(e) => e.preventDefault()} onClick={() => props.onClose()}>
                      &lt;esc&gt; Cancel
                    </button>
                  </div>
                }
              >
                {/* A new conversation starts on a welcome screen: the logo, then the input in
                    the middle with the model under it. The first message moves the input down. */}
                <div class="ai-body" classList={{ "ai-fresh": fresh() }}>
                <Show when={fresh()}>
                  <div class="ai-welcome">
                    <BlockLogo class="ai-logo" />
                    <div class="ai-dim ai-empty">
                      Ask what is wrong, why a pod restarts, what changed. The assistant reads the cluster with your own permissions and asks you only what the cluster cannot tell.
                    </div>
                  </div>
                </Show>
                <div ref={logEl} class="ai-log" role="log" aria-live="polite" aria-relevant="additions" onScroll={onScroll}>
                  <Show when={shown().hidden > 0}>
                    <div class="ai-dim">… {shown().hidden} earlier items are not shown</div>
                  </Show>
                  <Index each={shown().items}>{(it, i) => <ItemView it={it()} last={i === shown().items.length - 1} />}</Index>
                  <Show when={s().running && s().items.at(-1)?.kind !== "tool"}>
                    <div class="ai-dim ai-working">
                      <span class="ai-dot">●</span> working…
                    </div>
                  </Show>
                </div>

                <Show when={chip()}>
                  {(c) => (
                    <button type="button" class="ai-chip" tabindex="-1" title="Sent with your next question. Click, or press x outside the input, to drop it" onMouseDown={(e) => e.preventDefault()} onClick={() => setDismissed(JSON.stringify(c()))}>
                      context: {chipLabel(c())} <span aria-hidden="true">×</span>
                    </button>
                  )}
                </Show>
                <div class="ai-inputrow">
                  <span class="ai-prompt" aria-hidden="true">
                    ›
                  </span>
                  <textarea
                    ref={input}
                    class="ai-input"
                    rows="1"
                    maxLength={MAX_INPUT}
                    spellcheck={false}
                    autocomplete="off"
                    autocapitalize="off"
                    aria-label="Message to the assistant"
                    placeholder={placeholder()}
                    value={draft()}
                    onInput={(e) => {
                      setDraft(e.currentTarget.value);
                      autosize();
                    }}
                  />
                </div>
                <Show when={fresh() && model()}>
                  {(m) => (
                    <>
                      <div class="ai-welcome-meta">
                        <span class="ai-welcome-name">Assistant</span> · {m().label} <span class="ai-dim">{m().provider}</span>
                        <ReadOnlyBadge />
                      </div>
                      <div class="ai-welcome-keys ai-dim">
                        <b>ctrl-o</b> models <b>ctrl-e</b> full screen <b>tab</b> back to the view
                      </div>
                    </>
                  )}
                </Show>
                <Show when={fresh()}>
                  <div class="ai-tip">
                    <span class="ai-tip-dot" aria-hidden="true">
                      ●
                    </span>{" "}
                    <b>Tip</b> <span class="ai-dim">{tip}</span>
                  </div>
                </Show>
                <div class="ai-foot" aria-live="off">
                  <Show when={hint()}>
                    <span class="ai-hint">{hint()} </span>
                  </Show>
                  <Show when={s().usage.in + s().usage.out > 0}>
                    <span class="ai-dim">tokens {s().usage.in}/{s().usage.out} </span>
                  </Show>
                </div>
                </div>
              </Show>
              </Show>
            </Show>
          </Show>
        </Show>
      </div>
    </Frame>
  );
}
