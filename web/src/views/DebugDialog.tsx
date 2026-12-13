// Debug containers dialog (Shift-d on pods, containers, and nodes; ADR 0027).
// Lazy-loaded chunk using the shared k9s Modal overlay and themed controls.

import { createSignal, For, onCleanup, onMount, Show, type JSX } from "solid-js";
import { getObjectJson, objectPath, type DebugFeatures, type DebugProfile } from "../api";
import { Check } from "../components/Check";
import { Modal } from "../components/Dialogs";
import { InfoTip, suppressFocusTip } from "../components/InfoTip";
import { Hints } from "../components/MenuBox";
import { Select } from "../components/Select";
import type { PodLike } from "../containers";
import {
  buildDebugMsg,
  DEBUG_COMMAND_HELP,
  DEBUG_COPY_HELP,
  DEBUG_MODE_HELP,
  DEBUG_PROFILE_HELP,
  debugAttachHelp,
  debugFormError,
  debugImageHelp,
  debugImageLabel,
  debugReplaceCommandHelp,
  debugReplaceContainerHelp,
  debugTargetHelp,
  defaultTargetContainer,
  podContainers,
  type DebugTarget,
  type PodContainerInfo,
} from "../debug";
import type { DebugMode } from "../ws/protocol";
import { mapNodeDebugError } from "../ws/errors";
import type { DebugLaunch } from "../writes";
import "./debug.css";

export type { DebugTarget };

export interface DebugDialogProps {
  target: DebugTarget;
  features: DebugFeatures;
  /** Optional API or WebSocket refusal error to surface clearly inside the dialog (e.g. Pod Security or missing namespace in node mode). */
  error?: { code?: number; message: string; reason?: string } | string | null;
  onStart: (msg: DebugLaunch) => void;
  onClose: () => void;
}

const FORM_HINTS = [
  ["tab", "next"],
  ["enter", "ok"],
  ["esc", "cancel"],
] as const;

const MODE_OPTIONS = [
  { value: "ephemeral", label: "Ephemeral container" },
  { value: "copy", label: "Copy pod" },
] as const;

