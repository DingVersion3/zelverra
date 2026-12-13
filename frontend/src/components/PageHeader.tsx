import { cn } from "@/lib/utils";

interface PageHeaderProps {
  title: string;
  description?: string;
  className?: string;
}

/** A screen title at the 20–24 px page-title scale, with an optional subtitle. */
export function PageHeader({ title, description, className }: PageHeaderProps) {
  return (
    <header className={cn("mb-6", className)}>
      <h1 className="text-xl font-semibold leading-tight tracking-tight text-foreground md:text-2xl">
        {title}
      </h1>
      {description ? (
        <p className="mt-1 text-sm text-muted-foreground">{description}</p>
      ) : null}
    </header>
  );
}
