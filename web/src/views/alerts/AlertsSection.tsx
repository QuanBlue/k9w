// Admin > Alerts (its own chunk): the switch and the bot token, the Telegram group that receives the
// alerts, the rules, who the assistant is for that group, and the last 50 messages. k9w:super-admin
// only. s saves, d discards, l makes a link code, u unlinks, t sends a test message, r reads again.
// The bot token goes to the server and never comes back: the console only shows whether it is there
// and where it comes from. With the alerts off only the switch and the token are shown.

import { createSignal, For, Match, onCleanup, onMount, Show, Switch, type JSX } from "solid-js";
import { errorText } from "../../api";
import { withStepUp } from "../../auth/stepup";
import { Modal } from "../../components/Dialogs";
import { Banner, Frame } from "../../components/Frame";
import { Select } from "../../components/Select";
import type { Binding } from "../../keys";
import { useEnv } from "../env";
import {
  deleteAlertToken,
  getAlerts,
  KIND_INFO,
  KINDS,
  newLinkCode,
  parseList,
  putAlertSettings,
  putAlertToken,
  sendTest,
  setAlertsEnabled,
  unlinkGroup,
  type AlertSettings,
  type AlertsAnswer,
  type AlertsView,
  type Delivery,
  type Kind,
  type Role,
  type Rule,
} from "./api";
import "./alerts.css";

/** How often the status and the delivery log are read again. */
const REFRESH_MS = 10_000;

const when = (s?: string) => (s ? new Date(s).toLocaleString() : "never");

const kindTitle = (k: Delivery["kind"]) => (k === "test" ? "Test message" : KIND_INFO[k].title);

