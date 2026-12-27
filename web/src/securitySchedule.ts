import { formatYMDHM, timezoneBadgeLabel } from "./timezone";

export type ScanMode = "off" | "daily" | "weekly" | "custom";

export const SCAN_DAYS = ["Sunday", "Monday", "Tuesday", "Wednesday", "Thursday", "Friday", "Saturday"] as const;

/** Recognizes the schedules the form can display as a time and weekday. */
export function readScanSchedule(value: string) {
  const fields = value.trim().split(/\s+/);
  if (fields[0] === "off" && fields.length === 1) {
    return { mode: "off" as const, zone: "", time: "02:00", day: 1 };
  }
  const prefix = /^(?:CRON_)?TZ=(.+)$/.exec(fields[0] ?? "");
  const zone = prefix?.[1] ?? "UTC";
  if (prefix) fields.shift();
  const [min = "", hour = "", dom, month, dow = ""] = fields;
  if (fields.length === 5 && dom === "*" && month === "*" &&
      /^\d{1,2}$/.test(min) && Number(min) < 60 && /^\d{1,2}$/.test(hour) && Number(hour) < 24) {
    const time = `${hour.padStart(2, "0")}:${min.padStart(2, "0")}`;
    if (dow === "*") return { mode: "daily" as const, zone, time, day: 1 };
    const day = /^[0-6]$/.test(dow) ? Number(dow) : SCAN_DAYS.findIndex((d) => d.slice(0, 3).toUpperCase() === dow.toUpperCase());
    if (day >= 0) return { mode: "weekly" as const, zone, time, day };
  }
  return { mode: "custom" as const, zone, time: "02:00", day: 1 };
}

/** Serializes the friendly controls to the server's five-field schedule. */
export function scanCron(zone: string, time: string, day?: number): string {
  const [hour, min] = time.split(":").map(Number);
  return `CRON_TZ=${zone} ${min} ${hour} * * ${day ?? "*"}`;
}

export function describeScanSchedule(value: string): string {
  const { mode, zone, time, day } = readScanSchedule(value);
  switch (mode) {
    case "off": return "Off";
    case "daily": return `Daily at ${time} (${zone})`;
    case "weekly": return `${SCAN_DAYS[day]} at ${time} (${zone})`;
    case "custom": return value;
  }
}

/** Next runs use the same display timezone as timestamps elsewhere in the app. */
export function formatNextScan(value: string): string {
  return `${formatYMDHM(value)} · ${timezoneBadgeLabel(new Date(value))}`;
}
