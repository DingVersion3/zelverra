import {
  SourceHealth,
  SourceLayer,
  type SourceType,
} from "../../bindings/github.com/DingVersion3/zelverra/internal/services";

/** Label and badge style for each source health state. */
export interface HealthDisplay {
  label: string;
  variant: "success" | "destructive" | "muted";
}

export function healthDisplay(health: SourceHealth): HealthDisplay {
  switch (health) {
    case SourceHealth.SourceHealthOK:
      return { label: "Working", variant: "success" };
    case SourceHealth.SourceHealthFailing:
      return { label: "Failing", variant: "destructive" };
    case SourceHealth.SourceHealthOff:
      return { label: "Off", variant: "muted" };
    case SourceHealth.SourceHealthNotChecked:
    default:
      return { label: "Not checked yet", variant: "muted" };
  }
}

/** The fixed order and titles of the three source groups. */
export const layerOrder: { layer: SourceLayer; title: string }[] = [
  { layer: SourceLayer.SourceLayerBoard, title: "Company boards" },
  { layer: SourceLayer.SourceLayerAggregator, title: "Aggregators" },
  { layer: SourceLayer.SourceLayerFeed, title: "Feeds" },
];

/** A map from source kind to its type definition, for labels and layers. */
export function typeIndex(
  types: SourceType[] | null,
): Map<string, SourceType> {
  const map = new Map<string, SourceType>();
  for (const type of types ?? []) {
    map.set(type.kind, type);
  }
  return map;
}

/**
 * The backend prefixes validation errors with "invalid source settings:".
 * Show the sentence it wraps, falling back to the full message otherwise.
 */
export function cleanError(error: unknown): string {
  const message = error instanceof Error ? error.message : String(error);
  const prefix = "invalid source settings:";
  const lower = message.toLowerCase();
  if (lower.startsWith(prefix)) {
    return message.slice(prefix.length).trim();
  }
  return message;
}

const RELATIVE = new Intl.RelativeTimeFormat(undefined, { numeric: "auto" });

/** A compact relative time ("2 minutes ago") from an RFC 3339 timestamp. */
export function relativeTime(rfc3339: string): string | null {
  if (!rfc3339) return null;
  const then = new Date(rfc3339);
  if (Number.isNaN(then.getTime())) return null;
  const diffMs = then.getTime() - Date.now();
  const seconds = Math.round(diffMs / 1000);
  const abs = Math.abs(seconds);
  if (abs < 60) return "just now";
  const minutes = Math.round(seconds / 60);
  if (Math.abs(minutes) < 60) return RELATIVE.format(minutes, "minute");
  const hours = Math.round(seconds / 3600);
  if (Math.abs(hours) < 24) return RELATIVE.format(hours, "hour");
  const days = Math.round(seconds / 86400);
  return RELATIVE.format(days, "day");
}
