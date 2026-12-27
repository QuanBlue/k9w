import { createMemo, createSignal, Show, type JSX } from "solid-js";
import { Select } from "../components/Select";
import { defaultScanTimezone, readScanSchedule, scanCron, SCAN_DAYS, type ScanMode } from "../securitySchedule";
import { timezoneOptions } from "../timezone";

const MODES = [
  { value: "off", label: "Off" },
  { value: "daily", label: "Daily" },
  { value: "weekly", label: "Weekly" },
  { value: "custom", label: "Custom cron" },
];

const DAYS = SCAN_DAYS.map((label, day) => ({ label, value: String(day) }));

export function SecurityScheduleField(props: {
  id: string;
  value: string;
  disabled: boolean;
  describedBy?: string;
  onChange: (value: string) => void;
  onFocus: () => void;
  onDone: () => void;
}): JSX.Element {
  const schedule = createMemo(() => readScanSchedule(props.value));
  // A simple cron expression can still be edited as text when Custom cron was selected.
  const [customValue, setCustomValue] = createSignal<string>();
  const mode = () => customValue() === props.value ? "custom" : schedule().mode;
  const zone = () => schedule().zone || defaultScanTimezone();
  const zones = createMemo(() => timezoneOptions(zone()).filter((o) => o.value !== ""));
  const friendly = () => mode() === "daily" || mode() === "weekly";

  function selectMode(next: ScanMode) {
    if (next === "custom") {
      editCron(schedule().mode === "off" ? scanCron(zone(), schedule().time) : props.value);
      return;
    }
    setCustomValue(undefined);
    props.onChange(next === "off" ? "off" : scanCron(zone(), schedule().time, next === "weekly" ? schedule().day : undefined));
  }

  function editCron(value: string) {
    setCustomValue(value);
    props.onChange(value);
  }

  function updateTime(value: string) {
    props.onChange(scanCron(zone(), value, mode() === "weekly" ? schedule().day : undefined));
  }

  const onKeyDown = (e: KeyboardEvent) => {
    if (e.key === "Escape") {
      e.preventDefault();
      props.onDone();
    }
  };

  return (
    <span class="set-scan-schedule">
      <Select
        id={props.id}
        options={MODES}
        value={mode()}
        disabled={props.disabled}
        aria-describedby={props.describedBy}
        onFocus={props.onFocus}
        onKeyDown={onKeyDown}
        onChange={(v) => selectMode(v as ScanMode)}
      />
      <Show when={friendly()}>
        <span class="set-scan-time">
          <Show when={mode() === "weekly"}>
            <Select
              aria-label="Day of the week"
              options={DAYS}
              value={String(schedule().day)}
              disabled={props.disabled}
              onFocus={props.onFocus}
              onKeyDown={onKeyDown}
              onChange={(v) => props.onChange(scanCron(zone(), schedule().time, Number(v)))}
            />
          </Show>
          <input
            class="set-input"
            type="time"
            aria-label="Scan time"
            value={schedule().time}
            disabled={props.disabled}
            onFocus={props.onFocus}
            onKeyDown={onKeyDown}
            onChange={(e) => {
              if (e.currentTarget.value) updateTime(e.currentTarget.value);
              else e.currentTarget.value = schedule().time;
            }}
          />
        </span>
        <Select
          aria-label="Scan timezone"
          options={zones()}
          value={zone()}
          disabled={props.disabled}
          onFocus={props.onFocus}
          onKeyDown={onKeyDown}
          onChange={(v) => props.onChange(scanCron(v, schedule().time, mode() === "weekly" ? schedule().day : undefined))}
        />
      </Show>
      <Show when={mode() === "custom"}>
        <input
          class="set-input"
          type="text"
          aria-label="Cron expression"
          aria-describedby={props.describedBy}
          value={props.value}
          disabled={props.disabled}
          spellcheck={false}
          autocomplete="off"
          onFocus={props.onFocus}
          onKeyDown={onKeyDown}
          onInput={(e) => editCron(e.currentTarget.value)}
        />
        <span class="set-meta">Cron timezone {schedule().zone || "UTC"}</span>
      </Show>
    </span>
  );
}
