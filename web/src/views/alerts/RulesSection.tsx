// RULES and LIMITS sections of ClusterAlertsPanel: per-kind rule switches, thresholds,
// namespace include/exclude filters, repeat interval, hourly message cap, and resolved messages.

import { For, Show, useContext, type JSX } from "solid-js";
import { InfoTip } from "../../components/InfoTip";
import { Select } from "../../components/Select";
import { SourceBadge } from "../../components/SourceBadge";
import { EnvCtx } from "../env";
import { DEFAULT_MAX_PER_HOUR, DEFAULT_REPEAT_HOURS, defaultRule, defaultSeverity, KIND_INFO, ruleThresholdBounds, ruleThresholdError, SEVERITIES, type Severity } from "./api";
import { NsMultiSelect } from "./NsMultiSelect";
import { noMouseFocus, RowEditIcons, ruleNsSummary, sameRule, type RowId } from "./shared";
import type { AlertsPanelStore } from "./store";

export function RulesSection(props: { store: AlertsPanelStore }): JSX.Element {
  const v = () => props.store.view()!;
  const s = () => props.store.settings()!;
  const kinds = () => props.store.visibleKinds();

  return (
    <section class="set-group" aria-label="Rules">
      <h3 class="set-group-title">
        RULES ({kinds().filter((k) => s().rules[k]?.enabled).length} ON · {v().open} {v().open === 1 ? "ALERT" : "ALERTS"} OPEN)
      </h3>
      <For each={kinds()}>
        {(k) => {
          const info = KIND_INFO[k];
          const rid: RowId = `rule:${k}`;
          const rule = () => s().rules[k];
          const def = () => defaultRule(k, v().forecastMetricsConfigured);
          const dirty = () => props.store.ruleDirty(k);
          const atDef = () => sameRule(rule(), def(), k);
          return (
            <div
              id={`al-row-${rid}`}
              data-rule={k}
              class="set-row"
              classList={{ "set-sel": props.store.isSel(rid), "set-dirty": dirty() }}
              onClick={props.store.rowClick(rid)}
            >
              <span class="set-mark" aria-hidden="true">
                {props.store.isSel(rid) ? "▶" : ""}
              </span>
              <div class="set-id">
                <div class="set-head">
                  <span class="set-key">{info.title}</span>
                  <InfoTip id={`al-help-rule-${k}`} for={`al-on-${k}`} label={`Info for ${info.title}`} text={info.help} />
                  <span class={`set-src ${rule().enabled ? "al-badge-on" : "al-badge-off"}`}>{rule().enabled ? "on" : "off"}</span>
                  <Show when={dirty()}>
                    <span class="set-edited">● edited</span>
                  </Show>
                </div>
                <div class="set-sub">
                  <span class="set-meta">
                    default {def().enabled ? "on" : "off"}
                    {info.unit ? ` · ${info.defaultThreshold} ${info.unit}` : ""}
                  </span>
                  <Show when={v().status.ruleErrors?.[k]}>
                    {(m) => (
                      <span class="set-problem" role="alert">
                        {m()}
                      </span>
                    )}
                  </Show>
                </div>
              </div>
              <span class="set-edit al-rule-ctl">
                <span class="al-rule-top">
                  <button
                    id={`al-on-${k}`}
                    type="button"
                    role="checkbox"
                    aria-checked={rule().enabled}
                    aria-label={`${info.title} enabled`}
                    aria-describedby={`al-help-rule-${k}`}
                    class={`set-bool ${rule().enabled ? "set-bool-on" : "set-bool-off"}`}
                    tabindex="-1"
                    onMouseDown={noMouseFocus}
                    onClick={() => {
                      props.store.setSelRow(rid);
                      props.store.editRule(k, { enabled: !rule().enabled });
                      props.store.focusList();
                    }}
                  >
                    {rule().enabled ? "[x] on" : "[ ] off"}
                  </button>
                  <Show when={ruleThresholdBounds(k)}>
                    {(bounds) => (
                      <label class="al-rule-th">
                        <input
                          id={`al-th-${k}`}
                          type="number"
                          min={bounds().min}
                          max={bounds().max}
                          class="set-input set-num al-num-in"
                          aria-label={`${info.title} threshold in ${bounds().unit}`}
                          aria-invalid={!!ruleThresholdError(k, rule().threshold)}
                          value={rule().threshold ?? ""}
                          onFocus={() => props.store.setSelRow(rid)}
                          onInput={(e) => props.store.editRule(k, { threshold: Number(e.currentTarget.value) || 0 })}
                          onKeyDown={props.store.inputBlurKeys}
                        />
                        <span class="set-dur-unit">{bounds().unit}</span>
                      </label>
                    )}
                  </Show>
                  <Select
                    id={`al-sev-${k}`}
                    class="set-input al-sev"
                    aria-label={`${info.title} severity`}
                    value={rule().severity || defaultSeverity(k)}
                    options={SEVERITIES.map((s) => ({ value: s, label: s }))}
                    onFocus={() => props.store.setSelRow(rid)}
                    onChange={(sv) => props.store.editRule(k, { severity: sv === defaultSeverity(k) ? undefined : (sv as Severity) })}
                  />
                </span>
                <Show when={info.scoped}>
                  <Show
                    when={props.store.editingRuleNs()[k]}
                    fallback={
                      <span class="al-rule-ns-view">
                        <span class="al-ns-summary">{ruleNsSummary(rule())}</span>
                        <button
                          type="button"
                          class="btn al-ns-edit"
                          tabindex="-1"
                          aria-label={`Edit ${info.title} namespaces`}
                          onMouseDown={noMouseFocus}
                          onClick={() => {
                            props.store.setSelRow(rid);
                            props.store.setEditingRuleNs((p) => ({ ...p, [k]: true }));
                          }}
                        >
                          &lt;Edit&gt;
                        </button>
                      </span>
                    }
                  >
                    <span class="al-rule-ns">
                      <NsMultiSelect
                        id={`al-inc-${k}`}
                        label={`${info.title}: only these namespaces`}
                        placeholder="only ns (all)"
                        selected={rule().include ?? []}
                        options={props.store.clusterNamespaces()}
                        onFocus={() => props.store.setSelRow(rid)}
                        onChange={(next) => props.store.editRule(k, { include: next })}
                      />
                      <NsMultiSelect
                        id={`al-exc-${k}`}
                        label={`${info.title}: not these namespaces`}
                        placeholder="not ns (none)"
                        selected={rule().exclude ?? []}
                        options={props.store.clusterNamespaces()}
                        onFocus={() => props.store.setSelRow(rid)}
                        onChange={(next) => props.store.editRule(k, { exclude: next })}
                      />
                      <button
                        type="button"
                        class="btn al-ns-done"
                        tabindex="-1"
                        aria-label={`Done editing ${info.title} namespaces`}
                        onMouseDown={noMouseFocus}
                        onClick={() => {
                          props.store.setSelRow(rid);
                          props.store.setEditingRuleNs((p) => ({ ...p, [k]: false }));
                          props.store.focusList();
                        }}
                      >
                        &lt;Done&gt;
                      </button>
                    </span>
                  </Show>
                </Show>
              </span>
              <RowEditIcons
                resetDisabled={atDef()}
                resetTitle="Reset rule to default (R)"
                resetLabel={`Reset ${info.title} to default`}
                onReset={() => {
                  props.store.setSelRow(rid);
                  props.store.resetRowToDefault(rid);
                }}
                undoDisabled={!dirty()}
                undoLabel={`Undo ${info.title} change`}
                onUndo={() => {
                  props.store.setSelRow(rid);
                  props.store.undoRow(rid);
                }}
              />
            </div>
          );
        }}
      </For>
    </section>
  );
}

