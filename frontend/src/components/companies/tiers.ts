import {
  CompanyList,
  CompanyTier,
} from "../../../bindings/github.com/DingVersion3/zelverra/internal/services";

const TIER_LABELS: Partial<Record<CompanyTier, string>> = {
  [CompanyTier.TierOne]: "Tier 1",
  [CompanyTier.TierBig]: "Big company",
  [CompanyTier.TierNonprofit]: "Nonprofit",
  [CompanyTier.TierMidsizeSmall]: "Mid-size or small",
  [CompanyTier.TierBlocked]: "Blocked",
};

/** The human label for the tier the backend gave a company. */
export function tierLabel(tier: CompanyTier): string {
  return TIER_LABELS[tier] ?? "Unknown tier";
}

/** How each list is named in sentences ("on Tier 1", "on the blocklist"). */
export function listName(list: CompanyList): string {
  return list === CompanyList.CompanyListBlocked ? "the blocklist" : "Tier 1";
}

/** "1 posting", "12 postings". */
export function postingsLabel(count: number): string {
  return `${count.toLocaleString()} ${count === 1 ? "posting" : "postings"}`;
}
