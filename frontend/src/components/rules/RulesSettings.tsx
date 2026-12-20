import { useCallback, useEffect, useRef, useState, type ReactNode } from "react";

import {
  RuleKind,
  RulesService,
  type RuleSettings,
  type RulesView,
  type SeniorityLevel,
  type WorkMode,
} from "../../../bindings/github.com/DingVersion3/zelverra/internal/services";
import { ErrorState } from "@/components/ErrorState";
import { LoadingSkeleton } from "@/components/LoadingSkeleton";
import { CheckboxGroup } from "@/components/rules/CheckboxGroup";
import { RuleList } from "@/components/rules/RuleList";
import { RuleSection } from "@/components/rules/RuleSection";
import { RulesSummary } from "@/components/rules/RulesSummary";
import { SavedAnswers } from "@/components/rules/SavedAnswers";
import { YearsField } from "@/components/rules/YearsField";
import {
  SENIORITY_LEVELS,
  WORK_MODE_OPTIONS,
  levelHint,
  levelLabel,
  postingCount,
  rulesOfKind,
  ruleError,
  workModeName,
  type RulesRequest,
} from "@/lib/rules";

type LoadState = "loading" | "error" | "ready";

/** Which settings control is saving, or whose save failed. */
type SettingsField = "levels" | "modes" | "years";

/** One settings change the user made, waiting in the save queue. */
type SettingsChange =
  | { field: "levels"; value: SeniorityLevel; on: boolean }
  | { field: "modes"; value: WorkMode; on: boolean }
  | { field: "years"; years: number | null };

function toggled<T extends string>(list: readonly T[] | null, value: T, on: boolean): T[] {
  const rest = (list ?? []).filter((item) => item !== value);
  return on ? [...rest, value] : rest;
}

/** The settings with one change made to them. */
function applyChange(settings: RuleSettings, change: SettingsChange): RuleSettings {
  switch (change.field) {
    case "levels":
      return { ...settings, levels: toggled(settings.levels, change.value, change.on) };
    case "modes":
      return {
        ...settings,
        workModes: toggled(settings.workModes, change.value, change.on),
      };
    case "years":
      return { ...settings, maxYearsRequired: change.years };
  }
}

const LEVEL_OPTIONS = SENIORITY_LEVELS.map((level) => ({
  value: level,
  label: levelLabel(level),
  hint: levelHint(level),
}));

const MODE_OPTIONS = WORK_MODE_OPTIONS.map((mode) => ({
  value: mode,
  label: workModeName(mode),
}));

/**
 * The Rules settings content: the user's title words, seniority, where they
 * can work, keywords, skills and saved answers, with a summary of what the
 * rules show and hide. Used on the Rules screen and in first-run setup. Pass
 * `header` to wrap it as a full page.
 */