export default function DebugDialog(props: DebugDialogProps): JSX.Element {
  const isNode = props.target.kind === "node";
  const defaultProfile = (): DebugProfile =>
    props.features.profiles.includes("general") ? "general" : (props.features.profiles[0] ?? "general");

  const [mode, setMode] = createSignal<DebugMode>(isNode ? "node" : "ephemeral");
  const [image, setImage] = createSignal(props.features.images[0]?.image ?? "");
  const [profile, setProfile] = createSignal<DebugProfile>(defaultProfile());
  const [command, setCommand] = createSignal("sh");

  // Pod container inspection for Target container (ephemeral) and Copy options.
  const [containers, setContainers] = createSignal<PodContainerInfo[] | null>(isNode ? [] : null);
  const [targetContainer, setTargetContainer] = createSignal(props.target.container ?? "");
  const [targetTouched, setTargetTouched] = createSignal(false);

  // Copy pod options.
  const [shareProcesses, setShareProcesses] = createSignal(true);
  const [stripLabels, setStripLabels] = createSignal(true);
  const [stripProbes, setStripProbes] = createSignal(true);
  const [setImages, setSetImages] = createSignal<Record<string, string>>({});
  const [replaceContainer, setReplaceContainer] = createSignal("");
  const [replaceCommand, setReplaceCommand] = createSignal("sleep infinity");
  const [attachTo, setAttachTo] = createSignal<"debug" | string>("debug");

  let firstFocus: HTMLElement | undefined;
  let alive = true;
  onCleanup(() => (alive = false));

  onMount(() => {
    suppressFocusTip(() => firstFocus?.focus());
    if (isNode) return;
    getObjectJson<PodLike>(objectPath({ group: "", version: "v1", resource: "pods" }, props.target.ns ?? "", props.target.name)).then(
      ({ object }) => {
        if (!alive) return;
        setContainers(podContainers(object));
        if (!targetTouched()) setTargetContainer(defaultTargetContainer(object, props.target.container));
      },
      () => {
        if (!alive) return;
        setContainers([]);
      },
    );
  });

  const formState = () => ({
    target: props.target,
    features: props.features,
    mode: isNode ? ("node" as const) : mode(),
    image: image(),
    profile: profile(),
    targetContainer: targetContainer(),
    command: command(),
    shareProcesses: shareProcesses(),
    stripLabels: stripLabels(),
    stripProbes: stripProbes(),
    setImages: setImages(),
    replaceContainer: replaceContainer(),
    replaceCommand: replaceCommand(),
    attachTo: attachTo(),
  });

  const problem = () => debugFormError(formState());
  const nodeNS = () => props.features.nodeNamespace?.trim() || "default";
  const mappedError = () => {
    const err = props.error;
    if (!err) return "";
    if (!isNode) return typeof err === "string" ? err : err.message;
    return mapNodeDebugError(typeof err === "string" ? { message: err } : err, nodeNS());
  };

  const title = () =>
    isNode
      ? `Debug node ${props.target.name}`
      : `Debug pod ${props.target.ns ? props.target.ns + "/" : ""}${props.target.name}`;

  const imageOptions = () =>
    props.features.images.map((entry) => ({
      value: entry.image,
      label: debugImageLabel(entry),
    }));

  const targetOptions = () => [
    ...(containers() ?? []).map((c) => ({
      value: c.name,
      label: c.name,
      note: c.running ? "running" : undefined,
    })),
    { value: "", label: "(none)" },
  ];

  const replaceContainerOptions = () => [
    { value: "", label: "(none)" },
    ...(containers() ?? []).map((c) => ({ value: c.name, label: c.name })),
  ];

  const attachOptions = () => {
    const rep = replaceContainer();
    const opts = [{ value: "debug", label: "Debug container" }];
    if (rep) opts.push({ value: rep, label: `Container: ${rep}` });
    return opts;
  };

  function submit(e: Event) {
    e.preventDefault();
    if (problem()) return;
    props.onStart(buildDebugMsg(formState()));
  }

  return (
    <Modal title={title()} class="dbg-dialog" danger={isNode} onCancel={props.onClose} foot={<Hints items={FORM_HINTS} />}>
      <form class="auth-form dbg-form" onSubmit={submit}>
        {/* Fixed height whatever the mode; help shows in InfoTip on hover, tap, or keyboard focus. */}
        <div class="dbg-body">
          <Show when={mappedError()}>
            {(err) => (
              <p class="confirm-warn" role="alert" data-dbg-error="">
                {err()}
              </p>
            )}
          </Show>
          <div class="dbg-fields">
            <div class="dbg-row">
              <span class="dbg-label info-tip-label">
                <label for={isNode ? undefined : "dbg-mode"}>Mode:</label>
                <InfoTip
                  id="dbg-help-mode"
                  for={isNode ? undefined : "dbg-mode"}
                  label="Info for Mode"
                  text={DEBUG_MODE_HELP[isNode ? "node" : mode()]}
                  data={{ "data-dbg-help": "mode" }}
                />
              </span>
              <div class="dbg-ctl">
                <Show
                  when={!isNode}
                  fallback={<span class="dbg-static" data-dbg-mode="node">Node (host namespaces + /host)</span>}
                >
                  <Select
                    id="dbg-mode"
                    aria-describedby="dbg-help-mode"
                    buttonRef={(el) => (firstFocus = el)}
                    value={mode()}
                    options={MODE_OPTIONS}
                    onChange={(v) => setMode(v as DebugMode)}
                  />
                </Show>
              </div>
            </div>

            <Show when={isNode}>
              <div class="dbg-row">
                <span class="dbg-label info-tip-label">
                  Namespace:
                  <InfoTip
                    id="dbg-help-node-namespace"
                    label="Info for Namespace"
                    text="Configured per cluster in Admin > Clusters > Edit > Debug."
                    data={{ "data-dbg-help": "node-namespace" }}
                  />
                </span>
                <div class="dbg-ctl">
                  <span class="dbg-static" data-dbg-node-ns={nodeNS()}>
                    {nodeNS()}
                  </span>
                </div>
              </div>
            </Show>

            <div class="dbg-row">
              <span class="dbg-label info-tip-label">
                <label for="dbg-image">Image:</label>
                <InfoTip
                  id="dbg-help-image"
                  for={props.features.images.length > 0 ? "dbg-image" : undefined}
                  label="Info for Image"
                  text={debugImageHelp(props.features.images, image())}
                  data={{ "data-dbg-help": "image" }}
                />
              </span>
              <div class="dbg-ctl">
                <Show
                  when={props.features.images.length > 0}
                  fallback={<span class="confirm-warn">No debug images configured</span>}
                >
                  <Select
                    id="dbg-image"
                    aria-describedby="dbg-help-image"
                    buttonRef={(el) => {
                      if (isNode) firstFocus = el;
                    }}
                    value={image()}
                    options={imageOptions()}
                    onChange={setImage}
                  />
                </Show>
              </div>
            </div>

            <div class="dbg-row">
              <span class="dbg-label info-tip-label">
                <label for="dbg-profile">Profile:</label>
                <InfoTip
                  id="dbg-help-profile"
                  for="dbg-profile"
                  label="Info for Profile"
                  text={DEBUG_PROFILE_HELP[profile()]}
                  data={{ "data-dbg-help": "profile" }}
                />
              </span>
              <div class="dbg-ctl">
                <Select
                  id="dbg-profile"
                  aria-describedby="dbg-help-profile"
                  value={profile()}
                  options={props.features.profiles}
                  onChange={(v) => setProfile(v as DebugProfile)}
                />
              </div>
            </div>

            <Show when={!isNode && mode() === "ephemeral"}>
              <div class="dbg-row">
                <span class="dbg-label info-tip-label">
                  <label for="dbg-target">Target container:</label>
                  <InfoTip
                    id="dbg-help-target"
                    for="dbg-target"
                    label="Info for Target container"
                    text={debugTargetHelp(targetContainer())}
                    data={{ "data-dbg-help": "target" }}
                  />
                </span>
                <div class="dbg-ctl">
                  <Show when={containers() !== null} fallback={<span class="dbg-note">reading pod containers…</span>}>
                    <Select
                      id="dbg-target"
                      aria-describedby="dbg-help-target"
                      value={targetContainer()}
                      options={targetOptions()}
                      onChange={(v) => {
                        setTargetTouched(true);
                        setTargetContainer(v);
                      }}
                    />
                  </Show>
                </div>
              </div>
            </Show>

            <div class="dbg-row">
              <span class="dbg-label info-tip-label">
                <label for="dbg-command">Command:</label>
                <InfoTip
                  id="dbg-help-command"
                  for="dbg-command"
                  label="Info for Command"
                  text={DEBUG_COMMAND_HELP}
                  data={{ "data-dbg-help": "command" }}
                />
              </span>
              <div class="dbg-ctl">
                <input
                  id="dbg-command"
                  autocomplete="off"
                  autocapitalize="off"
                  spellcheck={false}
                  placeholder="sh"
                  aria-describedby="dbg-help-command"
                  value={command()}
                  onInput={(e) => setCommand(e.currentTarget.value)}
                />
              </div>
            </div>
          </div>

          <Show when={!isNode && mode() === "copy"}>
            <div class="dbg-section" data-dbg-copy="">
              <h3 class="dbg-section-title">Copy options</h3>
              <div class="dbg-checks">
                <div class="dbg-row dbg-check-row">
                  <Check id="dbg-share-proc" class="dbg-check" aria-describedby="dbg-help-share-processes" checked={shareProcesses()} onChange={setShareProcesses}>
                    Share processes
                  </Check>
                  <InfoTip
                    id="dbg-help-share-processes"
                    for="dbg-share-proc"
                    label="Info for Share processes"
                    text={DEBUG_COPY_HELP.shareProcesses}
                    data={{ "data-dbg-help": "share-processes" }}
                  />
                </div>
                <div class="dbg-row dbg-check-row">
                  <Check id="dbg-strip-labels" class="dbg-check" aria-describedby="dbg-help-strip-labels" checked={stripLabels()} onChange={setStripLabels}>
                    Strip labels
                  </Check>
                  <InfoTip
                    id="dbg-help-strip-labels"
                    for="dbg-strip-labels"
                    label="Info for Strip labels"
                    text={DEBUG_COPY_HELP.stripLabels}
                    data={{ "data-dbg-help": "strip-labels" }}
                  />
                </div>
                <div class="dbg-row dbg-check-row">
                  <Check id="dbg-strip-probes" class="dbg-check" aria-describedby="dbg-help-strip-probes" checked={stripProbes()} onChange={setStripProbes}>
                    Strip probes
                  </Check>
                  <InfoTip
                    id="dbg-help-strip-probes"
                    for="dbg-strip-probes"
                    label="Info for Strip probes"
                    text={DEBUG_COPY_HELP.stripProbes}
                    data={{ "data-dbg-help": "strip-probes" }}
                  />
                </div>
              </div>

              <Show when={(containers()?.length ?? 0) > 0}>
                <div class="dbg-fields dbg-sub">
                  <div class="dbg-row">
                    <span class="dbg-label info-tip-label">
                      <label for="dbg-replace-c">Replace command:</label>
                      <InfoTip
                        id="dbg-help-replace-container"
                        for="dbg-replace-c"
                        label="Info for Replace command"
                        text={debugReplaceContainerHelp(replaceContainer())}
                        data={{ "data-dbg-help": "replace-container" }}
                      />
                    </span>
                    <div class="dbg-ctl">
                      <Select
                        id="dbg-replace-c"
                        aria-describedby="dbg-help-replace-container"
                        value={replaceContainer()}
                        options={replaceContainerOptions()}
                        onChange={(v) => {
                          setReplaceContainer(v);
                          if (!v || (attachTo() !== "debug" && attachTo() !== v)) setAttachTo("debug");
                        }}
                      />
                    </div>
                  </div>

                  <Show when={replaceContainer() !== ""}>
                    <div class="dbg-row">
                      <span class="dbg-label info-tip-label">
                        <label for="dbg-replace-cmd">Container command:</label>
                        <InfoTip
                          id="dbg-help-replace-command"
                          for="dbg-replace-cmd"
                          label="Info for Container command"
                          text={debugReplaceCommandHelp(replaceContainer())}
                          data={{ "data-dbg-help": "replace-command" }}
                        />
                      </span>
                      <div class="dbg-ctl">
                        <input
                          id="dbg-replace-cmd"
                          autocomplete="off"
                          autocapitalize="off"
                          spellcheck={false}
                          placeholder="sleep infinity"
                          aria-describedby="dbg-help-replace-command"
                          value={replaceCommand()}
                          onInput={(e) => setReplaceCommand(e.currentTarget.value)}
                        />
                      </div>
                    </div>

                    <div class="dbg-row">
                      <span class="dbg-label info-tip-label">
                        <label for="dbg-attach">Attach to:</label>
                        <InfoTip
                          id="dbg-help-attach-to"
                          for="dbg-attach"
                          label="Info for Attach to"
                          text={debugAttachHelp(attachTo())}
                          data={{ "data-dbg-help": "attach-to" }}
                        />
                      </span>
                      <div class="dbg-ctl">
                        <Select
                          id="dbg-attach"
                          aria-describedby="dbg-help-attach-to"
                          value={attachTo()}
                          options={attachOptions()}
                          onChange={setAttachTo}
                        />
                      </div>
                    </div>
                  </Show>
                </div>

                <div class="dbg-sub">
                  <div class="dbg-row dbg-check-row">
                    <h4 class="dbg-section-title dbg-label">Set image per container</h4>
                    <InfoTip
                      id="dbg-help-set-image"
                      label="Info for Set image per container"
                      text={DEBUG_COPY_HELP.setImage}
                      data={{ "data-dbg-help": "set-image" }}
                    />
                  </div>
                  <div class="dbg-fields">
                    <For each={containers() ?? []}>
                      {(c) => (
                        <div class="dbg-row">
                          <label class="dbg-label" for={`dbg-img-${c.name}`}>{c.name}:</label>
                          <div class="dbg-ctl">
                            <Select
                              id={`dbg-img-${c.name}`}
                              value={setImages()[c.name] ?? ""}
                              options={[
                                { value: "", label: `(keep ${c.image || "current"})` },
                                ...imageOptions(),
                              ]}
                              onChange={(v) => setSetImages((m) => ({ ...m, [c.name]: v }))}
                            />
                          </div>
                        </div>
                      )}
                    </For>
                  </div>
                </div>
              </Show>
            </div>
          </Show>

          <Show when={!isNode && mode() === "copy" && !stripLabels()}>
            <p class="confirm-warn">Keeping labels lets a ReplicaSet or Service adopt the copy pod, and the controller may scale the real pod down.</p>
          </Show>
          <Show when={isNode}>
            <p class="confirm-warn">Node debug grants host-level access via host namespaces and /host. Delete happens automatically when the session ends.</p>
          </Show>
          <Show when={profile() === "sysadmin"}>
            <p class="confirm-warn">The sysadmin profile runs the debug container privileged.</p>
          </Show>
        </div>

        <Show when={problem()}>
          <p class="confirm-warn dbg-problem" role="alert" data-dbg-problem="">
            {problem()}
          </p>
        </Show>

        <div class="row">
          <button type="submit" class="btn" classList={{ "btn-danger": isNode, "btn-save": !isNode }} disabled={problem() !== ""}>
            &lt;OK&gt;
          </button>
          <button type="button" class="btn btn-dim" onClick={() => props.onClose()}>
            &lt;Cancel&gt;
          </button>
        </div>
      </form>
    </Modal>
  );
}
