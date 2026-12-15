import { useCallback, useEffect, useRef, useState } from "react";
import { Ban, Star } from "lucide-react";
import { toast } from "sonner";

import {
  CompanyList,
  CompanyService,
  type CompaniesView,
  type Company,
} from "../../bindings/github.com/DingVersion3/zelverra/internal/services";
import { cleanError } from "@/lib/errors";
import { ErrorState } from "@/components/ErrorState";
import { LoadingSkeleton } from "@/components/LoadingSkeleton";
import { PageHeader } from "@/components/PageHeader";
import { CompanyListSection } from "@/components/companies/CompanyListSection";
import {
  CompanySizeSwitches,
  type SwitchKey,
} from "@/components/companies/CompanySizeSwitches";
import { CompanySummary } from "@/components/companies/CompanySummary";

type LoadState = "loading" | "error" | "ready";

/** Which change is saving. Only one runs at a time, so responses can't race. */
type Saving = SwitchKey | "add-tier1" | "add-blocked" | "remove";

function companiesOn(view: CompaniesView, list: CompanyList): Company[] {
  return (list === CompanyList.CompanyListBlocked ? view.blocked : view.tier1) ?? [];
}

/**
 * The toast after adding a company. Comparing the lists before and after
 * tells whether it moved from the other list.
 */
function addedMessage(
  before: CompaniesView,
  after: CompaniesView,
  list: CompanyList,
  typed: string,
): string {
  const other =
    list === CompanyList.CompanyListBlocked
      ? CompanyList.CompanyListTier1
      : CompanyList.CompanyListBlocked;
  const beforeIds = new Set(companiesOn(before, list).map((c) => c.id));
  const added = companiesOn(after, list).find((c) => !beforeIds.has(c.id));
  const afterOtherIds = new Set(companiesOn(after, other).map((c) => c.id));
  const left = companiesOn(before, other).find((c) => !afterOtherIds.has(c.id));
  const name = added?.name ?? left?.name ?? typed;

  if (list === CompanyList.CompanyListBlocked) {
    return left
      ? `Moved ${name} from Tier 1 to the blocklist.`
      : `Blocked ${name}. Its postings won't show.`;
  }
  return left
    ? `Moved ${name} from the blocklist to Tier 1.`
    : `Added ${name} to Tier 1.`;
}

/**
 * The Companies screen (/settings/companies): the Tier 1 list, the two
 * company-size switches and the blocklist. Every change returns the whole
 * CompaniesView, and the screen renders straight from it.
 */
