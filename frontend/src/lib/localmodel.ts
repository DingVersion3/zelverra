import {
  LocalTier,
  OllamaSource,
} from "../../bindings/github.com/DingVersion3/zelverra/internal/services";

/** A byte count in binary units, such as "16 GB" or "1.6 GB". */
export function formatBytes(bytes: number): string {
  if (!Number.isFinite(bytes) || bytes <= 0) return "0 B";
  const units = ["B", "KB", "MB", "GB", "TB"];
  let value = bytes;
  let unit = 0;
  while (value >= 1024 && unit < units.length - 1) {
    value /= 1024;
    unit += 1;
  }
  const digits = unit === 0 ? 0 : value >= 100 ? 0 : 1;
  return `${value.toLocaleString(undefined, {
    maximumFractionDigits: digits,
    minimumFractionDigits: 0,
  })} ${units[unit]}`;
}

/** Download progress from 0 to 100, clamped for display. */
export function progressPercent(doneBytes: number, totalBytes: number): number {
  if (
    !Number.isFinite(doneBytes) ||
    !Number.isFinite(totalBytes) ||
    totalBytes <= 0
  ) {
    return 0;
  }
  return Math.min(100, Math.max(0, Math.round((doneBytes / totalBytes) * 100)));
}

const TIER_LABELS: Partial<Record<LocalTier, string>> = {
  [LocalTier.LocalTierBelowMinimum]: "Below the minimum",
  [LocalTier.LocalTierSmall]: "Small",
  [LocalTier.LocalTierStandard]: "Standard",
};

/** The human label for a hardware tier. */
export function tierLabel(tier: LocalTier): string {
  return TIER_LABELS[tier] ?? tier;
}

/** A one-line description of what the tier means. */
export function tierDescription(tier: LocalTier): string {
  switch (tier) {
    case LocalTier.LocalTierBelowMinimum:
      return "This computer doesn't meet the minimum for local models.";
    case LocalTier.LocalTierSmall:
      return "This computer can run a small model on its processor.";
    case LocalTier.LocalTierStandard:
      return "This computer can run the standard model.";
    default:
      return "";
  }
}

const OLLAMA_SOURCE_LABELS: Partial<Record<OllamaSource, string>> = {
  [OllamaSource.OllamaSourceNone]: "None yet",
  [OllamaSource.OllamaSourceExisting]: "Your own Ollama",
  [OllamaSource.OllamaSourcePrivate]: "Zelverra's private copy",
};

/** The human label for where Ollama comes from. */
export function ollamaSourceLabel(source: OllamaSource): string {
  return OLLAMA_SOURCE_LABELS[source] ?? source;
}

const GPU_KIND_LABELS: Record<string, string> = {
  nvidia: "NVIDIA",
  amd: "AMD",
  apple: "Apple",
  intel: "Intel",
  other: "Other",
};

/** A readable GPU kind, such as "NVIDIA". */
export function gpuKindLabel(kind: string): string {
  const key = kind.toLowerCase();
  return GPU_KIND_LABELS[key] ?? (kind || "GPU");
}
