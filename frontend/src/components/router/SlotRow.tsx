import type { DragEvent } from "react";
import { Link } from "react-router";
import {
  ArrowDown,
  ArrowUp,
  GripVertical,
  HardDrive,
  Loader2,
  Pencil,
  RotateCcw,
} from "lucide-react";

import {
  CheckState,
  SlotAdapter,
  type Slot,
} from "../../../bindings/github.com/DingVersion3/zelverra/internal/services";
import { adapterLabel, formatScore } from "@/lib/router";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { ConfirmDialog } from "@/components/ConfirmDialog";
import { cn } from "@/lib/utils";
import { SlotStatusBadge } from "./SlotStatusBadge";

interface SlotRowProps {
  slot: Slot;
  rank: number;
  isActive: boolean;
  passMark: number;
  canMoveUp: boolean;
  canMoveDown: boolean;
  dragging: boolean;
  dropTarget: boolean;
  onDragStart: (event: DragEvent<HTMLElement>) => void;
  onDragEnd: () => void;
  onDragOver: (event: DragEvent<HTMLElement>) => void;
  onDrop: () => void;
  onMoveUp: () => void;
  onMoveDown: () => void;
  onCheck: () => void;
  onEdit: () => void;
  onRemove: () => void;
}

/** The slot's result on the check set, with the score against the pass mark. */
function CheckResult({ slot, passMark }: { slot: Slot; passMark: number }) {
  const { check } = slot;
  if (check.state === CheckState.CheckRunning) {
    return (
      <span className="inline-flex items-center gap-1.5 text-muted-foreground">
        <Loader2 className="size-3 animate-spin" aria-hidden="true" />
        Checking…
      </span>
    );
  }
  if (check.state === CheckState.CheckUntested) {
    return <span className="text-muted-foreground">Not checked yet</span>;
  }
  const passed = check.state === CheckState.CheckPassed;
  return (
    <span>
      <span
        className={
          passed
            ? "text-emerald-700 dark:text-emerald-400"
            : "text-destructive-text"
        }
      >
        {passed ? "Passed" : "Failed"} {formatScore(check.score)}
      </span>
      <span className="text-muted-foreground">
        {" "}
        · pass mark {formatScore(passMark)}
      </span>
    </span>
  );
}

/**
 * One slot in the router's ranked list: a drag handle, its rank, the provider
 * name (or adapter when unnamed), model, base URL and Local/Cloud label, its
 * check-set result, the status badge (with countdown) and its last error,
 * plus the move / check / edit / remove actions.
 */
export function SlotRow({
  slot,
  rank,
  isActive,
  passMark,
  canMoveUp,
  canMoveDown,
  dragging,
  dropTarget,
  onDragStart,
  onDragEnd,
  onDragOver,
  onDrop,
  onMoveUp,
  onMoveDown,
  onCheck,
  onEdit,
  onRemove,
}: SlotRowProps) {
  const running = slot.check.state === CheckState.CheckRunning;
  const openai = slot.adapter === SlotAdapter.SlotAdapterOpenAI;
  // The managed local model slot keeps the adapter label as before; any
  // other slot shows its named provider when the backend recognizes one.
  const providerLabel = slot.managed
    ? adapterLabel(slot.adapter)
    : slot.provider?.trim()
      ? slot.provider
      : adapterLabel(slot.adapter);

  return (
    <li
      className={cn(
        "rounded-lg border border-border transition-colors",
        dropTarget && "border-primary ring-1 ring-primary",
        dragging && "opacity-50",
      )}
      onDragOver={onDragOver}
      onDrop={onDrop}
    >
      <div className="flex items-start gap-3 p-4">
        <div className="flex shrink-0 items-center gap-1 pt-0.5 text-muted-foreground">
          <span
            draggable
            onDragStart={onDragStart}
            onDragEnd={onDragEnd}
            className="cursor-grab rounded p-0.5 hover:text-foreground active:cursor-grabbing"
            aria-hidden="true"
          >
            <GripVertical className="size-4" />
          </span>
          <span className="w-5 text-center text-sm font-medium">{rank}</span>
        </div>

        <div className="min-w-0 flex-1 space-y-1.5">
          <div className="flex flex-wrap items-center gap-2">
            <span className="truncate text-sm font-medium text-foreground">
              {slot.model}
            </span>
            {slot.managed ? <Badge variant="secondary">Local model</Badge> : null}
            <Badge variant="outline">{providerLabel}</Badge>
            <Badge variant="muted">{slot.local ? "Local" : "Cloud"}</Badge>
            {isActive ? <Badge>In use</Badge> : null}
            <SlotStatusBadge
              status={slot.status}
              cooldownUntil={slot.cooldownUntil}
            />
          </div>

          {openai && slot.baseUrl ? (
            <p className="break-all text-xs text-muted-foreground">
              {slot.baseUrl}
            </p>
          ) : null}

          <p className="text-xs">
            <CheckResult slot={slot} passMark={passMark} />
          </p>

          {slot.lastError ? (
            <p className="text-sm text-destructive">{slot.lastError}</p>
          ) : null}
        </div>
      </div>

      <div className="flex flex-wrap items-center gap-1 border-t border-border px-3 py-2">
        <Button
          variant="ghost"
          size="sm"
          onClick={onMoveUp}
          disabled={!canMoveUp}
          className="text-muted-foreground hover:text-foreground"
        >
          <ArrowUp aria-hidden="true" />
          Move up
        </Button>
        <Button
          variant="ghost"
          size="sm"
          onClick={onMoveDown}
          disabled={!canMoveDown}
          className="text-muted-foreground hover:text-foreground"
        >
          <ArrowDown aria-hidden="true" />
          Move down
        </Button>
        <div className="ml-auto flex flex-wrap items-center gap-1">
          <Button
            variant="ghost"
            size="sm"
            onClick={onCheck}
            disabled={running}
            className="text-muted-foreground hover:text-foreground"
          >
            {running ? (
              <Loader2 className="animate-spin" aria-hidden="true" />
            ) : (
              <RotateCcw aria-hidden="true" />
            )}
            Check again
          </Button>
          {slot.managed ? (
            <Button
              variant="ghost"
              size="sm"
              asChild
              className="text-muted-foreground hover:text-foreground"
            >
              <Link to="/settings/local-model">
                <HardDrive aria-hidden="true" />
                Manage on Local model screen
              </Link>
            </Button>
          ) : (
            <>
              <Button
                variant="ghost"
                size="sm"
                onClick={onEdit}
                className="text-muted-foreground hover:text-foreground"
              >
                <Pencil aria-hidden="true" />
                Edit
              </Button>
              <ConfirmDialog
                triggerLabel="Remove"
                title={`Remove ${slot.model}?`}
                description={`${slot.model} will be removed and its saved key forgotten.`}
                confirmLabel="Remove provider"
                onConfirm={onRemove}
              />
            </>
          )}
        </div>
      </div>
    </li>
  );
}
