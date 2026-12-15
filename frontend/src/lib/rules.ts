import {
  RuleKind,
  SeniorityLevel,
  WorkMode,
  type Rule,
  type RulesView,
} from "../../bindings/github.com/DingVersion3/zelverra/internal/services";
import { cleanError } from "@/lib/errors";

/** Every seniority level, most junior first, for the checkbox row. */
export const SENIORITY_LEVELS: SeniorityLevel[] = [
  SeniorityLevel.LevelIntern,
  SeniorityLevel.LevelEntry,
  SeniorityLevel.LevelMid,
  SeniorityLevel.LevelSenior,
  SeniorityLevel.LevelLead,
  SeniorityLevel.LevelDirector,
];

const LEVEL_LABELS: Partial<Record<SeniorityLevel, string>> = {
  [SeniorityLevel.LevelIntern]: "Intern",
  [SeniorityLevel.LevelEntry]: "Entry",
  [SeniorityLevel.LevelMid]: "Mid",
  [SeniorityLevel.LevelSenior]: "Senior",
  [SeniorityLevel.LevelLead]: "Lead",
  [SeniorityLevel.LevelDirector]: "Director",
};

/** The words a title uses for each level, shown under its checkbox. */
const LEVEL_HINTS: Partial<Record<SeniorityLevel, string>> = {
  [SeniorityLevel.LevelIntern]: "intern",
  [SeniorityLevel.LevelEntry]: "junior, graduate",
  [SeniorityLevel.LevelMid]: "mid-level, II",
  [SeniorityLevel.LevelSenior]: "senior, III",
  [SeniorityLevel.LevelLead]: "lead, staff, principal",
  [SeniorityLevel.LevelDirector]: "director, head of, VP",
};

export function levelLabel(level: SeniorityLevel): string {
  return LEVEL_LABELS[level] ?? level;
}

export function levelHint(level: SeniorityLevel): string | undefined {
  return LEVEL_HINTS[level];
}

/** Every work mode, for the checkbox row. */
export const WORK_MODE_OPTIONS: WorkMode[] = [
  WorkMode.WorkModeRemote,
  WorkMode.WorkModeHybrid,
  WorkMode.WorkModeOnsite,
];

const WORK_MODE_LABELS: Partial<Record<WorkMode, string>> = {
  [WorkMode.WorkModeRemote]: "Remote",
  [WorkMode.WorkModeHybrid]: "Hybrid",
  [WorkMode.WorkModeOnsite]: "Onsite",
};

export function workModeName(mode: WorkMode): string {
  return WORK_MODE_LABELS[mode] ?? mode;
}

/** The rules of one kind, in the order the backend returned them. */
export function rulesOfKind(view: RulesView, kind: RuleKind): Rule[] {
  return (view.rules ?? []).filter((rule) => rule.kind === kind);
}

/** "1 posting" or "3 postings". */
export function postingCount(n: number): string {
  return `${n} ${n === 1 ? "posting" : "postings"}`;
}

/**
 * A backend error ready to show inline: the shared clean-up, then a capital
 * first letter and a full stop, since the backend writes lower-case phrases.
 */
export function ruleError(error: unknown): string {
  const message = cleanError(error).trim();
  if (!message) return "Something went wrong. Try again.";
  const sentence = message.charAt(0).toUpperCase() + message.slice(1);
  return /[.!?]$/.test(sentence) ? sentence : `${sentence}.`;
}

/**
 * Runs one RulesService call for the Rules screen and returns its RulesView.
 * The screen numbers every call and only shows a response newer than the
 * last one it showed, so a slow, older response never replaces a newer view.
 */
export type RulesRequest = (
  send: () => Promise<RulesView>,
) => Promise<RulesView>;