export function CompaniesPage() {
  const [view, setView] = useState<CompaniesView | null>(null);
  const [loadState, setLoadState] = useState<LoadState>("loading");
  const [saving, setSaving] = useState<Saving | null>(null);
  const [switchError, setSwitchError] = useState<string | null>(null);

  const tier1InputRef = useRef<HTMLInputElement>(null);
  const blockedInputRef = useRef<HTMLInputElement>(null);
  const bigSwitchRef = useRef<HTMLButtonElement>(null);
  const nonprofitSwitchRef = useRef<HTMLButtonElement>(null);
  const smallSwitchRef = useRef<HTMLButtonElement>(null);
  const switchRefs = {
    big: bigSwitchRef,
    nonprofit: nonprofitSwitchRef,
    small: smallSwitchRef,
  } as const;
  // Where focus goes once a save finishes, if the control that had it was
  // disabled or removed.
  const focusAfterSave = useRef<{ target: HTMLElement | null; always: boolean } | null>(
    null,
  );

  const load = useCallback(async () => {
    setLoadState("loading");
    try {
      setView(await CompanyService.GetCompanies());
      setLoadState("ready");
    } catch {
      setLoadState("error");
    }
  }, []);

  useEffect(() => {
    void load();
  }, [load]);

  // Restore focus after a save. This runs after the confirm dialog has
  // finished returning focus to its (now removed) trigger.
  useEffect(() => {
    if (saving !== null || !focusAfterSave.current) return;
    const { target, always } = focusAfterSave.current;
    focusAfterSave.current = null;
    const timer = window.setTimeout(() => {
      const lost =
        !document.activeElement || document.activeElement === document.body;
      if (target?.isConnected && (always || lost)) target.focus();
    }, 0);
    return () => window.clearTimeout(timer);
  }, [saving]);

  const run = async (
    key: Saving,
    call: () => Promise<CompaniesView>,
  ): Promise<CompaniesView> => {
    setSaving(key);
    try {
      const next = await call();
      setView(next);
      return next;
    } finally {
      setSaving(null);
    }
  };

  const handleSwitch = async (key: SwitchKey, on: boolean) => {
    if (!view || saving) return;
    setSwitchError(null);
    focusAfterSave.current = {
      target: switchRefs[key].current,
      always: false,
    };
    try {
      await run(key, () =>
        CompanyService.SetCompanySwitches({
          bigCompaniesOn: key === "big" ? on : view.switches.bigCompaniesOn,
          nonprofitsOn: key === "nonprofit" ? on : view.switches.nonprofitsOn,
          midsizeSmallOn: key === "small" ? on : view.switches.midsizeSmallOn,
        }),
      );
    } catch (err) {
      setSwitchError(cleanError(err));
    }
  };

  // Rejects with the backend error so the add field can show it inline.
  const handleAdd = async (list: CompanyList, name: string) => {
    if (!view || saving) return;
    const before = view;
    const after = await run(
      list === CompanyList.CompanyListBlocked ? "add-blocked" : "add-tier1",
      () => CompanyService.AddCompany({ name, list }),
    );
    toast.success(addedMessage(before, after, list, name));
  };

  // Rejects with a cleaned message so the confirm dialog shows it inline.
  const handleRemove = async (company: Company) => {
    if (saving) return;
    const blocked = company.list === CompanyList.CompanyListBlocked;
    focusAfterSave.current = {
      target: blocked ? blockedInputRef.current : tier1InputRef.current,
      always: true,
    };
    try {
      await run("remove", () => CompanyService.RemoveCompany(company.id));
    } catch (err) {
      focusAfterSave.current = null;
      throw new Error(cleanError(err));
    }
    toast.success(
      blocked
        ? `Removed ${company.name} from the blocklist.`
        : `Removed ${company.name} from Tier 1.`,
    );
  };

  const busy = saving !== null;

  return (
    <div className="p-6 md:p-8">
      <PageHeader
        title="Companies"
        description="Choose whose postings you see: the employers you want most, which sizes of company, and any you'd rather skip."
      />

      {loadState === "loading" || (loadState === "ready" && !view) ? (
        <LoadingSkeleton lines={6} className="max-w-3xl" />
      ) : loadState === "error" || !view ? (
        <ErrorState
          title="Couldn't load your companies"
          message="Something went wrong reading your company lists. Try again."
          onRetry={() => void load()}
        />
      ) : (
        <div className="max-w-3xl space-y-8">
          <CompanySummary summary={view.summary} />

          <CompanyListSection
            title="Tier 1"
            description="The employers you most want to work for. Their postings always show, whatever the size switches say."
            companies={view.tier1 ?? []}
            emptyIcon={Star}
            emptyText="No Tier 1 companies yet: add the employers you most want to work for."
            addLabel="Add a Tier 1 company"
            addPlaceholder="Start typing a company name"
            addButtonLabel="Add"
            removeTitle={(company) => `Remove ${company.name} from Tier 1?`}
            removeDescription={(company) =>
              `${company.name}'s postings will follow the company size switches again.`
            }
            busy={busy}
            adding={saving === "add-tier1"}
            onAdd={(name) => handleAdd(CompanyList.CompanyListTier1, name)}
            onRemove={handleRemove}
            inputRef={tier1InputRef}
          />

          <CompanySizeSwitches
            switches={view.switches}
            bigListSize={view.bigListSize}
            nonprofitListSize={view.nonprofitListSize}
            busy={busy}
            saving={
              saving === "big" || saving === "nonprofit" || saving === "small"
                ? saving
                : null
            }
            error={switchError}
            onChange={(key, on) => void handleSwitch(key, on)}
            bigRef={bigSwitchRef}
            nonprofitRef={nonprofitSwitchRef}
            smallRef={smallSwitchRef}
          />

          <CompanyListSection
            title="Blocklist"
            description="Companies you never want to hear from. Their postings never show."
            companies={view.blocked ?? []}
            emptyIcon={Ban}
            emptyText="No blocked companies: postings from every company can show."
            addLabel="Block a company"
            addPlaceholder="Start typing a company name"
            addButtonLabel="Block"
            removeTitle={(company) => `Remove ${company.name} from the blocklist?`}
            removeDescription={(company) =>
              `${company.name}'s postings can show again, following the company size switches.`
            }
            busy={busy}
            adding={saving === "add-blocked"}
            onAdd={(name) => handleAdd(CompanyList.CompanyListBlocked, name)}
            onRemove={handleRemove}
            inputRef={blockedInputRef}
          />
        </div>
      )}
    </div>
  );
}
