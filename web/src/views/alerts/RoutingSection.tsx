// ROUTING section of the Alerts panel: the Alertmanager configuration of the cluster, as a form
// (route tree, receivers, inhibit rules, time intervals) or as YAML, with Import / Export and a
// "test labels" probe. The draft is saved with the panel's single Save (routingStore.ts).

import { createMemo, createSignal, For, Index, onMount, Show, type JSX } from "solid-js";
import { InfoTip } from "../../components/InfoTip";
import { Select } from "../../components/Select";
import { ChipsInput, CheckList, MatchersEditor } from "./amParts";
import { emptyInhibit, emptyReceiver, emptyRoute, emptyTimeEntry, formProblems, receiverNames, type ConfigForm, type RouteForm } from "./routing";
import type { RoutingPart, RoutingStore } from "./routingStore";
import type { AlertsPanelStore } from "./store";

export const TEMPLATE_FIELDS =
  ".Status, .Receiver, .GroupLabels, .CommonLabels, .CommonAnnotations, .ExternalURL, .Alerts (.Alerts.Firing, .Alerts.Resolved); per alert: .Labels, .Annotations, .StartsAt, .EndsAt, .GeneratorURL, .Fingerprint, .Status; functions: toUpper, toLower, title, join, safeHtml, reReplaceAll, stringSlice.";

/** The route at a path of child indexes from the root. */
export function routeAt(f: ConfigForm, path: readonly number[]): RouteForm | undefined {
  let n: RouteForm | undefined = f.route;
  for (const i of path) {
    n = n?.routes[i];
    if (!n) return undefined;
  }
  return n;
}

/** Renames a receiver in every route that names it. */
export function renameReceiverIn(r: RouteForm, from: string, to: string): void {
  if (r.receiver === from) r.receiver = to;
  for (const c of r.routes) renameReceiverIn(c, from, to);
}

const download = (name: string, text: string) => {
  const url = URL.createObjectURL(new Blob([text], { type: "text/yaml" }));
  const a = document.createElement("a");
  a.href = url;
  a.download = name;
  document.body.appendChild(a);
  a.click();
  a.remove();
  setTimeout(() => URL.revokeObjectURL(url), 1000);
};

const LOCKED_NOTE = "Set by the deployment (Helm): change it there.";

