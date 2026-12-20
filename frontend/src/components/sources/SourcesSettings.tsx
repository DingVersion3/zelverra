import {
  useCallback,
  useEffect,
  useRef,
  useState,
  type ReactNode,
} from "react";
import { Pause, Play, Plus, RefreshCw, Rss } from "lucide-react";
import { toast } from "sonner";
import { Events } from "@wailsio/runtime";

import {
  SourceService,
  type CheckingPausedEvent,
  type Source,
  type SourceType,
} from "../../../bindings/github.com/DingVersion3/zelverra/internal/services";
import {
  SourcesChecked,
  SourcesHealth,
  SourcesPaused,
} from "../../../bindings/events";
import { layerOrder, typeIndex } from "@/lib/sources";
import { useSourcesRefresh } from "@/lib/sources-refresh";
import { EmptyState } from "@/components/EmptyState";
import { ErrorState } from "@/components/ErrorState";
import { LoadingSkeleton } from "@/components/LoadingSkeleton";
import { Button } from "@/components/ui/button";
import { SourceFormDialog } from "@/pages/sources/SourceFormDialog";
import { SourceRow } from "@/pages/sources/SourceRow";

type LoadState =
  | { status: "loading" }
  | { status: "error" }
  | { status: "ready" };

/**
 * The Sources settings content: grouped sources with their health, keys and
 * actions, and the add / edit dialog. Used on the Sources screen and in
 * first-run setup. Pass `header` to wrap it as a full page.
 */
