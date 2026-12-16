import { useEffect, useState } from "react";

import { SlotStatus } from "../../../bindings/github.com/DingVersion3/zelverra/internal/services";
import { formatCountdown, statusChipClass, statusLabel } from "@/lib/router";
import { cn } from "@/lib/utils";

interface SlotStatusBadgeProps {
  status: SlotStatus;
  /** When a cooling-down slot is tried again (RFC 3339); empty otherwise. */
  cooldownUntil?: string;
  className?: string;
}

/**
 * A slot's status as a soft tint with the word always visible, so colour is
 * never the only signal. Cooling down appends a live countdown to
 * `cooldownUntil`. Reused on this screen and (later) Home.
 */
export function SlotStatusBadge({
  status,
  cooldownUntil,
  className,
}: SlotStatusBadgeProps) {
  const [now, setNow] = useState(() => Date.now());
  const cooling = status === SlotStatus.SlotCoolingDown;

  useEffect(() => {
    if (!cooling) return;
    const timer = window.setInterval(() => setNow(Date.now()), 1000);
    return () => window.clearInterval(timer);
  }, [cooling]);

  const countdown =
    cooling && cooldownUntil ? formatCountdown(cooldownUntil, now) : null;

  return (
    <span
      className={cn(
        "inline-flex w-fit items-center whitespace-nowrap rounded-md px-2 py-0.5 text-xs font-medium",
        statusChipClass(status),
        className,
      )}
    >
      {statusLabel(status)}
      {countdown ? ` · ${countdown}` : null}
    </span>
  );
}
