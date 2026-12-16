// Vim keybindings preference for the YAML editor: on by default; stored as "0" when off so
// account sync (prefs.ts) and Reset to defaults restore the default cleanly.

import { prefChanged } from "../prefsBus";

export const VIM_KEY = "k9w.vim";
const LEGACY_VIM_KEY = "k9w:vim";

export function readVim(): boolean {
  try {
    if (typeof localStorage === "undefined") return true;
    const v = localStorage.getItem(VIM_KEY);
    if (v === "0") return false;
    if (v === "1") return true;
    return localStorage.getItem(LEGACY_VIM_KEY) !== "false";
  } catch {
    return true;
  }
}

export function writeVim(on: boolean): void {
  try {
    if (typeof localStorage === "undefined") return;
    if (on) localStorage.removeItem(VIM_KEY);
    else localStorage.setItem(VIM_KEY, "0");
    localStorage.removeItem(LEGACY_VIM_KEY);
    prefChanged();
  } catch {
    // storage disabled: the choice lasts for this view
  }
}
