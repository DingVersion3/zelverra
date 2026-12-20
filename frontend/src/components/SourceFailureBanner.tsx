import { useEffect, useRef, useState } from "react";
import { useLocation, useNavigate } from "react-router";
import { TriangleAlert } from "lucide-react";
import { toast } from "sonner";
import { Events } from "@wailsio/runtime";

import {
  SourceService,
  type SourceFailure,
} from "../../bindings/github.com/DingVersion3/zelverra/internal/services";
import { SourcesChecked, SourcesHealth } from "../../bindings/events";
import { useSourcesRefresh } from "@/lib/sources-refresh";
import { Alert, AlertDescription, AlertTitle } from "@/components/ui/alert";

/**
 * The shared source failure banner, shown at the top of every screen. It
 * lists each failing source with its error and links to the Sources screen,
 * reloading on every `sources:health` event. Hidden when nothing is failing.
 */
export function SourceFailureBanner({
  showSourcesLink = true,
}: {
  /** Whether to offer the link to the Sources screen. */
  showSourcesLink?: boolean;
}) {
  const [failures, setFailures] = useState<SourceFailure[]>([]);
  const navigate = useNavigate();
  const location = useLocation();
  const { version } = useSourcesRefresh();
  const erroredRef = useRef(false);

  useEffect(() => {
    let cancelled = false;

    const load = () => {
      SourceService.FailingSources()
        .then((result) => {
          if (cancelled) return;
          setFailures(result ?? []);
          erroredRef.current = false;
        })
        .catch(() => {
          // The banner must not crash the screen it sits above; keep it
          // hidden, but report the load failure once rather than silently.
          if (cancelled) return;
          setFailures([]);
          if (!erroredRef.current) {
            erroredRef.current = true;
            toast.error("Couldn't load failing sources.");
          }
        });
    };

    load();
    const offHealth = Events.On(SourcesHealth, () => load());
    const offChecked = Events.On(SourcesChecked, () => load());
    return () => {
      cancelled = true;
      offHealth();
      offChecked();
    };
  }, [version]);

  if (failures.length === 0) return null;

  const onSourcesScreen = location.pathname === "/settings/sources";

  return (
    <div className="px-6 pt-4 md:px-8">
      <Alert variant="destructive">
        <TriangleAlert aria-hidden="true" />
        <AlertTitle>
          {failures.length === 1
            ? "A source is failing"
            : `${failures.length} sources are failing`}
        </AlertTitle>
        <AlertDescription>
          <ul className="space-y-1">
            {failures.map((failure) => (
              <li key={failure.sourceId}>
                <span className="font-medium">{failure.name}</span>
                {failure.error ? `: ${failure.error}` : ""}
              </li>
            ))}
          </ul>
          {showSourcesLink && !onSourcesScreen ? (
            <button
              type="button"
              onClick={() => navigate("/settings/sources")}
              className="mt-2 inline-flex items-center gap-1 font-medium text-destructive-text underline underline-offset-4 hover:opacity-80 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring focus-visible:ring-offset-2 focus-visible:ring-offset-background"
            >
              Go to Sources
            </button>
          ) : null}
        </AlertDescription>
      </Alert>
    </div>
  );
}
