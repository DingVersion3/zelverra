import { ExternalLink as ExternalLinkIcon } from "lucide-react";
import { Browser } from "@wailsio/runtime";

import { cn } from "@/lib/utils";

interface ExternalLinkProps {
  href: string;
  children: React.ReactNode;
  className?: string;
}

/**
 * A link that opens in the user's default browser, never inside the app
 * window, and is marked with an external-link icon.
 */
export function ExternalLink({ href, children, className }: ExternalLinkProps) {
  return (
    <a
      href={href}
      onClick={(event) => {
        event.preventDefault();
        void Browser.OpenURL(href);
      }}
      className={cn(
        "inline-flex items-center gap-1 text-primary underline-offset-4 hover:underline focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring focus-visible:ring-offset-2 focus-visible:ring-offset-background",
        className,
      )}
    >
      {children}
      <ExternalLinkIcon className="size-3.5" aria-hidden="true" />
    </a>
  );
}
