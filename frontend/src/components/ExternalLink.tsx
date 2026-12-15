import { ExternalLink as ExternalLinkIcon } from "lucide-react";
import { Browser } from "@wailsio/runtime";
import { toast } from "sonner";

import { cn } from "@/lib/utils";

interface ExternalLinkProps {
  href: string;
  children: React.ReactNode;
  className?: string;
}

/**
 * Returns the https URL to open for a given href, or null when it must not be
 * opened. Posting URLs come from third-party feeds, so only http(s) links are
 * allowed; `http:` is upgraded to `https:` (the backend already does this when
 * storing, so this is defence in depth). Everything else — `search-ms:`,
 * `smb://`, `mailto:`, `javascript:` and friends — is rejected.
 */
function toHttps(href: string): string | null {
  let url: URL;
  try {
    url = new URL(href);
  } catch {
    return null;
  }
  if (url.protocol === "https:") {
    return url.href;
  }
  if (url.protocol === "http:") {
    url.protocol = "https:";
    return url.href;
  }
  return null;
}

/**
 * A link that opens in the user's default browser, never inside the app
 * window, and is marked with an external-link icon.
 */
export function ExternalLink({ href, children, className }: ExternalLinkProps) {
  const safeHref = toHttps(href);

  if (safeHref === null) {
    // Not an http(s) link: render the text without a link so nothing in the
    // app can open it, and drop the external-link affordance.
    return <span className={className}>{children}</span>;
  }

  const open = () => {
    Browser.OpenURL(safeHref).catch(() => {
      toast.error("Couldn't open this link.");
    });
  };

  return (
    <a
      href={safeHref}
      onClick={(event) => {
        event.preventDefault();
        open();
      }}
      onAuxClick={(event) => {
        // Middle-click fires `auxclick`, not `click`; without this the real
        // href would let the webview navigate to the page itself.
        event.preventDefault();
        open();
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