export function RoutingSection(props: { cluster: string; store: AlertsPanelStore; routing: RoutingStore }): JSX.Element {
  const r = () => props.routing;
  onMount(() => void r().load());
  let fileEl: HTMLInputElement | undefined;
  const problems = createMemo(() => (r().parseError() ? [] : formProblems(r().form())));

  async function onFile(e: Event & { currentTarget: HTMLInputElement }) {
    const f = e.currentTarget.files?.[0];
    e.currentTarget.value = "";
    if (!f) return;
    if (f.size > 256 * 1024) return props.store.flash("that file is too large for an Alertmanager configuration", "err");
    r().importYaml(await f.text());
  }

  return (
    <section class="set-group" aria-label="Routing">
      <h3 class="set-group-title">
        ROUTING
        <InfoTip
          id="am-help-routing"
          label="Info for routing"
          text={
            <>
              Which receivers get which alerts, as in Alertmanager: a route tree with matchers, grouping and timers, receivers (k9w channels or webhooks), inhibit rules and time intervals. Switch between Form and YAML at any time; changes are kept. Save applies them to every replica.
            </>
          }
        />
      </h3>
      <Show when={r().state() !== "unavailable"} fallback={<p class="set-note" role="note">Routing is not available on this server.</p>}>
        <Show when={r().state() !== "error"} fallback={<p class="set-problem" role="alert">{r().loadErr()}</p>}>
          <Show when={r().saved()} fallback={<p class="set-note">Loading the routing configuration…</p>}>
            <Show when={r().anyLocked()}>
              <p class="set-note set-note-warn" role="note" data-routing-locked="">
                {r().wholeLocked() ? "The whole configuration is set by the deployment (Helm): it is shown, not changed here." : `Set by the deployment (Helm): ${r().saved()?.locked?.join(", ")}.`}
              </p>
            </Show>
            <div class="al-mute-controls am-modebar">
              <span class="am-modes" role="group" aria-label="Routing editor">
                <button type="button" class="btn" classList={{ "am-on": r().mode() === "form" }} aria-pressed={r().mode() === "form"} onClick={() => r().switchMode("form")}>
                  &lt;Form&gt;
                </button>
                <button type="button" class="btn" classList={{ "am-on": r().mode() === "yaml" }} aria-pressed={r().mode() === "yaml"} onClick={() => r().switchMode("yaml")}>
                  &lt;YAML&gt;
                </button>
              </span>
              <button type="button" class="btn" disabled={r().yamlLocked()} title={r().yamlLocked() ? LOCKED_NOTE : "Load an alertmanager.yml (or paste it in the YAML editor)"} onClick={() => fileEl?.click()}>
                &lt;Import&gt;
              </button>
              <input ref={fileEl} type="file" accept=".yml,.yaml,.txt,text/yaml,text/plain" class="am-file" aria-label="Import alertmanager.yml" tabindex="-1" onChange={(e) => void onFile(e)} />
              <button type="button" class="btn" onClick={() => download("alertmanager.yml", r().exportText())}>
                &lt;Export&gt;
              </button>
              <Show when={r().dirty()}>
                <span class="set-edited">● edited</span>
              </Show>
            </div>
            <Show when={r().saveErr()} keyed>
              {(e) => (
                <p class="set-problem" role="alert" data-routing-error="">
                  {e.message}
                  <Show when={e.line}> (line {e.line})</Show>
                </p>
              )}
            </Show>
            <Show when={r().parseError()} keyed>
              {(e) => (
                <p class="set-problem" role="alert">
                  The YAML does not parse: {e.message}
                  <Show when={e.line}> (line {e.line})</Show>
                </p>
              )}
            </Show>
            <Show when={r().mode() === "form"} fallback={<YamlEditor routing={r()} />}>
              <Show when={problems().length > 0}>
                <ul class="am-problems" role="note" aria-label="Problems in the form">
                  <For each={problems().slice(0, 6)}>{(p) => <li>{p}</li>}</For>
                </ul>
              </Show>
              <RoutingForm routing={r()} store={props.store} />
            </Show>
            <TestLabels routing={r()} />
          </Show>
        </Show>
      </Show>
    </section>
  );
}

function YamlEditor(props: { routing: RoutingStore }): JSX.Element {
  const locked = () => props.routing.yamlLocked();
  return (
    <div class="am-field">
      <label class="am-label" for="am-yaml">
        alertmanager.yml
        <InfoTip
          id="am-help-yaml"
          label="Info for the YAML"
          text="Alertmanager's own configuration: route, receivers (webhook_configs only), inhibit_rules and time_intervals. The k9w channels of a receiver and its templates are set in the form. Paste an existing alertmanager.yml here, or use Import."
        />
      </label>
      <textarea
        id="am-yaml"
        class="set-input am-yaml"
        spellcheck={false}
        wrap="off"
        rows={22}
        readOnly={locked()}
        aria-readonly={locked()}
        value={props.routing.yamlText()}
        onInput={(e) => props.routing.editYaml(e.currentTarget.value)}
        onKeyDown={(e) => {
          if (e.key === "Escape") (e.currentTarget as HTMLElement).blur();
        }}
      />
      <Show when={locked()}>
        <p class="set-note">{LOCKED_NOTE}</p>
      </Show>
    </div>
  );
}

