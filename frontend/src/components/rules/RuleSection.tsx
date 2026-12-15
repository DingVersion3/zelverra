import { useId, type ReactNode } from "react";

import { cn } from "@/lib/utils";

interface RuleSectionProps {
  title: string;
  /** One or two short sentences under the title. */
  description?: ReactNode;
  children: ReactNode;
  className?: string;
}

/** A bordered panel for one group of rules, with a 16 px section title. */
export function RuleSection({
  title,
  description,
  children,
  className,
}: RuleSectionProps) {
  const headingId = useId();
  return (
    <section
      aria-labelledby={headingId}
      className={cn("rounded-lg border border-border p-5", className)}
    >
      <h2 id={headingId} className="text-base font-semibold text-foreground">
        {title}
      </h2>
      {description ? (
        <p className="mt-1 text-sm text-muted-foreground">{description}</p>
      ) : null}
      <div className="mt-4">{children}</div>
    </section>
  );
}