export function RulesSettings({ header }: { header?: ReactNode }) {
  const [view, setView] = useState<RulesView | null>(null);
  const [loadState, setLoadState] = useState<LoadState>("loading");
  const [settingsError, setSettingsError] = useState<{
    field: SettingsField;
    message: string;
  } | null>(null);

  // Every RulesService call takes the next number; a response replaces the
  // view only if it is newer than the last one shown, so a slow response
  // never puts back an older view.
  const lastSent = useRef(0);
  const lastShown = useRef(0);
  const request: RulesRequest = useCallback(async (send) => {
    const number = ++lastSent.current;
    const result = await send();
    if (number > lastShown.current) {
      lastShown.current = number;
      setView(result);
    }
    return result;
  }, []);

  // Settings changes save one at a time, in order. Each save sends the last
  // saved settings plus its own change, so quick changes never undo each
  // other. Queued changes show at once; a failed one drops out, which puts
  // its control back, and shows its error.
  const savedSettings = useRef<RuleSettings | null>(null);
  const [settingsBase, setSettingsBase] = useState<RuleSettings | null>(null);
  const queue = useRef<SettingsChange[]>([]);
  const [pending, setPending] = useState<SettingsChange[]>([]);
  const draining = useRef(false);

  const acceptSettings = (settings: RuleSettings) => {
    savedSettings.current = settings;
    setSettingsBase(settings);
  };

  const load = useCallback(async () => {
    setLoadState("loading");
    try {
      const result = await request(() => RulesService.GetRules());
      savedSettings.current = result.settings;
      setSettingsBase(result.settings);
      setLoadState("ready");
    } catch {
      setLoadState("error");
    }
  }, [request]);

  useEffect(() => {
    void load();
  }, [load]);

  const drainSettings = async () => {
    if (draining.current) return;
    draining.current = true;
    try {
      while (queue.current.length > 0) {
        const change = queue.current[0];
        const base = savedSettings.current;
        if (base) {
          try {
            const result = await request(() =>
              RulesService.SetRuleSettings(applyChange(base, change)),
            );
            acceptSettings(result.settings);
          } catch (err) {
            setSettingsError({ field: change.field, message: ruleError(err) });
          }
        }
        queue.current = queue.current.slice(1);
        setPending(queue.current);
      }
    } finally {
      draining.current = false;
    }
  };

  const saveSettings = (change: SettingsChange) => {
    setSettingsError(null);
    queue.current = [...queue.current, change];
    setPending(queue.current);
    void drainSettings();
  };

  // What the controls show: the saved settings with every queued change.
  const shown = settingsBase ? pending.reduce(applyChange, settingsBase) : null;
  const shownLevels: SeniorityLevel[] = shown?.levels ?? [];
  const shownModes: WorkMode[] = shown?.workModes ?? [];
  const shownYears = shown?.maxYearsRequired ?? null;
  const savingField = (field: SettingsField) =>
    pending.some((change) => change.field === field);

  const errorFor = (field: SettingsField) =>
    settingsError?.field === field ? settingsError.message : null;

  if (loadState === "loading" || (loadState === "ready" && !view)) {
    const content = <LoadingSkeleton lines={8} />;
    return header ? (
      <div className="p-6 md:p-8">
        {header}
        {content}
      </div>
    ) : (
      content
    );
  }

  if (loadState === "error" || !view) {
    const content = (
      <ErrorState
        title="Couldn't load your rules"
        message="Something went wrong reading your rules. Try again."
        onRetry={() => void load()}
      />
    );
    return header ? (
      <div className="p-6 md:p-8">
        {header}
        {content}
      </div>
    ) : (
      content
    );
  }

  const { summary } = view;
  const hasTitleIncludes = rulesOfKind(view, RuleKind.RuleTitleInclude).length > 0;
  const hasKeywordIncludes =
    rulesOfKind(view, RuleKind.RuleKeywordInclude).length > 0;

  const content = (
    <div className="space-y-8">
        <RulesSummary summary={summary} />

        <RuleSection
          title="Title words"
          description="Checked against each posting's title. Case doesn't matter."
        >
          <div className="grid gap-6 lg:grid-cols-2">
            <RuleList
              kind={RuleKind.RuleTitleInclude}
              title="Must include one of"
              inputLabel="Add a word the title must include"
              placeholder="For example, engineer"
              emptyText="No words here, so every title passes."
              footer={
                hasTitleIncludes
                  ? `${postingCount(summary.noTitleMatch)} hidden because the title has none of these words.`
                  : undefined
              }
              view={view}
              request={request}
            />
            <RuleList
              kind={RuleKind.RuleTitleExclude}
              title="Must not include"
              inputLabel="Add a word the title must not include"
              placeholder="For example, manager"
              emptyText="No words here, so no title is hidden for its words."
              showHides
              view={view}
              request={request}
            />
          </div>
        </RuleSection>

        <RuleSection
          title="Seniority"
          description="Read from each posting's title, or from the posting itself when the title names no level."
        >
          <div className="space-y-6">
            <CheckboxGroup
              legend="Levels to show"
              note="Ticking none or all shows every level. A title that names no level always passes."
              options={LEVEL_OPTIONS}
              checked={shownLevels}
              busy={savingField("levels")}
              error={errorFor("levels")}
              onToggle={(level, on) => saveSettings({ field: "levels", value: level, on })}
            />
            <YearsField
              value={shownYears}
              busy={savingField("years")}
              error={errorFor("years")}
              onSave={(years) => saveSettings({ field: "years", years })}
            />
          </div>
        </RuleSection>

        <RuleSection title="Where">
          <div className="space-y-6">
            <CheckboxGroup
              legend="Work modes"
              note="Ticking none or all shows every work mode."
              options={MODE_OPTIONS}
              checked={shownModes}
              busy={savingField("modes")}
              error={errorFor("modes")}
              onToggle={(mode, on) => saveSettings({ field: "modes", value: mode, on })}
            />
            <div className="grid gap-6 lg:grid-cols-2">
              <RuleList
                kind={RuleKind.RuleLocation}
                title="Places you can work onsite or hybrid"
                inputLabel="Add a place you can work onsite or hybrid"
                placeholder="For example, Berlin"
                emptyText="No places yet, so onsite and hybrid jobs pass anywhere."
                view={view}
                request={request}
              />
              <RuleList
                kind={RuleKind.RuleRemoteLocation}
                title="Where remote jobs may be based"
                inputLabel="Add a place remote jobs may be based"
                placeholder="For example, Europe"
                emptyText="No places yet, so remote jobs pass from anywhere."
                view={view}
                request={request}
              />
            </div>
          </div>
        </RuleSection>

        <RuleSection
          title="Keywords"
          description="Checked against the title and the full text of each posting."
        >
          <div className="grid gap-6 lg:grid-cols-2">
            <RuleList
              kind={RuleKind.RuleKeywordInclude}
              title="Must mention one of"
              inputLabel="Add a keyword a posting must mention"
              placeholder="For example, TypeScript"
              emptyText="No keywords here, so every posting passes."
              footer={
                hasKeywordIncludes
                  ? `${postingCount(summary.noKeywordMatch)} hidden because they mention none of these.`
                  : undefined
              }
              view={view}
              request={request}
            />
            <RuleList
              kind={RuleKind.RuleKeywordExclude}
              title="Must not mention"
              inputLabel="Add a keyword a posting must not mention"
              placeholder="For example, unpaid"
              emptyText="No keywords here, so no posting is hidden for its words."
              showHides
              view={view}
              request={request}
            />
          </div>
        </RuleSection>

        <RuleSection
          title="Skills"
          description="Each posting's detail compares them with the skills it asks for."
        >
          <div className="lg:w-1/2 lg:pr-3">
            <RuleList
              kind={RuleKind.RuleSkill}
              title="Your skills"
              inputLabel="Add a skill"
              placeholder="For example, Go"
              emptyText="No skills yet. Add the ones you're applying with."
              view={view}
              request={request}
            />
          </div>
        </RuleSection>

        <RuleSection
          title="Saved answers"
          description="Rules saved from your answers in the review queue. You can remove them here."
        >
          <SavedAnswers view={view} request={request} />
        </RuleSection>
    </div>
  );

  return header ? (
    <div className="max-w-5xl p-6 md:p-8">
      {header}
      {content}
    </div>
  ) : (
    content
  );
}
