// The lazy chunk: everything the assistant needs, loaded the first time it is opened. The
// app renders this once; it shows the same conversation as a docked panel or as the whole
// page, and the conversation itself lives in the store, not here.

import type { Accessor, JSX } from "solid-js";
import type { Registry } from "../resources";
import type { Route } from "../router";
import type { WsClient } from "../ws/client";
import { Conversation, type Mode } from "./Conversation";
import { aiStore } from "./store";
import type { ViewContext } from "./wire";
import "./ai.css";

export interface HostProps {
  ws: WsClient;
  mode: Mode;
  context: Accessor<ViewContext | null>;
  reg: Accessor<Registry | null>;
  open: (r: Route) => void;
  onClose: () => void;
  onToggleSize: () => void;
  onFocusView: (dir: 1 | -1) => void;
  onFocusChange: (inside: boolean) => void;
  onKeys?: () => void;
  onAdminAI?: () => void;
  namespaces?: Accessor<string[]>;
  /** The namespace of the page ("" = all). */
  ns?: Accessor<string>;
}

export default function AiHost(props: HostProps): JSX.Element {
  const store = aiStore(props.ws);
  return (
    <aside class="ai-dock" classList={{ "ai-dock-panel": props.mode === "panel", "ai-dock-full": props.mode === "full" }} aria-label="Assistant">
      <Conversation
        store={store}
        mode={props.mode}
        context={props.context}
        reg={props.reg}
        open={props.open}
        onClose={props.onClose}
        onToggleSize={props.onToggleSize}
        onFocusView={props.onFocusView}
        onFocusChange={props.onFocusChange}
        onKeys={props.onKeys}
        onAdminAI={props.onAdminAI}
        namespaces={props.namespaces}
        ns={props.ns}
        listObjects={(gvr, ns, on) => props.ws.subscribe(gvr, ns, on)}
      />
    </aside>
  );
}
