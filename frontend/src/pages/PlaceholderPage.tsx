import type { LucideIcon } from "lucide-react";

import { EmptyState } from "@/components/EmptyState";
import { PageHeader } from "@/components/PageHeader";

interface PlaceholderPageProps {
  title: string;
  phase: number;
  icon: LucideIcon;
}

/** A screen that only exists as a shell until its phase lands. */
export function PlaceholderPage({ title, phase, icon }: PlaceholderPageProps) {
  return (
    <div className="p-6 md:p-8">
      <PageHeader title={title} />
      <EmptyState
        icon={icon}
        title={`This screen arrives in phase ${phase}.`}
      />
    </div>
  );
}
