import { useCallback, useEffect, useRef, useState, type DragEvent } from "react";
import { Cpu, Plus } from "lucide-react";
import { toast } from "sonner";
import { Events } from "@wailsio/runtime";

import {
  RouterService,
  SlotStatus,
  type RouterView,
  type Slot,
} from "../../bindings/github.com/DingVersion3/zelverra/internal/services";
import { RouterSlot } from "../../bindings/events";
import { formatScore } from "@/lib/router";
import { EmptyState } from "@/components/EmptyState";
import { ErrorState } from "@/components/ErrorState";
import { LoadingSkeleton } from "@/components/LoadingSkeleton";
import { PageHeader } from "@/components/PageHeader";
import { Button } from "@/components/ui/button";
import { SlotFormDialog } from "@/components/router/SlotFormDialog";
import { SlotRow } from "@/components/router/SlotRow";

type LoadState = "loading" | "error" | "ready";

/** The slot the router would use now, if any. */
function activeSlot(view: RouterView): Slot | null {
  const id = view.activeSlotId;
  if (id === null || id === undefined) return null;
  return (view.slots ?? []).find((slot) => slot.id === id) ?? null;
}

/**
 * The AI providers and router screen (/settings/ai-providers): the ranked
 * list of slots, which one is in use, how many postings are waiting, and the
 * add / edit / reorder / check / remove actions.
 */