function RoutingForm(props: { routing: RoutingStore; store: AlertsPanelStore }): JSX.Element {
  const r = () => props.routing;
  const f = () => r().form();
  const lock = (p: RoutingPart) => r().isLocked(p);
  const names = () => receiverNames(f());
  const tiNames = () => f().timeIntervals.map((t) => t.name).filter(Boolean);
  const channelOpts = () => props.store.savedChannels().filter((c) => c.id).map((c) => ({ value: c.id, label: `${c.name || (c.type === "mattermost" ? "Mattermost-compatible" : "Telegram")}${c.enabled ? "" : " (off)"}` }));

  return (
    <div class="am-form" data-routing-form="">
      <h4 class="am-sub">
        Route
        <InfoTip id="am-help-route" label="Info for the route tree" text="An alert starts at the root route and goes into the first child route whose matchers fit (all of them, if a route has continue set). The root has no matchers and is the default." />
      </h4>
      <RouteEditor routing={r()} path={[]} receivers={names()} intervals={tiNames()} disabled={lock("route")} />

      <h4 class="am-sub">
        Receivers
        <InfoTip id="am-help-receivers" label="Info for receivers" text="A receiver is where a group of alerts goes: k9w channels (Telegram or Mattermost-compatible, set up under Channels) and/or webhook URLs. The title and text replace the default message of the channels." />
      </h4>
      <Index each={f().receivers}>
        {(rc, i) => (
          <div class="am-card" data-receiver={rc().name}>
            <div class="am-row">
              <input
                class="set-input"
                type="text"
                aria-label={`Receiver ${i + 1} name`}
                value={rc().name}
                disabled={lock("receivers")}
                placeholder="name"
                onInput={(e) => {
                  const to = e.currentTarget.value;
                  r().editForm((x) => {
                    const from = x.receivers[i]!.name;
                    x.receivers[i]!.name = to;
                    renameReceiverIn(x.route, from, to);
                  });
                }}
              />
              <label class="am-check">
                <input
                  type="checkbox"
                  checked={rc().sendResolved}
                  disabled={lock("receivers") || rc().webhooks.length === 0}
                  onChange={(e) => r().editForm((x) => void (x.receivers[i]!.sendResolved = e.currentTarget.checked))}
                />
                send resolved
                <InfoTip id={`am-help-sr-${i}`} label="Info for send resolved" text="Also send a notice to the webhook URLs when an alert resolves. Chat channels follow Limits > Resolved messages." />
              </label>
              <button type="button" class="tool set-ico" disabled={lock("receivers")} aria-label={`Remove receiver ${rc().name || i + 1}`} onClick={() => r().editForm((x) => void x.receivers.splice(i, 1))}>
                ×
              </button>
            </div>
            <div class="am-field">
              <span class="am-label">k9w channels</span>
              <CheckList
                label={`Channels of ${rc().name || "receiver"}`}
                options={channelOpts()}
                selected={rc().channels}
                disabled={lock("bindings")}
                empty="no channel is set up: add one under Channels"
                onChange={(v) => r().editForm((x) => void (x.receivers[i]!.channels = v))}
              />
            </div>
            <div class="am-field">
              <span class="am-label">Webhook URLs</span>
              <Index each={rc().webhooks}>
                {(w, j) => (
                  <div class="am-row">
                    <input
                      class="set-input am-wide"
                      type="url"
                      aria-label={`Webhook URL ${j + 1} of ${rc().name || "receiver"}`}
                      value={w().url}
                      disabled={lock("receivers")}
                      placeholder="https://…"
                      onInput={(e) => r().editForm((x) => void (x.receivers[i]!.webhooks[j]!.url = e.currentTarget.value))}
                    />
                    <button type="button" class="tool set-ico" disabled={lock("receivers")} aria-label={`Remove webhook ${j + 1}`} onClick={() => r().editForm((x) => void x.receivers[i]!.webhooks.splice(j, 1))}>
                      ×
                    </button>
                  </div>
                )}
              </Index>
              <button type="button" class="btn am-add" disabled={lock("receivers")} onClick={() => r().editForm((x) => void x.receivers[i]!.webhooks.push({ url: "" }))}>
                &lt;Add webhook&gt;
              </button>
            </div>
            <div class="am-field">
              <span class="am-label">
                Message template
                <InfoTip id={`am-help-tpl-${i}`} label="Info for the message template" text={`Go template of the message of the k9w channels, with the Alertmanager data: ${TEMPLATE_FIELDS} Leave empty for the default message.`} />
              </span>
              <input
                class="set-input am-wide"
                type="text"
                aria-label={`Template title of ${rc().name || "receiver"}`}
                value={rc().title}
                disabled={lock("bindings")}
                placeholder="title, e.g. [{{ .Status }}] {{ .CommonLabels.alertname }}"
                onInput={(e) => r().editForm((x) => void (x.receivers[i]!.title = e.currentTarget.value))}
              />
              <textarea
                class="set-input am-wide am-tpl"
                rows={3}
                spellcheck={false}
                aria-label={`Template text of ${rc().name || "receiver"}`}
                value={rc().text}
                disabled={lock("bindings")}
                placeholder="text"
                onInput={(e) => r().editForm((x) => void (x.receivers[i]!.text = e.currentTarget.value))}
                onKeyDown={(e) => e.key === "Escape" && (e.currentTarget as HTMLElement).blur()}
              />
            </div>
          </div>
        )}
      </Index>
      <button type="button" class="btn am-add" disabled={lock("receivers")} onClick={() => r().editForm((x) => void x.receivers.push(emptyReceiver(x.receivers.length === 0 ? "default" : "")))}>
        &lt;Add receiver&gt;
      </button>

      <h4 class="am-sub">
        Inhibit rules
        <InfoTip id="am-help-inhibit" label="Info for inhibit rules" text="While an alert that matches the source matchers fires, alerts that match the target matchers are muted if they have the same value for every label in equal." />
      </h4>
      <Index each={f().inhibit}>
        {(ih, i) => (
          <div class="am-card" data-inhibit={i}>
            <div class="am-field">
              <span class="am-label">While firing (source)</span>
              <MatchersEditor value={ih().sourceMatchers} label={`Inhibit rule ${i + 1} source`} disabled={lock("inhibit_rules")} onChange={(v) => r().editForm((x) => void (x.inhibit[i]!.sourceMatchers = v))} />
            </div>
            <div class="am-field">
              <span class="am-label">Mute (target)</span>
              <MatchersEditor value={ih().targetMatchers} label={`Inhibit rule ${i + 1} target`} disabled={lock("inhibit_rules")} onChange={(v) => r().editForm((x) => void (x.inhibit[i]!.targetMatchers = v))} />
            </div>
            <div class="am-field">
              <span class="am-label">Equal labels</span>
              <ChipsInput value={ih().equal} label={`Inhibit rule ${i + 1} equal`} disabled={lock("inhibit_rules")} placeholder="namespace" onChange={(v) => r().editForm((x) => void (x.inhibit[i]!.equal = v))} />
            </div>
            <button type="button" class="btn" disabled={lock("inhibit_rules")} onClick={() => r().editForm((x) => void x.inhibit.splice(i, 1))}>
              &lt;Remove rule&gt;
            </button>
          </div>
        )}
      </Index>
      <button type="button" class="btn am-add" disabled={lock("inhibit_rules")} onClick={() => r().editForm((x) => void x.inhibit.push(emptyInhibit()))}>
        &lt;Add inhibit rule&gt;
      </button>

      <h4 class="am-sub">
        Time intervals
        <InfoTip
          id="am-help-intervals"
          label="Info for time intervals"
          text={
            <>
              Named times of the week that a route can use to mute (mute_time_intervals) or to be active only then (active_time_intervals). Lists are comma separated; ranges use a colon: weekdays <code>monday:friday</code>, days of month <code>1:15</code>, months <code>january:march</code>, times <code>09:00-17:00</code>, location a name like <code>Asia/Ho_Chi_Minh</code>.
            </>
          }
        />
      </h4>
      <Index each={f().timeIntervals}>
        {(ti, i) => (
          <div class="am-card" data-interval={ti().name}>
            <div class="am-row">
              <input
                class="set-input"
                type="text"
                aria-label={`Time interval ${i + 1} name`}
                value={ti().name}
                disabled={lock("time_intervals")}
                placeholder="name"
                onInput={(e) => {
                  const to = e.currentTarget.value;
                  r().editForm((x) => {
                    const from = x.timeIntervals[i]!.name;
                    x.timeIntervals[i]!.name = to;
                    const walk = (n: RouteForm) => {
                      n.muteTimeIntervals = n.muteTimeIntervals.map((v) => (v === from ? to : v));
                      n.activeTimeIntervals = n.activeTimeIntervals.map((v) => (v === from ? to : v));
                      n.routes.forEach(walk);
                    };
                    walk(x.route);
                  });
                }}
              />
              <button type="button" class="tool set-ico" disabled={lock("time_intervals")} aria-label={`Remove time interval ${ti().name || i + 1}`} onClick={() => r().editForm((x) => void x.timeIntervals.splice(i, 1))}>
                ×
              </button>
            </div>
            <Index each={ti().entries}>
              {(en, j) => (
                <div class="am-entry">
                  <For
                    each={
                      [
                        ["times", "times", "09:00-17:00"],
                        ["weekdays", "weekdays", "monday:friday"],
                        ["daysOfMonth", "days of month", "1:15"],
                        ["months", "months", "january:march"],
                        ["years", "years", "2026"],
                        ["location", "location", "Asia/Ho_Chi_Minh"],
                      ] as const
                    }
                  >
                    {([key, label, ph]) => (
                      <input
                        class="set-input"
                        type="text"
                        aria-label={`${ti().name || "interval"} entry ${j + 1} ${label}`}
                        title={label}
                        placeholder={`${label}: ${ph}`}
                        value={en()[key]}
                        disabled={lock("time_intervals")}
                        onInput={(e) => r().editForm((x) => void (x.timeIntervals[i]!.entries[j]![key] = e.currentTarget.value))}
                      />
                    )}
                  </For>
                  <button type="button" class="tool set-ico" disabled={lock("time_intervals")} aria-label={`Remove entry ${j + 1}`} onClick={() => r().editForm((x) => void x.timeIntervals[i]!.entries.splice(j, 1))}>
                    ×
                  </button>
                </div>
              )}
            </Index>
            <button type="button" class="btn am-add" disabled={lock("time_intervals")} onClick={() => r().editForm((x) => void x.timeIntervals[i]!.entries.push(emptyTimeEntry()))}>
              &lt;Add times&gt;
            </button>
          </div>
        )}
      </Index>
      <button type="button" class="btn am-add" disabled={lock("time_intervals")} onClick={() => r().editForm((x) => void x.timeIntervals.push({ name: "", entries: [emptyTimeEntry()] }))}>
        &lt;Add time interval&gt;
      </button>
    </div>
  );
}

