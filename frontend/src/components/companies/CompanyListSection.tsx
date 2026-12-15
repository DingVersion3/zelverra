import { useId, type Ref } from "react";
import type { LucideIcon } from "lucide-react";

import type { Company } from "../../../bindings/github.com/DingVersion3/zelverra/internal/services";
import { ConfirmDialog } from "@/components/ConfirmDialog";
import { EmptyState } from "@/components/EmptyState";
import { CompanyAddField } from "./CompanyAddField";

interface CompanyListSectionProps {
  title: string;
  description: string;
  companies: Company[];
  /** One icon and one sentence for when the list is empty. */
  emptyIcon: LucideIcon;
  emptyText: string;
  /** Label, placeholder and button text for the add field. */
  addLabel: string;
  addPlaceholder: string;
  addButtonLabel: string;
  /** Confirm dialog wording for removing one company. */
  removeTitle: (company: Company) => string;
  removeDescription: (company: Company) => string;
  /** True while any company change is saving. */
  busy: boolean;
  /** True while this list's add is saving. */
  adding: boolean;
  onAdd: (name: string) => Promise<void>;
  onRemove: (company: Company) => Promise<void>;
  inputRef?: Ref<HTMLInputElement>;
}

/**
 * One of the user's company lists (Tier 1 or the blocklist): a heading, an
 * add field with suggestions, and the companies on it, each removable
 * through the shared confirm dialog.
 */
export function CompanyListSection({
  title,
  description,
  companies,
  emptyIcon,
  emptyText,
  addLabel,
  addPlaceholder,
  addButtonLabel,
  removeTitle,
  removeDescription,
  busy,
  adding,
  onAdd,
  onRemove,
  inputRef,
}: CompanyListSectionProps) {
  const headingId = useId();

  return (
    <section aria-labelledby={headingId} className="space-y-4">
      <div>
        <h2 id={headingId} className="text-base font-semibold text-foreground">
          {title}
        </h2>
        <p className="mt-1 text-sm text-muted-foreground">{description}</p>
      </div>

      <CompanyAddField
        label={addLabel}
        placeholder={addPlaceholder}
        submitLabel={addButtonLabel}
        busy={busy}
        adding={adding}
        onAdd={onAdd}
        inputRef={inputRef}
      />

      {companies.length === 0 ? (
        <EmptyState icon={emptyIcon} title={emptyText} className="py-8" />
      ) : (
        <ul
          aria-label={title}
          className="divide-y divide-border rounded-lg border border-border"
        >
          {companies.map((company) => (
            <li
              key={company.id}
              className="flex items-center justify-between gap-3 py-1.5 pr-2 pl-4"
            >
              <span className="min-w-0 truncate text-sm text-foreground">
                {company.name}
              </span>
              <ConfirmDialog
                triggerLabel="Remove"
                triggerAriaLabel={`Remove ${company.name}`}
                title={removeTitle(company)}
                description={removeDescription(company)}
                confirmLabel="Remove"
                busy={busy}
                onConfirm={() => onRemove(company)}
              />
            </li>
          ))}
        </ul>
      )}
    </section>
  );
}
