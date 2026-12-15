import { useId, type Ref } from "react";
import { Loader2 } from "lucide-react";

import type { CompanySwitches } from "../../../bindings/github.com/DingVersion3/zelverra/internal/services";
import { Label } from "@/components/ui/label";
import { Switch } from "@/components/ui/switch";

export type SwitchKey = "big" | "nonprofit" | "small";

interface CompanySizeSwitchesProps {
  switches: CompanySwitches;
  /** How many companies Zelverra's built-in big-company list holds. */
  bigListSize: number;
  /** How many employers Zelverra's built-in large-nonprofit list holds. */
  nonprofitListSize: number;
  /** True while any company change is saving. */
  busy: boolean;
  /** The switch whose change is saving, if any. */
  saving: SwitchKey | null;
  /** The backend error from the last switch change. */
  error: string | null;
  onChange: (key: SwitchKey, on: boolean) => void;
  bigRef?: Ref<HTMLButtonElement>;
  nonprofitRef?: Ref<HTMLButtonElement>;
  smallRef?: Ref<HTMLButtonElement>;
}

interface SwitchRowProps {
  label: string;
  description: string;
  checked: boolean;
  disabled: boolean;
  saving: boolean;
  onCheckedChange: (on: boolean) => void;
  switchRef?: Ref<HTMLButtonElement>;
}

function SwitchRow({
  label,
  description,
  checked,
  disabled,
  saving,
  onCheckedChange,
  switchRef,
}: SwitchRowProps) {
  const id = useId();
  return (
    <div className="flex items-center gap-4 px-4 py-3">
      <div className="min-w-0 flex-1">
        <Label htmlFor={id}>{label}</Label>
        <p id={`${id}-description`} className="mt-1 text-sm text-muted-foreground">
          {description}
        </p>
      </div>
      {saving ? (
        <Loader2
          className="size-4 animate-spin text-muted-foreground"
          aria-label="Saving"
        />
      ) : null}
      <Switch
        ref={switchRef}
        id={id}
        aria-describedby={`${id}-description`}
        checked={checked}
        disabled={disabled}
        onCheckedChange={onCheckedChange}
      />
    </div>
  );
}

/**
 * The three company-size switches. Tier 1 companies pass whatever these say,
 * and blocked companies never show; the note under the heading says so.
 */
export function CompanySizeSwitches({
  switches,
  bigListSize,
  nonprofitListSize,
  busy,
  saving,
  error,
  onChange,
  bigRef,
  nonprofitRef,
  smallRef,
}: CompanySizeSwitchesProps) {
  const headingId = useId();

  return (
    <section aria-labelledby={headingId} className="space-y-4">
      <div>
        <h2 id={headingId} className="text-base font-semibold text-foreground">
          Company size
        </h2>
        <p className="mt-1 text-sm text-muted-foreground">
          Choose which sizes of company to show. Tier 1 companies always show,
          whatever these say, and blocked companies never do.
        </p>
      </div>

      <div className="divide-y divide-border rounded-lg border border-border">
        <SwitchRow
          label="Big companies"
          description={`Zelverra's list of ${bigListSize.toLocaleString()} large US employers.`}
          checked={switches.bigCompaniesOn}
          disabled={busy}
          saving={saving === "big"}
          onCheckedChange={(on) => onChange("big", on)}
          switchRef={bigRef}
        />
        <SwitchRow
          label="Large nonprofits"
          description={`Zelverra's list of ${nonprofitListSize.toLocaleString()} large US nonprofit employers.`}
          checked={switches.nonprofitsOn}
          disabled={busy}
          saving={saving === "nonprofit"}
          onCheckedChange={(on) => onChange("nonprofit", on)}
          switchRef={nonprofitRef}
        />
        <SwitchRow
          label="Mid-size and small companies"
          description="Every company that isn't on the big list."
          checked={switches.midsizeSmallOn}
          disabled={busy}
          saving={saving === "small"}
          onCheckedChange={(on) => onChange("small", on)}
          switchRef={smallRef}
        />
      </div>

      {error ? (
        <p role="alert" className="text-sm text-destructive-text">
          {error}
        </p>
      ) : null}
    </section>
  );
}