function RouteEditor(props: { routing: RoutingStore; path: readonly number[]; receivers: string[]; intervals: string[]; disabled?: boolean }): JSX.Element {
  const r = () => props.routing;
  const root = () => props.path.length === 0;
  const node = () => routeAt(r().form(), props.path) ?? emptyRoute();
  const edit = (fn: (n: RouteForm) => void) =>
    r().editForm((f) => {
      const n = routeAt(f, props.path);
      if (n) fn(n);
    });
  const label = () => (root() ? "root route" : `route ${props.path.map((i) => i + 1).join(".")}`);
  const receiverOpts = () => [{ value: "", label: root() ? "(none)" : "(inherit)" }, ...props.receivers.map((n) => ({ value: n, label: n })), ...(node().receiver && !props.receivers.includes(node().receiver) ? [{ value: node().receiver, label: `${node().receiver} (missing)` }] : [])];
  const dis = () => !!props.disabled;
  const up = () => props.path.slice(0, -1);
  const idx = () => props.path[props.path.length - 1]!;

  return (
    <div class="am-route" classList={{ "am-route-root": root() }} data-route={props.path.join(".")} role="group" aria-label={label()}>
      <div class="am-route-head">
        <span class="am-route-name">{label()}</span>
        <Show when={!root()}>
          <button
            type="button"
            class="tool set-ico"
            disabled={dis()}
            aria-label={`Remove ${label()}`}
            onClick={() =>
              r().editForm((f) => {
                const parent = routeAt(f, up());
                parent?.routes.splice(idx(), 1);
              })
            }
          >
            ×
          </button>
        </Show>
      </div>
      <Show when={!root()}>
        <div class="am-field">
          <span class="am-label">Matchers</span>
          <MatchersEditor value={node().matchers} label={`${label()} matchers`} disabled={dis()} onChange={(v) => edit((n) => void (n.matchers = v))} />
        </div>
      </Show>
      <div class="am-field am-row">
        <label class="am-label" for={`am-rcv-${props.path.join("-") || "root"}`}>
          Receiver
        </label>
        <Select id={`am-rcv-${props.path.join("-") || "root"}`} class="set-input" value={node().receiver} disabled={dis()} options={receiverOpts()} onChange={(v) => edit((n) => void (n.receiver = v))} />
        <Show when={!root()}>
          <label class="am-check">
            <input type="checkbox" checked={node().continue} disabled={dis()} onChange={(e) => edit((n) => void (n.continue = e.currentTarget.checked))} />
            continue
            <InfoTip id={`am-help-cont-${props.path.join("-")}`} label="Info for continue" text="Keep trying the next sibling routes after this one matches, so one alert can go to several receivers." />
          </label>
        </Show>
      </div>
      <div class="am-field am-row">
        <span class="am-label">
          Group by
          <InfoTip id={`am-help-gb-${props.path.join("-") || "root"}`} label="Info for group by" text="Alerts with the same value for these labels go in one message. Use ... to group by every label, which means no grouping." />
        </span>
        <ChipsInput value={node().groupBy} label={`${label()} group by`} disabled={dis()} placeholder="alertname" onChange={(v) => edit((n) => void (n.groupBy = v))} />
      </div>
      <div class="am-field am-row">
        <For
          each={
            [
              ["groupWait", "group_wait", "30s"],
              ["groupInterval", "group_interval", "5m"],
              ["repeatInterval", "repeat_interval", "4h"],
            ] as const
          }
        >
          {([key, label2, ph]) => (
            <label class="am-timer">
              {label2}
              <input class="set-input am-dur" type="text" aria-label={`${label()} ${label2}`} placeholder={ph} value={node()[key]} disabled={dis()} onInput={(e) => edit((n) => void (n[key] = e.currentTarget.value.trim()))} />
            </label>
          )}
        </For>
        <InfoTip
          id={`am-help-timers-${props.path.join("-") || "root"}`}
          label="Info for the timers"
          text="group_wait: how long to wait for more alerts before the first message of a group. group_interval: how long before a new message about new alerts in the group. repeat_interval: how long before a still-firing group is sent again. Empty takes the parent's value. Examples: 30s, 5m, 4h."
        />
      </div>
      <Show when={props.intervals.length > 0}>
        <div class="am-field">
          <span class="am-label">Mute during</span>
          <CheckList options={props.intervals.map((v) => ({ value: v, label: v }))} selected={node().muteTimeIntervals} label={`${label()} mute time intervals`} disabled={dis()} onChange={(v) => edit((n) => void (n.muteTimeIntervals = v))} />
        </div>
        <div class="am-field">
          <span class="am-label">Active only during</span>
          <CheckList options={props.intervals.map((v) => ({ value: v, label: v }))} selected={node().activeTimeIntervals} label={`${label()} active time intervals`} disabled={dis()} onChange={(v) => edit((n) => void (n.activeTimeIntervals = v))} />
        </div>
      </Show>
      <div class="am-children">
        <Index each={node().routes}>{(_, i) => <RouteEditor routing={r()} path={[...props.path, i]} receivers={props.receivers} intervals={props.intervals} disabled={props.disabled} />}</Index>
      </div>
      <button type="button" class="btn am-add" disabled={dis()} onClick={() => edit((n) => void n.routes.push(emptyRoute()))}>
        &lt;Add sub-route&gt;
      </button>
    </div>
  );
}

