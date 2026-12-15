// Standalone modal wrapper around ClusterAlertsPanel:
//   - Opened from Admin > Alerts overview (`Enter` on a cluster row), and
//   - Opened from Admin > Clusters (`n` key shortcut) when the tabbed cluster
//     edit modal is not hosting ClusterAlertsPanel directly.

import { createSignal, type JSX } from "solid-js";
import { Modal, useDiscardGuard } from "../../components/Dialogs";
import { ClusterAlertsPanel, type ClusterAlertsPanelHandle, type ClusterAlertsPanelProps } from "./ClusterAlertsPanel";

export interface ClusterAlertsDialogProps {
  cluster: { id: string; displayName?: string; label?: string; primary?: boolean };
  onCancel: () => void;
  onChanged?: () => void;
  onFlash?: (msg: string, level?: "info" | "ok" | "warn" | "err") => void;
}

export function ClusterAlertsDialog(props: ClusterAlertsDialogProps): JSX.Element {
  const [dirty, setDirty] = createSignal(false);
  const [displayName, setDisplayName] = createSignal(props.cluster.displayName ?? "");
  const guard = useDiscardGuard(dirty, () => props.onCancel());

  const titleLabel = () => {
    const dn = displayName() || props.cluster.displayName;
    return dn && dn !== props.cluster.id ? `Alerts · ${dn} (${props.cluster.id})` : `Alerts · ${props.cluster.id}`;
  };

  return (
    <>
      <Modal title={titleLabel()} noFoot class="dialog-alerts" onCancel={guard.request}>
        <ClusterAlertsPanel
          cluster={props.cluster}
          onChanged={props.onChanged}
          onFlash={props.onFlash}
          onDirtyChange={setDirty}
          onDisplayName={setDisplayName}
        />
      </Modal>
      {guard.dialog()}
    </>
  );
}

export { ClusterAlertsPanel, type ClusterAlertsPanelHandle, type ClusterAlertsPanelProps };
export default ClusterAlertsDialog;
