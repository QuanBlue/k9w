// ASSISTANT IN THE GROUP section of ClusterAlertsPanel: chat toggle, role, allowed namespaces, and model.

import { Show, type JSX } from "solid-js";
import { Check } from "../../components/Check";
import { Select } from "../../components/Select";
import type { Role } from "./api";
import { NsMultiSelect } from "./NsMultiSelect";
import { idxOf, noMouseFocus, RowEditIcons, SUPER_ADMIN_ONLY } from "./shared";
import type { AlertsPanelStore } from "./store";

export function AssistantSection(props: { store: AlertsPanelStore }): JSX.Element {
  const v = () => props.store.view()!;
  const s = () => props.store.settings()!;

  return (
    <section class="set-group" aria-label="Assistant in the group">
      <h3 class="set-group-title">ASSISTANT IN THE GROUP</h3>
      <Show when={!v().ai}>
        <p class="set-note">
          ⓘ The AI assistant is off, so the group gets alerts only.
          <Show when={props.store.getOnOpenSetting()}>
            {(openSetting) => (
              <>
                {" "}
                <button type="button" class="btn banner-jump" onClick={() => openSetting()("feature-ai")}>
                  Open Server → feature-ai
                </button>
              </>
            )}
          </Show>
        </p>
      </Show>
      <p class="set-note set-note-warn">⚠ Everyone in the group can ask and read answers; the assistant reads as the role below, never reads Secrets, and changes nothing.</p>

      {/* Group questions */}
      <div
        id="al-row-chat"
        data-setting="chat"
        class="set-row"
        classList={{ "set-sel": props.store.sel() === idxOf("chat"), "set-dirty": props.store.chatDirty() }}
        onClick={props.store.rowClick("chat")}
      >
        <span class="set-mark" aria-hidden="true">
          {props.store.sel() === idxOf("chat") ? "▶" : ""}
        </span>
        <div class="set-id">
          <div class="set-head">
            <span class="set-key">Group questions</span>
            <span class={`set-src ${s().chat ? "al-badge-on" : "al-badge-off"}`}>{s().chat ? "on" : "off"}</span>
            <Show when={props.store.chatDirty()}>
              <span class="set-edited">● edited</span>
            </Show>
          </div>
          <div class="set-sub">
            <span class="set-help">
              Members may ask ({v().limits.questionsPerHour} an hour for the group, {v().limits.questionsPerUserPerMinute} a minute each).
            </span>
            <span class="set-meta">
              default on{!v().canManageBot ? ` · ${SUPER_ADMIN_ONLY}` : ""}
            </span>
          </div>
        </div>
        <span class="set-edit">
          <Show when={v().canManageBot} fallback={<span class={`set-value ${s().chat ? "set-val-on" : "set-val-off"}`}>{s().chat ? "on" : "off"}</span>}>
            <button
              id="al-in-chat"
              type="button"
              role="checkbox"
              aria-checked={s().chat}
              aria-label="Group questions enabled"
              class={`set-bool ${s().chat ? "set-bool-on" : "set-bool-off"}`}
              tabindex="-1"
              onMouseDown={noMouseFocus}
              onClick={() => {
                props.store.setSel(idxOf("chat"));
                props.store.editSettings((st) => void (st.chat = !st.chat));
                props.store.focusList();
              }}
            >
              {s().chat ? "[x] on" : "[ ] off"}
            </button>
          </Show>
        </span>
        <RowEditIcons
          resetDisabled={!v().canManageBot || s().chat === true}
          resetTitle="Reset to default (on) (R)"
          resetLabel="Reset group questions to default"
          onReset={() => {
            props.store.setSel(idxOf("chat"));
            props.store.resetRowToDefault("chat");
          }}
          undoDisabled={!props.store.chatDirty()}
          undoLabel="Undo group questions change"
          onUndo={() => {
            props.store.setSel(idxOf("chat"));
            props.store.undoRow("chat");
          }}
        />
      </div>

      {/* Private Secret links */}
      <div
        id="al-row-privateSecrets"
        data-setting="privateSecrets"
        class="set-row"
        classList={{ "set-sel": props.store.sel() === idxOf("privateSecrets"), "set-dirty": props.store.privateSecretsDirty() }}
        onClick={props.store.rowClick("privateSecrets")}
      >
        <span class="set-mark" aria-hidden="true">
          {props.store.sel() === idxOf("privateSecrets") ? "▶" : ""}
        </span>
        <div class="set-id">
          <div class="set-head">
            <span class="set-key">Private Secret links</span>
            <span class={`set-src ${s().privateSecrets ? "al-badge-on" : "al-badge-off"}`}>{s().privateSecrets ? "on" : "off"}</span>
            <Show when={props.store.privateSecretsDirty()}>
              <span class="set-edited">● edited</span>
            </Show>
          </div>
          <div class="set-sub">
            <span class="set-help">
              Allow paired users to request one-time Secret links in private chat after TOTP verification (also requires feature-secret-reveal).
            </span>
            <span class="set-meta">
              default off{!v().canManageBot ? ` · ${SUPER_ADMIN_ONLY}` : ""}
            </span>
          </div>
        </div>
        <span class="set-edit">
          <Check
            id="al-in-privateSecrets"
            class={`set-bool ${s().privateSecrets ? "set-bool-on" : "set-bool-off"}`}
            checked={Boolean(s().privateSecrets)}
            disabled={!v().canManageBot}
            title={!v().canManageBot ? SUPER_ADMIN_ONLY : undefined}
            tabIndex={-1}
            enterToggles
            aria-label="Private Secret links enabled"
            onMouseDown={noMouseFocus}
            onChange={(checked) => {
              props.store.setSel(idxOf("privateSecrets"));
              props.store.editSettings((st) => void (st.privateSecrets = checked));
              props.store.focusList();
            }}
          />
        </span>
        <RowEditIcons
          resetDisabled={!v().canManageBot || !s().privateSecrets}
          resetTitle="Reset to default (off) (R)"
          resetLabel="Reset private Secret links to default"
          onReset={() => {
            props.store.setSel(idxOf("privateSecrets"));
            props.store.resetRowToDefault("privateSecrets");
          }}
          undoDisabled={!props.store.privateSecretsDirty()}
          undoLabel="Undo private Secret links change"
          onUndo={() => {
            props.store.setSel(idxOf("privateSecrets"));
            props.store.undoRow("privateSecrets");
          }}
        />
      </div>

      {/* Secret values in the private chat */}
      <div
        id="al-row-secretsInChat"
        data-setting="secretsInChat"
        class="set-row"
        classList={{ "set-sel": props.store.sel() === idxOf("secretsInChat"), "set-dirty": props.store.secretsInChatDirty() }}
        onClick={props.store.rowClick("secretsInChat")}
      >
        <span class="set-mark" aria-hidden="true">
          {props.store.sel() === idxOf("secretsInChat") ? "▶" : ""}
        </span>
        <div class="set-id">
          <div class="set-head">
            <span class="set-key">Secrets in private chat</span>
            <span class={`set-src ${s().secretsInChat ? "al-badge-on" : "al-badge-off"}`}>{s().secretsInChat ? "on" : "off"}</span>
            <Show when={props.store.secretsInChatDirty()}>
              <span class="set-edited">● edited</span>
            </Show>
          </div>
          <div class="set-sub">
            <span class="set-help">
              After TOTP verification, send the Secret values in the private chat and delete that message after 60 seconds, instead of a link (needs Private Secret links). The values then pass through Telegram, whose servers and the devices of the person may keep a copy.
            </span>
            <span class="set-meta">
              default off{!v().canManageBot ? ` · ${SUPER_ADMIN_ONLY}` : ""}
            </span>
          </div>
        </div>
        <span class="set-edit">
          <Check
            id="al-in-secretsInChat"
            class={`set-bool ${s().secretsInChat ? "set-bool-on" : "set-bool-off"}`}
            checked={Boolean(s().secretsInChat)}
            disabled={!v().canManageBot}
            title={!v().canManageBot ? SUPER_ADMIN_ONLY : undefined}
            tabIndex={-1}
            enterToggles
            aria-label="Secrets in private chat enabled"
            onMouseDown={noMouseFocus}
            onChange={(checked) => {
              props.store.setSel(idxOf("secretsInChat"));
              props.store.editSettings((st) => void (st.secretsInChat = checked));
              props.store.focusList();
            }}
          />
        </span>
        <RowEditIcons
          resetDisabled={!v().canManageBot || !s().secretsInChat}
          resetTitle="Reset to default (off) (R)"
          resetLabel="Reset Secrets in private chat to default"
          onReset={() => {
            props.store.setSel(idxOf("secretsInChat"));
            props.store.resetRowToDefault("secretsInChat");
          }}
          undoDisabled={!props.store.secretsInChatDirty()}
          undoLabel="Undo Secrets in private chat change"
          onUndo={() => {
            props.store.setSel(idxOf("secretsInChat"));
            props.store.undoRow("secretsInChat");
          }}
        />
      </div>

      {/* Reads as role */}
      <div
        id="al-row-role"
        data-setting="role"
        class="set-row"
        classList={{ "set-sel": props.store.sel() === idxOf("role"), "set-dirty": props.store.roleDirty() }}
        onClick={props.store.rowClick("role")}
      >
        <span class="set-mark" aria-hidden="true">
          {props.store.sel() === idxOf("role") ? "▶" : ""}
        </span>
        <div class="set-id">
          <div class="set-head">
            <label class="set-key" for={v().canManageBot ? "al-in-role" : undefined}>
              Reads as
            </label>
            <Show when={props.store.roleDirty()}>
              <span class="set-edited">● edited</span>
            </Show>
          </div>
          <div class="set-sub">
            <span class="set-help">Kubernetes role impersonated when answering questions in this group.</span>
            <span class="set-meta">
              default viewer{!v().canManageBot ? ` · ${SUPER_ADMIN_ONLY}` : ""}
            </span>
          </div>
        </div>
        <span class="set-edit">
          <Show when={v().canManageBot} fallback={<span class="set-value">{s().identity.role}</span>}>
            <Select
              id="al-in-role"
              value={s().identity.role}
              options={["viewer", "editor", "admin"]}
              onChange={(val) => {
                props.store.setSel(idxOf("role"));
                props.store.editSettings((st) => void (st.identity.role = val as Role));
              }}
            />
          </Show>
        </span>
        <RowEditIcons
          resetDisabled={!v().canManageBot || s().identity.role === "viewer"}
          resetTitle="Reset to default (viewer) (R)"
          resetLabel="Reset reads-as role to default"
          onReset={() => {
            props.store.setSel(idxOf("role"));
            props.store.resetRowToDefault("role");
          }}
          undoDisabled={!props.store.roleDirty()}
          undoLabel="Undo reads-as role change"
          onUndo={() => {
            props.store.setSel(idxOf("role"));
            props.store.undoRow("role");
          }}
        />
      </div>

      {/* Allowed namespaces */}
      <div
        id="al-row-namespaces"
        data-setting="namespaces"
        class="set-row"
        classList={{ "set-sel": props.store.sel() === idxOf("namespaces"), "set-dirty": props.store.nsDirty() }}
        onClick={props.store.rowClick("namespaces")}
      >
        <span class="set-mark" aria-hidden="true">
          {props.store.sel() === idxOf("namespaces") ? "▶" : ""}
        </span>
        <div class="set-id">
          <div class="set-head">
            <label class="set-key" for={v().canManageBot ? "al-in-ns" : undefined}>
              Allowed namespaces
            </label>
            <Show when={props.store.nsDirty()}>
              <span class="set-edited">● edited</span>
            </Show>
          </div>
          <div class="set-sub">
            <span class="set-help">Restrict the group assistant to these namespaces (empty: all that the role allows).</span>
            <span class="set-meta">
              default all{!v().canManageBot ? ` · ${SUPER_ADMIN_ONLY}` : ""}
            </span>
          </div>
        </div>
        <span class="set-edit">
          <Show
            when={v().canManageBot}
            fallback={<span class="set-value">{s().identity.namespaces.length ? s().identity.namespaces.join(", ") : "all"}</span>}
          >
            <NsMultiSelect
              id="al-in-ns"
              label="Allowed namespaces"
              placeholder="all that the role allows"
              selected={s().identity.namespaces}
              options={props.store.clusterNamespaces()}
              onFocus={() => props.store.setSel(idxOf("namespaces"))}
              onChange={(next) => props.store.editSettings((st) => void (st.identity.namespaces = next))}
            />
          </Show>
        </span>
        <RowEditIcons
          resetDisabled={!v().canManageBot || s().identity.namespaces.length === 0}
          resetTitle="Reset to default (all) (R)"
          resetLabel="Reset allowed namespaces to default"
          onReset={() => {
            props.store.setSel(idxOf("namespaces"));
            props.store.resetRowToDefault("namespaces");
          }}
          undoDisabled={!props.store.nsDirty()}
          undoLabel="Undo allowed namespaces change"
          onUndo={() => {
            props.store.setSel(idxOf("namespaces"));
            props.store.undoRow("namespaces");
          }}
        />
      </div>

      {/* Model */}
      <div
        id="al-row-model"
        data-setting="model"
        class="set-row"
        classList={{ "set-sel": props.store.sel() === idxOf("model"), "set-dirty": props.store.modelDirty() }}
        onClick={props.store.rowClick("model")}
      >
        <span class="set-mark" aria-hidden="true">
          {props.store.sel() === idxOf("model") ? "▶" : ""}
        </span>
        <div class="set-id">
          <div class="set-head">
            <label class="set-key" for={v().canManageBot ? "al-in-model" : undefined}>
              Model
            </label>
            <Show when={props.store.modelDirty()}>
              <span class="set-edited">● edited</span>
            </Show>
          </div>
          <div class="set-sub">
            <span class="set-help">AI model used for group questions.</span>
            <span class="set-meta">
              default first usable model{!v().canManageBot ? ` · ${SUPER_ADMIN_ONLY}` : ""}
            </span>
          </div>
        </div>
        <span class="set-edit">
          <Show when={v().canManageBot} fallback={<span class="set-value">{s().model || "first usable model"}</span>}>
            <Select
              id="al-in-model"
              value={s().model}
              options={[{ value: "", label: "first usable model" }, ...v().models.map((m) => ({ value: m, label: m }))]}
              onChange={(val) => {
                props.store.setSel(idxOf("model"));
                props.store.editSettings((st) => void (st.model = val));
              }}
            />
          </Show>
        </span>
        <RowEditIcons
          resetDisabled={!v().canManageBot || s().model === ""}
          resetTitle="Reset to default (first usable model) (R)"
          resetLabel="Reset model to default"
          onReset={() => {
            props.store.setSel(idxOf("model"));
            props.store.resetRowToDefault("model");
          }}
          undoDisabled={!props.store.modelDirty()}
          undoLabel="Undo model change"
          onUndo={() => {
            props.store.setSel(idxOf("model"));
            props.store.undoRow("model");
          }}
        />
      </div>
    </section>
  );
}