function TestLabels(props: { routing: RoutingStore }): JSX.Element {
  const r = () => props.routing;
  const [open, setOpen] = createSignal(false);
  const set = (i: number, patch: Partial<{ key: string; value: string }>) => r().setTestLabels((l) => l.map((x, j) => (j === i ? { ...x, ...patch } : x)));
  return (
    <div class="am-test" data-routing-test="">
      <h4 class="am-sub">
        <button type="button" class="am-fold" aria-expanded={open()} onClick={() => setOpen(!open())}>
          {open() ? "▾" : "▸"} Test labels
        </button>
        <InfoTip id="am-help-test" label="Info for test labels" text="Type the labels of an alert to see which routes it takes, with their groups and timers, and whether a silence or inhibit rule would mute it. It uses the saved configuration: save your changes first." />
      </h4>
      <Show when={open()}>
        <Index each={r().testLabels()}>
          {(l, i) => (
            <div class="am-row">
              <input class="set-input" type="text" aria-label={`Test label name ${i + 1}`} placeholder="label" value={l().key} onInput={(e) => set(i, { key: e.currentTarget.value })} />
              <span aria-hidden="true">=</span>
              <input
                class="set-input"
                type="text"
                aria-label={`Test label value ${i + 1}`}
                placeholder="value"
                value={l().value}
                onInput={(e) => set(i, { value: e.currentTarget.value })}
                onKeyDown={(e) => {
                  if (e.key === "Enter") {
                    e.preventDefault();
                    e.stopPropagation();
                    void r().runTest();
                  }
                }}
              />
              <button type="button" class="tool set-ico" aria-label={`Remove test label ${i + 1}`} onClick={() => r().setTestLabels((x) => x.filter((_, j) => j !== i))}>
                ×
              </button>
            </div>
          )}
        </Index>
        <div class="al-mute-controls">
          <button type="button" class="btn am-add" onClick={() => r().setTestLabels((x) => [...x, { key: "", value: "" }])}>
            &lt;Add label&gt;
          </button>
          <button type="button" class="btn" disabled={r().testing()} onClick={() => void r().runTest()}>
            &lt;Test&gt;
          </button>
        </div>
        <Show when={r().testResult()} keyed>
          {(t) => (
            <div class="am-result" data-test-result="" aria-live="polite">
              <Show when={(t.routes ?? []).length > 0} fallback={<p class="set-note">No route matches these labels.</p>}>
                <table class="al-table al-log" aria-label="Matched routes">
                  <thead>
                    <tr>
                      <th scope="col">Receiver</th>
                      <th scope="col">Group by</th>
                      <th scope="col">group_wait</th>
                      <th scope="col">group_interval</th>
                      <th scope="col">repeat_interval</th>
                      <th scope="col">continue</th>
                    </tr>
                  </thead>
                  <tbody>
                    <For each={t.routes}>
                      {(m) => (
                        <tr>
                          <td>{m.receiver}</td>
                          <td>{(m.groupBy ?? []).join(", ") || "-"}</td>
                          <td>{m.groupWait}</td>
                          <td>{m.groupInterval}</td>
                          <td>{m.repeatInterval}</td>
                          <td>{m.continue ? "yes" : "no"}</td>
                        </tr>
                      )}
                    </For>
                  </tbody>
                </table>
              </Show>
              <p class="set-note">Silenced by: {(t.silencedBy ?? []).join(", ") || "none"}. Inhibited by: {(t.inhibitedBy ?? []).join(", ") || "none"}.</p>
            </div>
          )}
        </Show>
      </Show>
    </div>
  );
}
