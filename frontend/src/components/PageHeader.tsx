import type { Ref } from "react";

import { cn } from "@/lib/utils";

interface PageHeaderProps {
  title: string;
  description?: string;
  className?: string;
  /** Lets a screen move keyboard focus to the heading after its content changes. */
  titleRef?: Ref<HTMLHeadingElement>;
}

/** A screen title at the 20–24 px page-title scale, with an optional subtitle. */
export function PageHeader({
  title,
  description,
  className,
  titleRef,
}: PageHeaderProps) {
  return (
    <header className={cn("mb-6", className)}>
      <h1
        ref={titleRef}
        tabIndex={-1}
        className="rounded-sm text-xl font-semibold leading-tight tracking-tight text-foreground focus-visible:outline-none md:text-2xl"
      >
        {title}
      </h1>
      {description ? (
        <p className="mt-1 text-sm text-muted-foreground">{description}</p>
      ) : null}
    </header>
  );
}
