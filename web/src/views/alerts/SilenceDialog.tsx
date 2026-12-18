// New silence: matchers, how long, a comment. Used by Admin > Clusters > Edit > Alerts > Silences
// and by `s` in the :alerts view (matchers prefilled from the alert).

import { createSignal, Show, type JSX } from "solid-js";
import { errorText } from "../../api";
import { Modal } from "../../components/Dialogs";
import { InfoTip } from "../../components/InfoTip";
import { Select } from "../../components/Select";
import { postV2Silence } from "./amApi";
import { MatchersEditor } from "./amParts";
import type { Matcher } from "./matchers";
import { buildSilence, CUSTOM_DURATION, DURATIONS, localInput } from "./silence";
import "./alerts.css";

export function SilenceDialog(props: {
  cluster: string;
  matchers?: Matcher[];
  /** The namespace the silence is pinned to (equality matcher that cannot be removed). */
  pinNamespace?: string;
  comment?: string;
  by?: string;
  onClose: () => void;
  onCreated: (id: string) => void;
  flash: (msg: string, level?: "info" | "ok" | "warn" | "err") => void;
}): JSX.Element {
  const [matchers, setMatchers] = createSignal<Matcher[]>((props.matchers ?? []).filter((m) => !props.pinNamespace || m.name !== "namespace"));
  const [duration, setDuration] = createSignal("2h");
  const [end, setEnd] = createSignal(localInput(new Date(Date.now() + 86_400_000)));
  const [comment, setComment] = createSignal(props.comment ?? "");
  const [busy, setBusy] = createSignal(false);
  const [error, setError] = createSignal("");

  async function submit() {
    if (busy()) return;
    const built = buildSilence({ matchers: matchers(), duration: duration(), end: end(), comment: comment(), pinNamespace: props.pinNamespace }, new Date(), props.by);
    if (!built.ok) {
      setError(built.error);
      return;
    }
    setBusy(true);
    setError("");
    try {
      const out = await postV2Silence(props.cluster, built.body);
      props.flash("silence created", "ok");
      props.onCreated(out.silenceID);
    } catch (e) {
      setError(errorText(e));
    } finally {
      setBusy(false);
    }
  }

  return (
    <Modal title="New silence" onCancel={props.onClose} class="am-silence-dlg">
      <div class="am-form">
        <div class="am-field">
          <span class="am-label">
            Matchers
            <InfoTip
              id="am-help-sil-matchers"
              label="Info for matchers"
              text={
                <>
                  A silence mutes the alerts whose labels match all of its matchers: <code>=</code> equals, <code>!=</code> differs, <code>=~</code> matches a regular expression, <code>!~</code> does not (the expression must match the whole value).
                </>
              }
            />
          </span>
          <Show when={props.pinNamespace}>
            <div class="am-matcher am-pinned" data-pinned="namespace">
              <code>namespace="{props.pinNamespace}"</code>
              <InfoTip id="am-help-sil-pin" label="Info for the namespace matcher" text="This silence is tied to this namespace; it cannot be removed here." />
            </div>
          </Show>
          <MatchersEditor value={matchers()} onChange={setMatchers} label="Silence matchers" />
        </div>
        <div class="am-field">
          <label class="am-label" for="am-sil-dur">
            Lasts
          </label>
          <span class="am-row">
            <Select
              id="am-sil-dur"
              class="set-input"
              value={duration()}
              options={[...DURATIONS.map((d) => ({ value: d.value, label: d.label })), { value: CUSTOM_DURATION, label: "until…" }]}
              onChange={setDuration}
            />
            <Show when={duration() === CUSTOM_DURATION}>
              <input class="set-input" type="datetime-local" aria-label="Silence ends at" value={end()} onInput={(e) => setEnd(e.currentTarget.value)} />
            </Show>
          </span>
        </div>
        <div class="am-field">
          <label class="am-label" for="am-sil-comment">
            Comment
          </label>
          <input
            id="am-sil-comment"
            class="set-input am-wide"
            type="text"
            maxLength={500}
            value={comment()}
            placeholder="why, e.g. node maintenance"
            onInput={(e) => setComment(e.currentTarget.value)}
            onKeyDown={(e) => {
              if (e.key === "Enter") {
                e.preventDefault();
                e.stopPropagation();
                void submit();
              }
            }}
          />
        </div>
        <Show when={error()}>
          <p class="set-problem" role="alert">
            {error()}
          </p>
        </Show>
        <div class="dialog-actions">
          <button type="button" class="btn" disabled={busy()} onClick={() => void submit()}>
            &lt;Create&gt;
          </button>
          <button type="button" class="btn" onClick={props.onClose}>
            &lt;Cancel&gt;
          </button>
        </div>
      </div>
    </Modal>
  );
}