export default function AlertsSection(): JSX.Element {
  const env = useEnv();
  const [data, setData] = createSignal<AlertsAnswer | null>(null);
  // The edited settings; null while nothing was changed.
  const [draft, setDraft] = createSignal<AlertSettings | null>(null);
  const [err, setErr] = createSignal("");
  const [code, setCode] = createSignal<{ code: string; expires: string } | null>(null);
  const [unlinking, setUnlinking] = createSignal(false);
  // What is typed in the token field; emptied as soon as it is sent.
  const [token, setToken] = createSignal("");
  let root: HTMLDivElement | undefined;

  // The answer, whether the alerts run or not; on() says whether they do.
  const view = (): AlertsView | null => data();
  const on = () => view()?.enabled === true;
  const settings = (): AlertSettings | null => draft() ?? view()?.settings ?? null;

  async function load(background = false) {
    try {
      const d = await getAlerts({ background });
      setData(d);
      setErr("");
      if (d.linked) setCode(null);
    } catch (e) {
      setErr(errorText(e));
    }
  }
  onMount(() => void load());
  const timer = setInterval(() => void load(true), REFRESH_MS);
  onCleanup(() => clearInterval(timer));

  const edit = (change: (s: AlertSettings) => void) => {
    const s = settings();
    if (!s) return;
    const next = structuredClone(s);
    change(next);
    setDraft(next);
  };
  const editRule = (k: Kind, r: Partial<Rule>) => edit((s) => void (s.rules[k] = { ...s.rules[k], ...r }));

  async function run(what: () => Promise<unknown>, done: string) {
    try {
      await withStepUp(what);
      if (done) env.flash(done);
      await load();
    } catch (e) {
      env.flash(errorText(e), "err");
    }
  }

  const save = () => {
    const d = draft();
    if (!d) return void env.flash("nothing to save", "warn");
    void run(async () => {
      await putAlertSettings(d);
      setDraft(null);
    }, "alert settings saved");
  };
  const discard = () => {
    setDraft(null);
    env.flash("changes discarded");
  };
  const toggle = (enable: boolean) => void run(() => setAlertsEnabled(enable), enable ? "alerts are on" : "alerts are off");
  const saveToken = () => {
    const t = token().trim();
    if (!t) return void env.flash("type the bot token first", "warn");
    void run(async () => {
      await putAlertToken(t);
      setToken("");
    }, "bot token saved");
  };
  const clearToken = () => void run(deleteAlertToken, "bot token cleared");
  const link = () => void run(async () => setCode(await newLinkCode()), "");
  const askUnlink = () => (view()?.linked ? setUnlinking(true) : void env.flash("no group is linked", "warn"));
  const unlink = () => {
    setUnlinking(false);
    void run(unlinkGroup, "the group is unlinked");
  };
  const test = () => (view()?.linked ? void run(sendTest, "test message sent") : void env.flash("no group is linked", "warn"));

  function act(b: Binding, e?: KeyboardEvent) {
    if (unlinking()) return;
    if (b.action === "escape") return draft() ? discard() : env.back();
    if (b.action === "select") {
      const target = e?.target as { closest?: (sel: string) => unknown } | null | undefined;
      return void (typeof target?.closest === "function" ? (target.closest("button") as HTMLElement | null) : null)?.click();
    }
    switch (b.action) {
      case "down":
        return void root?.scrollBy({ top: 48 });
      case "up":
        return void root?.scrollBy({ top: -48 });
      case "pageDown":
        return void root?.scrollBy({ top: root.clientHeight - 48 });
      case "pageUp":
        return void root?.scrollBy({ top: 48 - root.clientHeight });
      case "top":
        return void root?.scrollTo({ top: 0 });
      case "bottom":
        return void root?.scrollTo({ top: root.scrollHeight });
      case "alertsRefresh":
        return void load();
    }
    if (!on()) return;
    switch (b.action) {
      case "alertsSave":
        return save();
      case "alertsDiscard":
        return discard();
      case "alertsLink":
        return link();
      case "alertsUnlink":
        return askUnlink();
      case "alertsTest":
        return test();
    }
  }
  env.setView({ ctxs: ["global", "nav", "alerts"], labels: {}, helpTitle: "Alerts", act });

  return (
    <Frame title={{ name: "Alerts" }} class="al-frame">
      <Show when={on()}>
        <div class="al-bar" role="group" aria-label="Alert actions">
          <button type="button" class="tool" data-act="save" disabled={!draft()} onClick={save} title="Save the settings (s)">
            save (s)
          </button>
          <button type="button" class="tool" data-act="discard" disabled={!draft()} onClick={discard} title="Discard the changes (d)">
            discard (d)
          </button>
          <button type="button" class="tool" data-act="link" onClick={link} title="A one-time code to link a Telegram group (l)">
            link code (l)
          </button>
          <button type="button" class="tool" data-act="unlink" disabled={!view()!.linked} onClick={askUnlink} title="Unlink the group (u)">
            unlink (u)
          </button>
          <button type="button" class="tool" data-act="test" disabled={!view()!.linked} onClick={test} title="Send a test message (t)">
            send test message (t)
          </button>
          <span class="al-keys">s save · d discard · l link code · u unlink · t test · r refresh · Esc back</span>
        </div>
      </Show>
      <div
        id="alerts-root"
        ref={(el) => {
          root = el;
          queueMicrotask(() => !document.querySelector("[data-modal]") && !document.activeElement?.closest(".admin-side") && el.focus({ preventScroll: true }));
        }}
        class="al"
        tabindex="0"
        role="region"
        aria-label="Alerts"
      >
        <Show when={err()}>
          <Banner level="err">{err()}</Banner>
        </Show>
        <Switch>
          <Match when={!data() && !err()}>
            <Banner level="info">Loading…</Banner>
          </Match>
          <Match when={view()}>
            <Show when={!on()}>
              <Banner level="info">
                Alerts are off. Turn them on below. The deployment sets the default with <code>alerts.enabled</code> or <code>--alerts</code>; the switch here overrides it. See the guide, "Alerts".
              </Banner>
            </Show>
            <section aria-label="Switch and bot token">
              <h3 class="al-h">Switch and bot token</h3>
              <div class="al-form">
                <label for="al-enabled">Alerts</label>
                <label>
                  <input id="al-enabled" type="checkbox" checked={view()!.enabled} onChange={(e) => toggle(e.currentTarget.checked)} /> {view()!.enabled ? "on" : "off"}
                  <span class="al-note" data-switch-source>
                    {" "}
                    {view()!.enabledSource === "web" ? `set here; the deployment default is ${view()!.deploymentEnabled ? "on" : "off"}` : `the deployment default (${view()!.deploymentEnabled ? "on" : "off"}); the switch overrides it`}
                  </span>
                </label>
                <span>Bot token</span>
                <span>
                  <span data-token>{view()!.tokenSet ? `•••••••• (${view()!.tokenSource === "file" ? "from a Secret of the deployment" : "set here"}; never shown)` : "not set"}</span>
                  <Show when={!view()!.tokenSet && view()!.tokenProblem}>
                    <div class="al-bad" data-token-problem>
                      Not usable: {view()!.tokenProblem}
                    </div>
                  </Show>
                </span>
                <Show
                  when={view()!.tokenStorable}
                  fallback={
                    <>
                      <span />
                      <p class="al-note" data-token-locked>
                        {view()!.tokenSource === "file"
                          ? "The token comes from a Secret of the deployment (alerts.telegram.existingSecret). It wins over a token set here, so it can only be changed there."
                          : "This installation has no key to store a token with: use alerts.telegram.existingSecret."}
                      </p>
                    </>
                  }
                >
                  <label for="al-token">New token</label>
                  <form
                    class="al-token-form"
                    onSubmit={(e) => {
                      e.preventDefault();
                      saveToken();
                    }}
                  >
                    <input id="al-token" type="password" class="al-ns" autocomplete="off" spellcheck={false} placeholder="123456:ABC…" value={token()} onInput={(e) => setToken(e.currentTarget.value)} />{" "}
                    <button type="submit" class="tool" data-act="token-save" disabled={!token().trim()} title="Store the token, sealed, on the server">
                      save token
                    </button>{" "}
                    <button type="button" class="tool" data-act="token-clear" disabled={!view()!.tokenSet} onClick={clearToken} title="Remove the stored token">
                      clear token
                    </button>
                  </form>
                </Show>
              </div>
              <p class="al-note">The token is sent once and kept sealed on the server. It is never shown again, logged or audited; a change needs a second factor and is audited without it.</p>
            </section>

            <Show when={on()}>
            <section aria-label="Telegram group">
              <h3 class="al-h">Telegram group</h3>
              <dl class="al-facts">
                <dt>Bot</dt>
                <dd>{view()!.status.botName ? `@${view()!.status.botName}` : "-"}</dd>
                <dt>Group</dt>
                <dd data-group>{view()!.linked ? `${view()!.chatTitle || "(no title)"}, linked ${when(view()!.linkedAt)}` : "not linked"}</dd>
                <dt>Last poll</dt>
                <dd>
                  {when(view()!.status.lastPoll)}
                  {view()!.status.replica ? ` by ${view()!.status.replica}` : ""}
                </dd>
                <dt>Last error</dt>
                <dd classList={{ "al-bad": !!view()!.status.lastError }}>{view()!.status.lastError ? `${view()!.status.lastError} (${when(view()!.status.lastErrorAt)})` : "none"}</dd>
                <dt>Links point to</dt>
                <dd>{view()!.publicURL || "-"}</dd>
              </dl>
              <Show when={code()}>
                {(c) => (
                  <div class="al-code" role="status" data-link-code>
                    <p>
                      In the group, send <code>/link {c().code}</code>
                    </p>
                    <p class="al-note">The code works once, until {new Date(c().expires).toLocaleTimeString()}. It is not shown again.</p>
                  </div>
                )}
              </Show>
              <Show when={!code() && view()!.codeExpires}>
                <p class="al-note">A link code is waiting until {when(view()!.codeExpires)}; "link code" makes a new one.</p>
              </Show>
            </section>

            <section aria-label="Rules">
              <h3 class="al-h">Rules</h3>
              <p class="al-note">The rules watch the primary cluster. {view()!.open} alert(s) open now.</p>
              <table class="al-table">
                <thead>
                  <tr>
                    <th scope="col">Rule</th>
                    <th scope="col">Threshold</th>
                    <th scope="col">Only these namespaces</th>
                    <th scope="col">Not these namespaces</th>
                  </tr>
                </thead>
                <tbody>
                  <For each={KINDS}>
                    {(k) => {
                      const rule = () => settings()!.rules[k];
                      const scoped = k !== "nodenotready" && k !== "security";
                      return (
                        <tr data-rule={k}>
                          <th scope="row">
                            <label title={KIND_INFO[k].help}>
                              <input id={`al-on-${k}`} type="checkbox" checked={rule().enabled} onChange={(e) => editRule(k, { enabled: e.currentTarget.checked })} /> {KIND_INFO[k].title}
                            </label>
                            <Show when={view()!.status.ruleErrors?.[k]}>{(m) => <div class="al-bad">{m()}</div>}</Show>
                          </th>
                          <td>
                            <Show when={KIND_INFO[k].unit} fallback="-">
                              <input
                                id={`al-th-${k}`}
                                type="number"
                                min="1"
                                class="al-num"
                                aria-label={`${KIND_INFO[k].title} threshold in ${KIND_INFO[k].unit}`}
                                value={rule().threshold ?? ""}
                                onInput={(e) => editRule(k, { threshold: Number(e.currentTarget.value) || 0 })}
                              />{" "}
                              {KIND_INFO[k].unit}
                            </Show>
                          </td>
                          <td>
                            <Show when={scoped} fallback="-">
                              <input id={`al-inc-${k}`} class="al-ns" aria-label={`${KIND_INFO[k].title}: only these namespaces`} placeholder="all" value={(rule().include ?? []).join(", ")} onChange={(e) => editRule(k, { include: parseList(e.currentTarget.value) })} />
                            </Show>
                          </td>
                          <td>
                            <Show when={scoped} fallback="-">
                              <input id={`al-exc-${k}`} class="al-ns" aria-label={`${KIND_INFO[k].title}: not these namespaces`} placeholder="none" value={(rule().exclude ?? []).join(", ")} onChange={(e) => editRule(k, { exclude: parseList(e.currentTarget.value) })} />
                            </Show>
                          </td>
                        </tr>
                      );
                    }}
                  </For>
                </tbody>
              </table>
              <div class="al-form">
                <label for="al-repeat">Repeat an open alert every</label>
                <span>
                  <input id="al-repeat" type="number" min="1" max="168" class="al-num" value={settings()!.repeatHours} onInput={(e) => edit((s) => void (s.repeatHours = Number(e.currentTarget.value) || 0))} /> hours
                </span>
                <label for="al-max">At most</label>
                <span>
                  <input id="al-max" type="number" min="1" max="600" class="al-num" value={settings()!.maxPerHour} onInput={(e) => edit((s) => void (s.maxPerHour = Number(e.currentTarget.value) || 0))} /> alert messages an hour
                </span>
              </div>
            </section>

            <section aria-label="Assistant in the group">
              <h3 class="al-h">Assistant in the group</h3>
              <Show when={!view()!.ai}>
                <Banner level="info">The AI assistant is off, so the group gets alerts only.</Banner>
              </Show>
              <Banner level="warn">Everyone in the group can ask, and reads the answers, whatever their k9w account. The assistant reads as the role below; it never reads Secrets and changes nothing.</Banner>
              <div class="al-form">
                <label for="al-chat">Questions</label>
                <label>
                  <input id="al-chat" type="checkbox" checked={settings()!.chat} onChange={(e) => edit((s) => void (s.chat = e.currentTarget.checked))} /> members may ask ({view()!.limits.questionsPerHour} an hour for the group, {view()!.limits.questionsPerUserPerMinute} a minute each)
                </label>
                <label for="al-role">Reads as</label>
                <Select id="al-role" value={settings()!.identity.role} options={["viewer", "editor", "admin"]} onChange={(v) => edit((s) => void (s.identity.role = v as Role))} />
                <label for="al-ns">Namespaces</label>
                <input id="al-ns" class="al-ns" placeholder="all that the role allows" value={settings()!.identity.namespaces.join(", ")} onChange={(e) => edit((s) => void (s.identity.namespaces = parseList(e.currentTarget.value)))} />
                <label for="al-model">Model</label>
                <Select id="al-model" value={settings()!.model} options={[{ value: "", label: "first usable model" }, ...view()!.models.map((m) => ({ value: m, label: m }))]} onChange={(v) => edit((s) => void (s.model = v))} />
              </div>
            </section>

            <section aria-label="Delivery log">
              <h3 class="al-h">Last {view()!.deliveries.length} messages</h3>
              <Show when={view()!.deliveries.length} fallback={<p class="al-note">Nothing sent yet.</p>}>
                <table class="al-table al-log">
                  <thead>
                    <tr>
                      <th scope="col">Time</th>
                      <th scope="col">Alert</th>
                      <th scope="col">What</th>
                      <th scope="col">Result</th>
                    </tr>
                  </thead>
                  <tbody>
                    <For each={view()!.deliveries}>
                      {(d) => (
                        <tr data-delivery={d.result}>
                          <td>{when(d.at)}</td>
                          <td>
                            {kindTitle(d.kind)}
                            {d.state === "repeat" ? " (still open)" : d.state === "resolved" ? " (resolved)" : ""}
                          </td>
                          <td title={(d.items ?? []).join("\n")}>
                            {d.items?.[0] ?? ""}
                            {d.count > 1 ? ` and ${d.count - 1} more` : ""}
                          </td>
                          <td classList={{ "al-bad": d.result !== "sent" }}>
                            {d.result}
                            {d.error ? `: ${d.error}` : ""}
                          </td>
                        </tr>
                      )}
                    </For>
                  </tbody>
                </table>
              </Show>
            </section>
            </Show>
          </Match>
        </Switch>
      </div>
      <Show when={unlinking()}>
        <Modal title="Unlink the Telegram group" danger onCancel={() => setUnlinking(false)} noFoot>
          <form
            onSubmit={(e) => {
              e.preventDefault();
              unlink();
            }}
          >
            <p>
              k9w stops sending to <b>{view()?.chatTitle || "the group"}</b> and deletes the conversations of the group.
            </p>
            <div class="row">
              <button type="button" class="btn" onClick={() => setUnlinking(false)}>
                &lt;Cancel&gt;
              </button>
              <button type="submit" class="btn" data-act="confirm-unlink">
                &lt;Unlink&gt;
              </button>
            </div>
          </form>
        </Modal>
      </Show>
    </Frame>
  );
}
