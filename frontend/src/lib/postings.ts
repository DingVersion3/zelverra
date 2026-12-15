import {
  CompanyTier,
  PostingSort,
  PostingStatus,
  WorkMode,
  VersionKind,
  type PostingQuery,
} from "../../bindings/github.com/DingVersion3/zelverra/internal/services";

/** How many postings the list shows per page. */
export const PAGE_SIZE = 100;

/** Every status in pipeline order, for filter menus. */
export const POSTING_STATUSES: PostingStatus[] = [
  PostingStatus.StatusFound,
  PostingStatus.StatusFilteredOut,
  PostingStatus.StatusNeedsYourCall,
  PostingStatus.StatusShortlisted,
  PostingStatus.StatusReady,
  PostingStatus.StatusApplied,
  PostingStatus.StatusInterviewing,
  PostingStatus.StatusRejected,
  PostingStatus.StatusOffer,
  PostingStatus.StatusNoResponse,
];

/** Every work mode, for filter menus. */
export const WORK_MODES: WorkMode[] = [
  WorkMode.WorkModeRemote,
  WorkMode.WorkModeHybrid,
  WorkMode.WorkModeOnsite,
];

/** Every company tier, for filter menus. */
export const TIERS: CompanyTier[] = [
  CompanyTier.TierOne,
  CompanyTier.TierBig,
  CompanyTier.TierMidsizeSmall,
  CompanyTier.TierBlocked,
];

const STATUS_LABELS: Partial<Record<PostingStatus, string>> = {
  [PostingStatus.StatusFound]: "Found",
  [PostingStatus.StatusFilteredOut]: "Filtered out",
  [PostingStatus.StatusNeedsYourCall]: "Needs your call",
  [PostingStatus.StatusShortlisted]: "Shortlisted",
  [PostingStatus.StatusReady]: "Ready",
  [PostingStatus.StatusApplied]: "Applied",
  [PostingStatus.StatusInterviewing]: "Interviewing",
  [PostingStatus.StatusRejected]: "Rejected",
  [PostingStatus.StatusOffer]: "Offer",
  [PostingStatus.StatusNoResponse]: "No response",
};

const WORK_MODE_LABELS: Partial<Record<WorkMode, string>> = {
  [WorkMode.WorkModeRemote]: "Remote",
  [WorkMode.WorkModeHybrid]: "Hybrid",
  [WorkMode.WorkModeOnsite]: "Onsite",
};

const TIER_LABELS: Partial<Record<CompanyTier, string>> = {
  [CompanyTier.TierOne]: "Tier 1",
  [CompanyTier.TierBig]: "Big",
  [CompanyTier.TierMidsizeSmall]: "Mid-size and small",
  [CompanyTier.TierBlocked]: "Blocked",
};

const VERSION_KIND_LABELS: Partial<Record<VersionKind, string>> = {
  [VersionKind.VersionFirstSeen]: "First seen",
  [VersionKind.VersionEdited]: "Edited",
  [VersionKind.VersionClosed]: "Closed",
  [VersionKind.VersionReopened]: "Reopened",
};

/** The human label for a status. */
export function statusLabel(status: PostingStatus): string {
  return STATUS_LABELS[status] ?? status;
}

/** The human label for a work mode. */
export function workModeLabel(mode: WorkMode): string {
  return WORK_MODE_LABELS[mode] ?? mode;
}

/** The human label for a company tier. */
export function tierLabel(tier: CompanyTier): string {
  return TIER_LABELS[tier] ?? tier;
}

/** The human label for a version kind. */
export function versionKindLabel(kind: VersionKind): string {
  return VERSION_KIND_LABELS[kind] ?? kind;
}

/**
 * Soft-tint classes for a status chip, from the Look and feel status colours.
 * Text uses readable shades so the word stays visible and meets WCAG AA in
 * both themes; red text on a red tint uses the --destructive-text token.
 */
const STATUS_CHIP_CLASSES: Partial<Record<PostingStatus, string>> = {
  [PostingStatus.StatusFound]: "bg-zinc-500/10 text-zinc-600 dark:text-zinc-300",
  [PostingStatus.StatusFilteredOut]:
    "bg-zinc-500/10 text-zinc-600 dark:text-zinc-400",
  [PostingStatus.StatusNeedsYourCall]:
    "bg-amber-500/10 text-amber-700 dark:text-amber-300",
  [PostingStatus.StatusShortlisted]:
    "bg-indigo-500/10 text-indigo-700 dark:text-indigo-300",
  [PostingStatus.StatusReady]:
    "bg-indigo-500/10 text-indigo-700 dark:text-indigo-300",
  [PostingStatus.StatusApplied]:
    "bg-blue-500/10 text-blue-700 dark:text-blue-300",
  [PostingStatus.StatusInterviewing]:
    "bg-violet-500/10 text-violet-700 dark:text-violet-300",
  [PostingStatus.StatusRejected]: "bg-destructive/10 text-destructive-text",
  [PostingStatus.StatusOffer]:
    "bg-emerald-500/10 text-emerald-700 dark:text-emerald-400",
  [PostingStatus.StatusNoResponse]:
    "bg-zinc-500/10 text-zinc-600 dark:text-zinc-400",
};

