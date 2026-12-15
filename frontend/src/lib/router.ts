import {
  SlotAdapter,
  SlotStatus,
} from "../../bindings/github.com/DingVersion3/zelverra/internal/services";

/** The human label for a slot adapter. */
export function adapterLabel(adapter: SlotAdapter): string {
  return adapter === SlotAdapter.SlotAdapterAnthropic
    ? "Anthropic"
    : "OpenAI-compatible";
}

const STATUS_LABELS: Partial<Record<SlotStatus, string>> = {
  [SlotStatus.SlotAvailable]: "Available",
  [SlotStatus.SlotCoolingDown]: "Cooling down",
  [SlotStatus.SlotKeyRefused]: "Key refused",
  [SlotStatus.SlotNotChecked]: "Not checked",
};

/** The human label for a slot status. */
export function statusLabel(status: SlotStatus): string {
  return STATUS_LABELS[status] ?? status;
}

const STATUS_CHIP_CLASSES: Partial<Record<SlotStatus, string>> = {
  [SlotStatus.SlotAvailable]:
    "bg-emerald-500/10 text-emerald-700 dark:text-emerald-400",
  [SlotStatus.SlotCoolingDown]:
    "bg-amber-500/10 text-amber-700 dark:text-amber-300",
  [SlotStatus.SlotKeyRefused]: "bg-destructive/10 text-destructive-text",
  [SlotStatus.SlotNotChecked]: "bg-zinc-500/10 text-zinc-600 dark:text-zinc-400",
};

/** Tailwind classes that tint a slot status badge. */
export function statusChipClass(status: SlotStatus): string {
  return (
    STATUS_CHIP_CLASSES[status] ??
    STATUS_CHIP_CLASSES[SlotStatus.SlotNotChecked] ??
    "bg-zinc-500/10 text-zinc-600 dark:text-zinc-400"
  );
}

/** A score (0–1) or pass mark as a whole percentage, "91%" (or "—"). */
export function formatScore(value: number | null): string {
  if (value === null || Number.isNaN(value)) return "—";
  return `${Math.round(value * 100)}%`;
}

/** A compact countdown to an RFC 3339 time, e.g. "4h 12m" or "42s". */
export function formatCountdown(targetIso: string, nowMs: number): string {
  const target = new Date(targetIso).getTime();
  if (Number.isNaN(target)) return "";
  const ms = target - nowMs;
  if (ms <= 0) return "now";
  const totalSeconds = Math.floor(ms / 1000);
  const days = Math.floor(totalSeconds / 86400);
  const hours = Math.floor((totalSeconds % 86400) / 3600);
  const minutes = Math.floor((totalSeconds % 3600) / 60);
  const seconds = totalSeconds % 60;
  if (days > 0) return `${days}d ${hours}h`;
  if (hours > 0) return `${hours}h ${minutes}m`;
  if (minutes > 0) return `${minutes}m ${seconds}s`;
  return `${seconds}s`;
}
