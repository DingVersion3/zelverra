import { useState } from "react";
import { Copy, ExternalLink as ExternalLinkIcon } from "lucide-react";
import { Clipboard } from "@wailsio/runtime";
import { toast } from "sonner";

import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuTrigger,
} from "@/components/ui/dropdown-menu";
import { cn } from "@/lib/utils";
import { SystemService } from "../../bindings/github.com/DingVersion3/zelverra/internal/services";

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
 * window, and is marked with an external-link icon. Right-click (or the
 * context-menu key) opens the app's own menu: open in browser, or copy the
 * link. The webview's built-in menu would offer "Open Link", which loads
 * the page inside the app with no way back.
 */
export function ExternalLink({ href, children, className }: ExternalLinkProps) {
  const [menuOpen, setMenuOpen] = useState(false);
  const safeHref = toHttps(href);

  if (safeHref === null) {
    // Not an http(s) link: render the text without a link so nothing in the
    // app can open it, and drop the external-link affordance.
    return <span className={className}>{children}</span>;
  }

  const copy = () => {
    Clipboard.SetText(safeHref)
      .then(() => toast.success("Link copied"))
      .catch(() => toast.error("Couldn't copy the link."));
  };

  const open = () => {
    // The backend opens the browser and says if none could be opened.
    SystemService.OpenURL(safeHref).catch(() => {
      toast.error("Couldn't open your browser.", {
        description: "Copy the link and paste it into your browser instead.",
        action: { label: "Copy link", onClick: copy },
      });
    });
  };

  return (
    <span className="relative inline-flex">
      <a
        href={safeHref}
        onClick={(event) => {
          event.preventDefault();
          open();
        }}
        onAuxClick={(event) => {
          // Middle-click fires `auxclick`, not `click`; without this the
          // real href would let the webview navigate to the page itself.
          event.preventDefault();
          if (event.button === 1) {
            open();
          }
        }}
        onContextMenu={(event) => {
          event.preventDefault();
          setMenuOpen(true);
        }}
        className={cn(
          "inline-flex items-center gap-1 text-primary underline-offset-4 hover:underline focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring focus-visible:ring-offset-2 focus-visible:ring-offset-background",
          className,
        )}
      >
        {children}
        <ExternalLinkIcon className="size-3.5" aria-hidden="true" />
      </a>
      <DropdownMenu open={menuOpen} onOpenChange={setMenuOpen}>
        {/* An empty anchor for the menu: the link itself stays a link. */}
        <DropdownMenuTrigger asChild>
          <span
            aria-hidden="true"
            tabIndex={-1}
            className="absolute bottom-0 left-0 size-0"
          />
        </DropdownMenuTrigger>
        <DropdownMenuContent align="start">
          <DropdownMenuItem onSelect={open}>
            <ExternalLinkIcon aria-hidden="true" />
            Open in browser
          </DropdownMenuItem>
          <DropdownMenuItem onSelect={copy}>
            <Copy aria-hidden="true" />
            Copy link
          </DropdownMenuItem>
        </DropdownMenuContent>
      </DropdownMenu>
    </span>
  );
}
