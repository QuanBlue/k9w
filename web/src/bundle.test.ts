/// <reference types="node" />
// What the first load pulls in: everything main.tsx reaches through static imports. Rarely
// used parts must stay behind import() so that they are chunks of their own (`npm run size`
// checks the bytes; this says which import brought a part back).
import { existsSync, readFileSync } from "node:fs";
import { dirname, join, relative, resolve } from "node:path";
import { fileURLToPath } from "node:url";
import { describe, expect, it } from "vitest";

const src = dirname(fileURLToPath(import.meta.url));

/** The relative modules a file imports at load time: no import(), no type-only imports. */
function staticImports(code: string): string[] {
  const out: string[] = [];
  for (const m of code.matchAll(/^(?:import|export)\s+(?!type\s)(?:([\w$*{}\s,]+?)\s+from\s+)?"(\.[^"]+)"/gm)) {
    const names = m[1]?.match(/^\{([\s\S]*)\}$/)?.[1];
    const typesOnly = names !== undefined && names.split(",").every((n) => !n.trim() || n.trim().startsWith("type "));
    if (!typesOnly) out.push(m[2]!);
  }
  return out;
}

function reachable(entry: string): Set<string> {
  const seen = new Set<string>();
  const queue = [join(src, entry)];
  while (queue.length > 0) {
    const file = queue.pop()!;
    const name = relative(src, file).replaceAll("\\", "/");
    if (seen.has(name)) continue;
    seen.add(name);
    for (const spec of staticImports(readFileSync(file, "utf8"))) {
      if (spec.endsWith(".css")) continue;
      const base = resolve(dirname(file), spec);
      const hit = [".ts", ".tsx"].map((ext) => base + ext).find((f) => existsSync(f));
      if (!hit) throw new Error(`${name}: cannot resolve ${spec}`);
      queue.push(hit);
    }
  }
  return seen;
}

describe("the initial bundle", () => {
  const initial = reachable("main.tsx");

  it("follows the static imports of the app", () => {
    expect(initial).toContain("App.tsx");
    expect(initial).toContain("views/TableView.tsx");
    expect(initial).toContain("table/VirtualTable.tsx");
  });

  it.each([
    "views/AdminView.tsx",
    "views/ProfileView.tsx",
    "views/ProfileAiPanel.tsx",
    "views/ActivityPanel.tsx",
    "views/ProfileStatsPanel.tsx",
    "auth/RecoveryCodesDialog.tsx",
    "auth/totp/TotpSetupDialog.tsx",
    "auth/totp/TotpPanel.tsx",
    "auth/passkeys/PasskeysPanel.tsx",
    "auth/sessions/SessionsPanel.tsx",
    "auth/telegram/TelegramPanel.tsx",
    "views/UsersView.tsx",
    "views/AuditView.tsx",
    "views/SettingsView.tsx",
    "views/SettingFields.tsx",
    "views/DebugImagesField.tsx",
    "views/ClustersView.tsx",
    "views/RulesView.tsx",
    "views/StatsView.tsx",
    "stats/charts.tsx",
    "views/PulsesView.tsx",
    "views/TrafficView.tsx",
    "views/TrafficGraph.tsx",
    "views/TrafficEdgeModal.tsx",
    "components/TrafficCallers.tsx",
    "traffic.ts",
    "trafficTrend.ts",
    "trafficLayout.ts",
    "trafficNsLayout.ts",
    "trafficPrefs.ts",
    "trafficImage.ts",
    "views/TrafficNsMenu.tsx",
    "views/TrafficNodePanel.tsx",
    "views/TrafficObjectPane.tsx",
    "trafficNode.ts",
    "views/SecurityView.tsx",
    "views/SecurityDetail.tsx",
    "views/SecurityAcceptDialog.tsx",
    "security.ts",
    "views/HelmHistory.tsx",
    "views/DebugDialog.tsx",
    "debug.ts",
    "imageRef.ts",
    "components/DiagPanel.tsx",
    "components/ThemePicker.tsx",
    "components/ClusterPicker.tsx",
    "components/ChangePasswordDialog.tsx",
    "components/About.tsx",
    "components/Help.tsx",
    "helpCommands.ts",
    "ai/slash.ts",
    "components/AccountDialogs.tsx",
    "components/AccessDialog.tsx",
    "components/ClusterDialog.tsx",
    "components/ClusterEditModal.tsx",
    "components/GroupDialogs.tsx",
    "guide/Guide.tsx",
    "guide/content.ts",
    "guide/en.ts",
    "guide/search.ts",
    "ai/Host.tsx",
    "ai/Conversation.tsx",
    "ai/store.ts",
    "ai/keys/KeysDialog.tsx",
    "ai/admin/AdminAI.tsx",
    "views/backup/BackupSection.tsx",
    "views/backup/api.ts",
    "views/backup/BucketPanel.tsx",
    "views/backup/bucket.ts",
    "editor/cm.ts",
    "term/xterm.ts",
  ])("does not include %s", (file) => {
    expect(existsSync(join(src, file)), `${file} was moved: update this list`).toBe(true);
    expect(initial).not.toContain(file);
  });
});