export function LimitsSection(props: { store: AlertsPanelStore }): JSX.Element {
  const v = () => props.store.view()!;
  const s = () => props.store.settings()!;
  const env = useContext(EnvCtx);
  const resolved = () => Boolean(s().sendResolved);
  /** Helm turns the resolved messages on: the switch is shown, not changed here. */
  const resolvedLocked = () => props.store.resolvedHelmSet();

  return (
    <section class="set-group" aria-label="Limits">
      <h3 class="set-group-title">LIMITS</h3>

      <div
        id="al-row-repeatHours"
        data-setting="repeatHours"
        class="set-row"
        classList={{ "set-sel": props.store.isSel("repeatHours"), "set-dirty": props.store.repeatDirty() }}
        onClick={props.store.rowClick("repeatHours")}
      >
        <span class="set-mark" aria-hidden="true">
          {props.store.isSel("repeatHours") ? "▶" : ""}
        </span>
        <div class="set-id">
          <div class="set-head">
            <label class="set-key" for="al-in-repeat">
              Repeat interval
            </label>
            <InfoTip
              id="al-help-repeatHours"
              for="al-in-repeat"
              label="Info for Repeat interval"
              text="Repeat an open alert after this many hours (1–168)."
            />
            <Show when={props.store.repeatDirty()}>
              <span class="set-edited">● edited</span>
            </Show>
          </div>
          <div class="set-sub">
            <span class="set-meta">
              default {DEFAULT_REPEAT_HOURS} hours
              <Show when={props.store.repeatDirty()}>
                <span class="set-was"> · was {v().settings.repeatHours}</span>
              </Show>
            </span>
          </div>
        </div>
        <span class="set-edit al-inline-num">
          <input
            id="al-in-repeat"
            type="number"
            min="1"
            max="168"
            class="set-input set-num al-num-in"
            aria-describedby="al-help-repeatHours"
            value={s().repeatHours}
            onFocus={() => props.store.setSelRow("repeatHours")}
            onInput={(e) => props.store.editSettings((st) => void (st.repeatHours = Number(e.currentTarget.value) || 0))}
            onKeyDown={props.store.inputBlurKeys}
          />
          <span class="set-dur-unit">hours</span>
        </span>
        <RowEditIcons
          resetDisabled={s().repeatHours === DEFAULT_REPEAT_HOURS}
          resetTitle={`Reset to default (${DEFAULT_REPEAT_HOURS}) (R)`}
          resetLabel="Reset repeat interval to default"
          onReset={() => {
            props.store.setSelRow("repeatHours");
            props.store.resetRowToDefault("repeatHours");
          }}
          undoDisabled={!props.store.repeatDirty()}
          undoLabel="Undo repeat interval change"
          onUndo={() => {
            props.store.setSelRow("repeatHours");
            props.store.undoRow("repeatHours");
          }}
        />
      </div>

      <div
        id="al-row-maxPerHour"
        data-setting="maxPerHour"
        class="set-row"
        classList={{ "set-sel": props.store.isSel("maxPerHour"), "set-dirty": props.store.maxDirty() }}
        onClick={props.store.rowClick("maxPerHour")}
      >
        <span class="set-mark" aria-hidden="true">
          {props.store.isSel("maxPerHour") ? "▶" : ""}
        </span>
        <div class="set-id">
          <div class="set-head">
            <label class="set-key" for="al-in-max">
              Max messages per hour
            </label>
            <InfoTip
              id="al-help-maxPerHour"
              for="al-in-max"
              label="Info for Max messages per hour"
              text="Maximum alert messages sent to the alert group or channel per hour (1–600)."
            />
            <Show when={props.store.maxDirty()}>
              <span class="set-edited">● edited</span>
            </Show>
          </div>
          <div class="set-sub">
            <span class="set-meta">
              default {DEFAULT_MAX_PER_HOUR} / hour
              <Show when={props.store.maxDirty()}>
                <span class="set-was"> · was {v().settings.maxPerHour}</span>
              </Show>
            </span>
          </div>
        </div>
        <span class="set-edit al-inline-num">
          <input
            id="al-in-max"
            type="number"
            min="1"
            max="600"
            class="set-input set-num al-num-in"
            aria-describedby="al-help-maxPerHour"
            value={s().maxPerHour}
            onFocus={() => props.store.setSelRow("maxPerHour")}
            onInput={(e) => props.store.editSettings((st) => void (st.maxPerHour = Number(e.currentTarget.value) || 0))}
            onKeyDown={props.store.inputBlurKeys}
          />
          <span class="set-dur-unit">/ hour</span>
        </span>
        <RowEditIcons
          resetDisabled={s().maxPerHour === DEFAULT_MAX_PER_HOUR}
          resetTitle={`Reset to default (${DEFAULT_MAX_PER_HOUR}) (R)`}
          resetLabel="Reset max messages per hour to default"
          onReset={() => {
            props.store.setSelRow("maxPerHour");
            props.store.resetRowToDefault("maxPerHour");
          }}
          undoDisabled={!props.store.maxDirty()}
          undoLabel="Undo max messages per hour change"
          onUndo={() => {
            props.store.setSelRow("maxPerHour");
            props.store.undoRow("maxPerHour");
          }}
        />
      </div>

      <div
        id="al-row-sendResolved"
        data-setting="sendResolved"
        class="set-row"
        classList={{ "set-sel": props.store.isSel("sendResolved"), "set-dirty": props.store.resolvedDirty() }}
        onClick={props.store.rowClick("sendResolved")}
      >
        <span class="set-mark" aria-hidden="true">
          {props.store.isSel("sendResolved") ? "▶" : ""}
        </span>
        <div class="set-id">
          <div class="set-head">
            <span class="set-key">Resolved messages</span>
            <InfoTip
              id="al-help-sendResolved"
              for="al-in-sendResolved"
              label="Info for Resolved messages"
              text="Also send the chat channels a message when an alert resolves. Off means fewer messages; resolved alerts still show in History. A channel can have its own value from Helm. Webhooks have their own switch in Routing."
            />
            <Show when={resolvedLocked()}>
              <SourceBadge state="helm" inCluster={!!env?.me?.inCluster} localKind="flag" helmKey="alerts.sendResolved" />
            </Show>
            <Show when={props.store.resolvedDirty()}>
              <span class="set-edited">● edited</span>
            </Show>
          </div>
          <div class="set-sub">
            <span class="set-meta">
              default {resolvedLocked() ? "on" : "off"}
              <Show when={props.store.resolvedDirty()}>
                <span class="set-was"> · was {v().settings.sendResolved ? "on" : "off"}</span>
              </Show>
            </span>
          </div>
        </div>
        <span class="set-edit">
          <button
            id="al-in-sendResolved"
            type="button"
            role="checkbox"
            aria-checked={resolved()}
            aria-label="Resolved messages enabled"
            aria-describedby="al-help-sendResolved"
            class={`set-bool ${resolved() ? "set-bool-on" : "set-bool-off"}`}
            tabindex="-1"
            disabled={resolvedLocked()}
            onMouseDown={noMouseFocus}
            onClick={() => {
              props.store.setSelRow("sendResolved");
              props.store.editSettings((st) => void (st.sendResolved = !st.sendResolved));
              props.store.focusList();
            }}
          >
            {resolved() ? "[x] on" : "[ ] off"}
          </button>
        </span>
        <RowEditIcons
          resetDisabled={resolved() === resolvedLocked()}
          resetTitle={`Reset to default (${resolvedLocked() ? "on" : "off"}) (R)`}
          resetLabel="Reset resolved messages to default"
          onReset={() => {
            props.store.setSelRow("sendResolved");
            props.store.resetRowToDefault("sendResolved");
          }}
          undoDisabled={!props.store.resolvedDirty()}
          undoLabel="Undo resolved messages change"
          onUndo={() => {
            props.store.setSelRow("sendResolved");
            props.store.undoRow("sendResolved");
          }}
        />
      </div>
    </section>
  );
}