export function SourcesSettings({ header }: { header?: ReactNode }) {
  const [sources, setSources] = useState<Source[]>([]);
  const [types, setTypes] = useState<SourceType[]>([]);
  const [loadState, setLoadState] = useState<LoadState>({ status: "loading" });
  const [dialogOpen, setDialogOpen] = useState(false);
  const [editing, setEditing] = useState<Source | null>(null);
  const [checking, setChecking] = useState<Set<number>>(new Set());
  const [paused, setPaused] = useState(false);
  const [pausedSaving, setPausedSaving] = useState(false);
  const pausedEventReceived = useRef(false);
  const { refresh: refreshBanner } = useSourcesRefresh();

  const reloadSources = useCallback(async () => {
    try {
      const result = await SourceService.ListSources();
      setSources(result ?? []);
    } catch {
      toast.error("Couldn't load sources.");
    }
  }, []);

  const load = useCallback(async () => {
    setLoadState({ status: "loading" });
    try {
      const [sourceList, typeList, checkingPaused] = await Promise.all([
        SourceService.ListSources(),
        SourceService.SourceTypes(),
        SourceService.GetCheckingPaused(),
      ]);
      setSources(sourceList ?? []);
      setTypes(typeList ?? []);
      if (!pausedEventReceived.current) setPaused(checkingPaused ?? false);
      setLoadState({ status: "ready" });
    } catch {
      setLoadState({ status: "error" });
    }
  }, []);

  useEffect(() => {
    void load();
  }, [load]);

  // Keep the list fresh as checks finish or health changes.
  useEffect(() => {
    const offChecked = Events.On(SourcesChecked, (event) => {
      setChecking((prev) => {
        if (!prev.has(event.data.sourceId)) return prev;
        const next = new Set(prev);
        next.delete(event.data.sourceId);
        return next;
      });
      void reloadSources();
    });
    const offHealth = Events.On(SourcesHealth, () => {
      void reloadSources();
    });
    return () => {
      offChecked();
      offHealth();
    };
  }, [reloadSources]);

  // Follow pause changes from the tray menu or after "Remove all my data".
  useEffect(() => {
    const offPaused = Events.On(SourcesPaused, (event) => {
      const data = event.data as CheckingPausedEvent | undefined;
      if (typeof data?.paused !== "boolean") return;
      pausedEventReceived.current = true;
      setPaused(data.paused);
    });
    return () => offPaused();
  }, []);

  const openAdd = () => {
    setEditing(null);
    setDialogOpen(true);
  };

  const openEdit = (source: Source) => {
    setEditing(source);
    setDialogOpen(true);
  };

  const handleSaved = () => {
    void reloadSources();
    refreshBanner();
  };

  const handleToggle = async (source: Source, enabled: boolean) => {
    try {
      await SourceService.SetSourceEnabled(source.id, enabled);
      await reloadSources();
      refreshBanner();
    } catch {
      toast.error("Couldn't update this source.");
    }
  };

  const handleCheck = async (source: Source) => {
    setChecking((prev) => new Set(prev).add(source.id));
    try {
      await SourceService.CheckSource(source.id);
    } catch {
      setChecking((prev) => {
        const next = new Set(prev);
        next.delete(source.id);
        return next;
      });
      toast.error("Couldn't check this source.");
    }
  };

  const handleCheckAll = async () => {
    setChecking((prev) => {
      const next = new Set(prev);
      for (const source of sources) {
        if (source.enabled) next.add(source.id);
      }
      return next;
    });
    try {
      await SourceService.CheckAllSources();
    } catch {
      toast.error("Couldn't start checking sources.");
    }
  };

  const handleTogglePaused = async () => {
    const next = !paused;
    setPausedSaving(true);
    try {
      await SourceService.SetCheckingPaused(next);
    } catch {
      toast.error(next ? "Couldn't pause checking." : "Couldn't resume checking.");
    } finally {
      setPausedSaving(false);
    }
  };

  const handleRemove = async (source: Source) => {
    await SourceService.RemoveSource(source.id);
    await reloadSources();
    refreshBanner();
  };

  const index = typeIndex(types);
  const anyChecking = checking.size > 0;

  const renderGroup = (layer: (typeof layerOrder)[number]) => {
    const grouped = sources.filter((source) => {
      const type = index.get(source.kind);
      return type?.layer === layer.layer;
    });
    if (grouped.length === 0) return null;
    return (
      <section key={layer.layer} className="space-y-2">
        <h2 className="text-sm font-semibold text-foreground">{layer.title}</h2>
        <ul className="space-y-2">
          {grouped.map((source) => (
            <SourceRow
              key={source.id}
              source={source}
              type={index.get(source.kind)}
              checking={checking.has(source.id)}
              onToggle={(enabled) => void handleToggle(source, enabled)}
              onCheck={() => void handleCheck(source)}
              onEdit={() => openEdit(source)}
              onRemove={() => handleRemove(source)}
              onCredentialsChanged={() => {
                void reloadSources();
                refreshBanner();
              }}
            />
          ))}
        </ul>
      </section>
    );
  };

  return (
    <div className={header ? "p-6 md:p-8" : undefined}>
      <div className="mb-6 flex flex-col gap-4 sm:flex-row sm:items-start sm:justify-between">
        {header}
        <div className="ml-auto flex shrink-0 items-center gap-2">
          <Button
            variant="outline"
            onClick={() => void handleTogglePaused()}
            disabled={pausedSaving || loadState.status !== "ready"}
          >
            {paused ? (
              <Play aria-hidden="true" />
            ) : (
              <Pause aria-hidden="true" />
            )}
            {paused ? "Resume checking" : "Pause checking"}
          </Button>
          <Button
            variant="outline"
            onClick={() => void handleCheckAll()}
            disabled={anyChecking}
          >
            <RefreshCw
              className={anyChecking ? "animate-spin" : undefined}
              aria-hidden="true"
            />
            Check all now
          </Button>
          <Button onClick={openAdd}>
            <Plus aria-hidden="true" />
            Add source
          </Button>
        </div>
      </div>

      {loadState.status === "ready" && paused ? (
        <div
          role="status"
          className="mb-6 flex items-start gap-3 rounded-lg border border-border bg-muted/50 px-4 py-3 text-sm text-foreground"
        >
          <Pause
            className="mt-0.5 size-4 shrink-0 text-muted-foreground"
            aria-hidden="true"
          />
          <p>
            Checking is paused. Sources aren't checked on their schedule; Check
            all now still works.
          </p>
        </div>
      ) : null}

      {loadState.status === "loading" ? (
        <LoadingSkeleton lines={5} />
      ) : loadState.status === "error" ? (
        <ErrorState
          title="Couldn't load sources"
          message="Something went wrong reading your sources. Try again."
          onRetry={() => void load()}
        />
      ) : sources.length === 0 ? (
        <EmptyState
          icon={Rss}
          title="No sources yet. Add a company's job board to start finding postings."
          action={
            <Button onClick={openAdd}>
              <Plus aria-hidden="true" />
              Add source
            </Button>
          }
        />
      ) : (
        <div className="space-y-6">{layerOrder.map(renderGroup)}</div>
      )}

      <SourceFormDialog
        open={dialogOpen}
        onOpenChange={setDialogOpen}
        editing={editing}
        types={types}
        sources={sources}
        onSaved={handleSaved}
      />
    </div>
  );
}
