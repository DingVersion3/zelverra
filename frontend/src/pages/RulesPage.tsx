import { useCallback, useEffect, useState } from "react";

import {
  RuleKind,
  RulesService,
  type RuleSettings,
  type RulesView,
  type SeniorityLevel,
  type WorkMode,
} from "../../bindings/github.com/DingVersion3/zelverra/internal/services";
import { ErrorState } from "@/components/ErrorState";
import { LoadingSkeleton } from "@/components/LoadingSkeleton";
import { PageHeader } from "@/components/PageHeader";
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
} from "@/lib/rules";

type LoadState = "loading" | "error" | "ready";

/** Which settings control is saving, or whose save failed. */
type SettingsField = "levels" | "modes" | "years";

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
 * The Rules screen (/settings/rules): the user's title words, seniority,
 * where they can work, keywords, skills and saved answers, with a summary of
 * what the rules show and hide. Every change returns a fresh RulesView from
 * the backend, and the screen renders from it.
 */
export function RulesPage() {
  const [view, setView] = useState<RulesView | null>(null);
  const [loadState, setLoadState] = useState<LoadState>("loading");
  const [settingsSaving, setSettingsSaving] = useState<SettingsField | null>(null);
  const [settingsError, setSettingsError] = useState<{
    field: SettingsField;
    message: string;
  } | null>(null);
  // The backend stores "every box ticked" the same as "none ticked" and
  // returns an empty list. Remember when the user ticked them all so the
  // boxes stay ticked rather than clearing under them.
  const [allLevels, setAllLevels] = useState(false);
  const [allModes, setAllModes] = useState(false);

  const load = useCallback(async () => {
    setLoadState("loading");
    try {
      setView(await RulesService.GetRules());
      setLoadState("ready");
    } catch {
      setLoadState("error");
    }
  }, []);

  useEffect(() => {
    void load();
  }, [load]);

  const savedLevels = view?.settings.levels ?? [];
  const savedModes = view?.settings.workModes ?? [];
  const shownLevels: SeniorityLevel[] =
    allLevels && savedLevels.length === 0 ? SENIORITY_LEVELS : savedLevels;
  const shownModes: WorkMode[] =
    allModes && savedModes.length === 0 ? WORK_MODE_OPTIONS : savedModes;

  const saveSettings = async (
    field: SettingsField,
    patch: Partial<RuleSettings>,
  ) => {
    if (!view || settingsSaving) return;
    const next: RuleSettings = {
      levels: shownLevels,
      maxYearsRequired: view.settings.maxYearsRequired,
      workModes: shownModes,
      ...patch,
    };
    setSettingsSaving(field);
    setSettingsError(null);
    try {
      const result = await RulesService.SetRuleSettings(next);
      setView(result);
      setAllLevels(
        (next.levels ?? []).length === SENIORITY_LEVELS.length &&
          (result.settings.levels ?? []).length === 0,
      );
      setAllModes(
        (next.workModes ?? []).length === WORK_MODE_OPTIONS.length &&
          (result.settings.workModes ?? []).length === 0,
      );
    } catch (err) {
      setSettingsError({ field, message: ruleError(err) });
    } finally {
      setSettingsSaving(null);
    }
  };

  const toggle = <T extends string>(list: readonly T[], value: T, on: boolean) =>
    on ? [...list.filter((item) => item !== value), value] : list.filter((item) => item !== value);

  const errorFor = (field: SettingsField) =>
    settingsError?.field === field ? settingsError.message : null;

  const header = (
    <PageHeader
      title="Rules"
      description="Choose which postings you see. Every change checks your postings again."
    />
  );

  if (loadState === "loading" || (loadState === "ready" && !view)) {
    return (
      <div className="p-6 md:p-8">
        {header}
        <LoadingSkeleton lines={8} />
      </div>
    );
  }

  if (loadState === "error" || !view) {
    return (
      <div className="p-6 md:p-8">
        {header}
        <ErrorState
          title="Couldn't load your rules"
          message="Something went wrong reading your rules. Try again."
          onRetry={() => void load()}
        />
      </div>
    );
  }

  const { summary } = view;
  const hasTitleIncludes = rulesOfKind(view, RuleKind.RuleTitleInclude).length > 0;
  const hasKeywordIncludes =
    rulesOfKind(view, RuleKind.RuleKeywordInclude).length > 0;
  const anySaving = settingsSaving !== null;

  return (
    <div className="max-w-5xl p-6 md:p-8">
      {header}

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
              onChanged={setView}
            />
            <RuleList
              kind={RuleKind.RuleTitleExclude}
              title="Must not include"
              inputLabel="Add a word the title must not include"
              placeholder="For example, manager"
              emptyText="No words here, so no title is hidden for its words."
              showHides
              view={view}
              onChanged={setView}
            />
          </div>
        </RuleSection>

        <RuleSection
          title="Seniority"
          description="Read from each posting's title."
        >
          <div className="space-y-6">
            <CheckboxGroup
              legend="Levels to show"
              note="Ticking none or all shows every level. A title that names no level always passes."
              options={LEVEL_OPTIONS}
              checked={shownLevels}
              busy={anySaving}
              error={errorFor("levels")}
              onToggle={(level, on) =>
                void saveSettings("levels", { levels: toggle(shownLevels, level, on) })
              }
            />
            <YearsField
              value={view.settings.maxYearsRequired}
              busy={anySaving}
              error={errorFor("years")}
              onSave={(years) => void saveSettings("years", { maxYearsRequired: years })}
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
              busy={anySaving}
              error={errorFor("modes")}
              onToggle={(mode, on) =>
                void saveSettings("modes", { workModes: toggle(shownModes, mode, on) })
              }
            />
            <div className="grid gap-6 lg:grid-cols-2">
              <RuleList
                kind={RuleKind.RuleLocation}
                title="Places you can work onsite or hybrid"
                inputLabel="Add a place you can work onsite or hybrid"
                placeholder="For example, Berlin"
                emptyText="No places yet, so onsite and hybrid jobs pass anywhere."
                view={view}
                onChanged={setView}
              />
              <RuleList
                kind={RuleKind.RuleRemoteLocation}
                title="Where remote jobs may be based"
                inputLabel="Add a place remote jobs may be based"
                placeholder="For example, Europe"
                emptyText="No places yet, so remote jobs pass from anywhere."
                view={view}
                onChanged={setView}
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
              onChanged={setView}
            />
            <RuleList
              kind={RuleKind.RuleKeywordExclude}
              title="Must not mention"
              inputLabel="Add a keyword a posting must not mention"
              placeholder="For example, unpaid"
              emptyText="No keywords here, so no posting is hidden for its words."
              showHides
              view={view}
              onChanged={setView}
            />
          </div>
        </RuleSection>

        <RuleSection
          title="Skills"
          description="The skills you're applying with. They're saved now and compared with each posting's stack once AI reads postings."
        >
          <div className="lg:w-1/2 lg:pr-3">
            <RuleList
              kind={RuleKind.RuleSkill}
              title="Your skills"
              inputLabel="Add a skill"
              placeholder="For example, Go"
              emptyText="No skills yet. Add the ones you're applying with."
              view={view}
              onChanged={setView}
            />
          </div>
        </RuleSection>

        <RuleSection
          title="Saved answers"
          description="Rules saved from your answers in the review queue. You can remove them here."
        >
          <SavedAnswers view={view} onChanged={setView} />
        </RuleSection>
      </div>
    </div>
  );
}
