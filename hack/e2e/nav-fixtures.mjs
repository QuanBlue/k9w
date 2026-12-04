// The fixtures of fixtures-nav.yaml, with one Job of the CronJob and one that is not its own.
import { fileURLToPath } from "node:url";
import { kubectl } from "./lib.mjs";

export const NAV = "k9w-e2e-nav";
export const NAV_SECRET = "e2e-nav-secret-Tq8Wm";

export function applyNavFixtures() {
  kubectl("apply", "-f", fileURLToPath(new URL("./fixtures-nav.yaml", import.meta.url)));
  kubectl("-n", NAV, "delete", "job", "nav-run", "nav-other", "--ignore-not-found", "--wait=true");
  kubectl("-n", NAV, "create", "job", "nav-run", "--from=cronjob/nav-cron");
  kubectl("-n", NAV, "create", "job", "nav-other", "--image=busybox:1.36", "--", "true");
  kubectl("-n", NAV, "rollout", "status", "deploy/nav-web", "--timeout=180s");
}