/** Tailwind classes that tint a status chip. */
export function statusChipClass(status: PostingStatus): string {
  return (
    STATUS_CHIP_CLASSES[status] ??
    STATUS_CHIP_CLASSES[PostingStatus.StatusFound] ??
    "bg-zinc-500/10 text-zinc-600 dark:text-zinc-300"
  );
}

/** The list screen's full query state, kept in the URL so the detail back link restores it. */
export interface ListState {
  statuses: PostingStatus[];
  workModes: WorkMode[];
  tiers: CompanyTier[];
  search: string;
  sort: PostingSort;
  descending: boolean;
  includeClosed: boolean;
  /** 1-based page number. */
  page: number;
}

export const DEFAULT_LIST_STATE: ListState = {
  statuses: [],
  workModes: [],
  tiers: [],
  search: "",
  sort: PostingSort.SortByFound,
  descending: true,
  includeClosed: false,
  page: 1,
};

const SORT_VALUES = new Set<string>([
  PostingSort.SortByFound,
  PostingSort.SortByPosted,
  PostingSort.SortByTitle,
  PostingSort.SortByCompany,
  PostingSort.SortByStatus,
]);

function parseList(value: string | null, known: Set<string>): string[] {
  if (!value) return [];
  return value
    .split(",")
    .map((part) => part.trim())
    .filter((part) => part !== "" && known.has(part));
}

/** Read the list state out of the current URL search params. */
export function listStateFromParams(params: URLSearchParams): ListState {
  const statuses = parseList(
    params.get("status"),
    new Set(POSTING_STATUSES.map(String)),
  ) as PostingStatus[];
  const workModes = parseList(
    params.get("mode"),
    new Set(WORK_MODES.map(String)),
  ) as WorkMode[];
  const tiers = parseList(
    params.get("tier"),
    new Set(TIERS.map(String)),
  ) as CompanyTier[];
  const sortParam = params.get("sort");
  const sort = SORT_VALUES.has(sortParam ?? "")
    ? (sortParam as PostingSort)
    : PostingSort.SortByFound;
  const page = Math.max(1, Number.parseInt(params.get("page") ?? "1", 10) || 1);
  return {
    statuses,
    workModes,
    tiers,
    search: params.get("q") ?? "",
    sort,
    descending: params.get("desc") !== "0",
    includeClosed: params.get("closed") === "1",
    page,
  };
}

/** Serialize the list state into URL search params, omitting defaults. */
export function paramsFromListState(state: ListState): URLSearchParams {
  const params = new URLSearchParams();
  if (state.statuses.length > 0) params.set("status", state.statuses.join(","));
  if (state.workModes.length > 0) params.set("mode", state.workModes.join(","));
  if (state.tiers.length > 0) params.set("tier", state.tiers.join(","));
  if (state.search) params.set("q", state.search);
  if (state.sort !== PostingSort.SortByFound) params.set("sort", state.sort);
  if (!state.descending) params.set("desc", "0");
  if (state.includeClosed) params.set("closed", "1");
  if (state.page > 1) params.set("page", String(state.page));
  return params;
}

/** Build the PostingQuery the backend expects from a ListState. */
export function toQuery(state: ListState): PostingQuery {
  return {
    statuses: state.statuses.length > 0 ? state.statuses : null,
    workModes: state.workModes.length > 0 ? state.workModes : null,
    tiers: state.tiers.length > 0 ? state.tiers : null,
    search: state.search,
    sort: state.sort,
    descending: state.descending,
    includeClosed: state.includeClosed,
    limit: PAGE_SIZE,
    offset: (state.page - 1) * PAGE_SIZE,
  };
}

/** Format an RFC 3339 timestamp as a short absolute date and time. */
export function formatDate(rfc3339: string): string {
  if (!rfc3339) return "";
  const date = new Date(rfc3339);
  if (Number.isNaN(date.getTime())) return "";
  return date.toLocaleString(undefined, {
    year: "numeric",
    month: "short",
    day: "numeric",
    hour: "numeric",
    minute: "2-digit",
  });
}

/** Join locations and labelled work modes into one readable line. */
export function locationLine(
  locations: string[] | null,
  workModes: WorkMode[] | null,
): string {
  const parts = [
    ...(locations ?? []),
    ...(workModes ?? []).map(workModeLabel),
  ];
  return parts.length > 0 ? parts.join(" · ") : "—";
}

/**
 * Where a filtered-out posting's reason points for fixing it. Company choices
 * (the blocklist, or the big or mid-size switch) live on Companies; every
 * other rule lives on Rules. A blocked posting carries the blocked tier, and
 * the backend words the two switch reasons as "... companies are switched
 * off", so this reads only the tier and that wording; it never re-derives
 * any rules logic.
 */
export function filterReasonTarget(
  tier: CompanyTier,
  reason: string,
): "/settings/rules" | "/settings/companies" {
  if (tier === CompanyTier.TierBlocked) return "/settings/companies";
  if (/companies are switched off$/i.test(reason.trim())) {
    return "/settings/companies";
  }
  return "/settings/rules";
}