export function AiProvidersPage() {
  const [view, setView] = useState<RouterView | null>(null);
  const [loadState, setLoadState] = useState<LoadState>("loading");
  const [dialogOpen, setDialogOpen] = useState(false);
  const [editing, setEditing] = useState<Slot | null>(null);
  const [draggedId, setDraggedId] = useState<number | null>(null);
  const [dragOverId, setDragOverId] = useState<number | null>(null);

  // Mirrors the current slots so the event handler can compare statuses.
  const slotsRef = useRef<Slot[]>([]);
  // Coalesce router refreshes from bursts of router:slot events: at most one
  // fetch in flight, plus one more queued if another event arrives meanwhile.
  const routerRefreshBusy = useRef(false);
  const routerRefreshQueued = useRef(false);

  const reload = useCallback(async () => {
    try {
      setView(await RouterService.GetRouter());
    } catch {
      toast.error("Couldn't refresh providers.");
    }
  }, []);

  const refreshRouter = useCallback(() => {
    const run = async () => {
      routerRefreshBusy.current = true;
      try {
        const next = await RouterService.GetRouter();
        setView(next);
      } catch {
        toast.error("Couldn't refresh providers.");
      } finally {
        routerRefreshBusy.current = false;
        if (routerRefreshQueued.current) {
          routerRefreshQueued.current = false;
          void run();
        }
      }
    };
    if (routerRefreshBusy.current) {
      routerRefreshQueued.current = true;
      return;
    }
    void run();
  }, []);

  const load = useCallback(async () => {
    setLoadState("loading");
    try {
      setView(await RouterService.GetRouter());
      setLoadState("ready");
    } catch {
      setLoadState("error");
    }
  }, []);

  useEffect(() => {
    void load();
  }, [load]);

  useEffect(() => {
    slotsRef.current = view?.slots ?? [];
  }, [view]);

  // Update a slot in place when the backend announces a change, and toast
  // when a slot starts or ends a cooldown.
  useEffect(() => {
    const off = Events.On(RouterSlot, (event) => {
      const slot = event.data?.slot as Slot | undefined;
      if (!slot) return;
      const prev = slotsRef.current.find((item) => item.id === slot.id);
      setView((current) => {
        if (!current) return current;
        const slots = current.slots ?? [];
        const exists = slots.some((item) => item.id === slot.id);
        return {
          ...current,
          slots: exists
            ? slots.map((item) => (item.id === slot.id ? slot : item))
            : [...slots, slot],
        };
      });
      if (prev) {
        const wasCooling = prev.status === SlotStatus.SlotCoolingDown;
        const isCooling = slot.status === SlotStatus.SlotCoolingDown;
        if (!wasCooling && isCooling) {
          toast.info(`${slot.model} is cooling down.`);
        } else if (wasCooling && !isCooling) {
          toast.success(`${slot.model} is ready again.`);
        }
      }
      refreshRouter();
    });
    return off;
  }, [refreshRouter]);

  const slots = view?.slots ?? [];

  const reorder = useCallback(
    async (ids: number[]) => {
      try {
        setView(await RouterService.ReorderSlots(ids));
      } catch {
        toast.error("Couldn't save the new order.");
        await reload();
      }
    },
    [reload],
  );

  const move = (index: number, direction: -1 | 1) => {
    const target = index + direction;
    if (target < 0 || target >= slots.length) return;
    const ids = slots.map((slot) => slot.id);
    [ids[index], ids[target]] = [ids[target], ids[index]];
    void reorder(ids);
  };

  const handleDragStart = (event: DragEvent<HTMLElement>, slot: Slot) => {
    event.dataTransfer.effectAllowed = "move";
    event.dataTransfer.setData("text/plain", String(slot.id));
    setDraggedId(slot.id);
  };

  const handleDragEnd = () => {
    setDraggedId(null);
    setDragOverId(null);
  };

  const handleDrop = (target: Slot) => {
    setDragOverId(null);
    if (draggedId === null || draggedId === target.id) {
      setDraggedId(null);
      return;
    }
    const ids = slots.map((slot) => slot.id);
    const from = ids.indexOf(draggedId);
    if (from < 0) {
      setDraggedId(null);
      return;
    }
    ids.splice(from, 1);
    const to = ids.indexOf(target.id);
    ids.splice(to, 0, draggedId);
    setDraggedId(null);
    void reorder(ids);
  };

  const openAdd = () => {
    setEditing(null);
    setDialogOpen(true);
  };

  const openEdit = (slot: Slot) => {
    if (slot.managed) return;
    setEditing(slot);
    setDialogOpen(true);
  };

  const handleSaved = () => {
    void reload();
  };

  const handleCheck = async (slot: Slot) => {
    try {
      const updated = await RouterService.CheckSlot(slot.id);
      setView((current) =>
        current
          ? {
              ...current,
              slots: (current.slots ?? []).map((item) =>
                item.id === updated.id ? updated : item,
              ),
            }
          : current,
      );
    } catch {
      toast.error("Couldn't check this provider.");
    }
  };

  const handleRemove = async (slot: Slot) => {
    await RouterService.RemoveSlot(slot.id);
    await reload();
  };

  const active = view ? activeSlot(view) : null;
  const waiting = view?.waiting ?? 0;

  return (
    <div className="p-6 md:p-8">
      <div className="mb-6 flex flex-col gap-4 sm:flex-row sm:items-start sm:justify-between">
        <PageHeader
          title="AI providers and router"
          description="The models that read postings, tried in order."
          className="mb-0"
        />
        <div className="flex shrink-0 items-center gap-2">
          <Button onClick={openAdd}>
            <Plus aria-hidden="true" />
            Add provider
          </Button>
        </div>
      </div>

      {loadState === "loading" ? (
        <LoadingSkeleton lines={5} />
      ) : loadState === "error" ? (
        <ErrorState
          title="Couldn't load providers"
          message="Something went wrong reading your AI providers. Try again."
          onRetry={() => void load()}
        />
      ) : slots.length === 0 ? (
        <EmptyState
          icon={Cpu}
          title="No AI providers yet."
          description="A slot is one provider and model. The router tries them in order, top to bottom, until one has passed the check set."
          action={
            <Button onClick={openAdd}>
              <Plus aria-hidden="true" />
              Add provider
            </Button>
          }
        />
      ) : (
        <div className="max-w-3xl space-y-4">
          <div className="flex flex-col gap-1 rounded-lg border border-border p-4 sm:flex-row sm:items-center sm:justify-between">
            <p className="text-sm">
              {active ? (
                <>
                  In use now:{" "}
                  <span className="font-medium text-foreground">
                    {active.model}
                  </span>
                </>
              ) : (
                <span className="text-muted-foreground">
                  No slot can be used right now.
                </span>
              )}
            </p>
            <p className="text-sm text-muted-foreground">
              {waiting} {waiting === 1 ? "posting" : "postings"} waiting
            </p>
          </div>

          {view ? (
            <p className="text-xs text-muted-foreground">
              A provider must score at least {formatScore(view.passMark)} on the{" "}
              {view.checkSetSize}-sample check set before the router uses it.
            </p>
          ) : null}

          <ul className="space-y-2">
            {slots.map((slot, index) => (
              <SlotRow
                key={slot.id}
                slot={slot}
                rank={index + 1}
                isActive={active?.id === slot.id}
                passMark={view?.passMark ?? 0}
                canMoveUp={index > 0}
                canMoveDown={index < slots.length - 1}
                dragging={draggedId === slot.id}
                dropTarget={dragOverId === slot.id}
                onDragStart={(event) => handleDragStart(event, slot)}
                onDragEnd={handleDragEnd}
                onDragOver={(event) => {
                  event.preventDefault();
                  setDragOverId(slot.id);
                }}
                onDrop={() => handleDrop(slot)}
                onMoveUp={() => move(index, -1)}
                onMoveDown={() => move(index, 1)}
                onCheck={() => void handleCheck(slot)}
                onEdit={() => openEdit(slot)}
                onRemove={() => handleRemove(slot)}
              />
            ))}
          </ul>
        </div>
      )}

      <SlotFormDialog
        open={dialogOpen}
        onOpenChange={setDialogOpen}
        editing={editing}
        onSaved={handleSaved}
      />
    </div>
  );
}
