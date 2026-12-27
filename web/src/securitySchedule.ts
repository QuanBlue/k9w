import { browserTimezone, currentTimezone, formatYMDHM, isValidTimezone, timezoneBadgeLabel } from "./timezone";

export type ScanMode = "off" | "daily" | "weekly" | "custom";

export const SCAN_DAYS = ["Sunday", "Monday", "Tuesday", "Wednesday", "Thursday", "Friday", "Saturday"] as const;

export function defaultScanTimezone(): string {
  const zone = currentTimezone();
  return (zone && isValidTimezone(zone) ? zone : browserTimezone()) || "UTC";
}

/** Recognizes the schedules the form can display as a time and weekday. */
export function readScanSchedule(value: string, now = new Date()): { mode: ScanMode; zone: string; time: string; day: number } {
  const fields = value.trim().split(/\s+/);
  if (fields[0] === "off" && fields.length === 1) {
    return { mode: "off", zone: defaultScanTimezone(), time: "02:00", day: 1 };
  }
  const prefix = /^(?:CRON_)?TZ=(.+)$/.exec(fields[0] ?? "");
  if (prefix) fields.shift();
  const [min = "", hour = "", dom, month, dow = ""] = fields;
  if (fields.length === 5 && dom === "*" && month === "*" &&
      /^\d{1,2}$/.test(min) && Number(min) < 60 && /^\d{1,2}$/.test(hour) && Number(hour) < 24) {
    const day = /^[0-6]$/.test(dow) ? Number(dow) : SCAN_DAYS.findIndex((d) => d.slice(0, 3).toUpperCase() === dow.toUpperCase());
    if (dow === "*" || day >= 0) {
      const mode = dow === "*" ? "daily" : "weekly";
      const time = `${hour.padStart(2, "0")}:${min.padStart(2, "0")}`;
      if (prefix) return { mode, zone: prefix[1]!, time, day: day < 0 ? 1 : day };

      // Show the next UTC occurrence in the display timezone, using its actual DST offset.
      const next = new Date(now);
      next.setUTCHours(Number(hour), Number(min), 0, 0);
      const daysUntil = day < 0 ? 0 : (day - next.getUTCDay() + 7) % 7;
      next.setUTCDate(next.getUTCDate() + daysUntil);
      if (next <= now) next.setUTCDate(next.getUTCDate() + (day < 0 ? 1 : 7));
      const zone = defaultScanTimezone();
      const [localDate, localTime] = formatYMDHM(next, zone).split(" ");
      return {
        mode, zone, time: localTime!,
        day: day < 0 ? 1 : new Date(`${localDate}T00:00:00Z`).getUTCDay(),
      };
    }
  }
  return { mode: "custom", zone: prefix?.[1] ?? "", time: "02:00", day: 1 };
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
