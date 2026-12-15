import { Loader2, Pencil, RotateCcw } from "lucide-react";

import {
  SourceHealth,
  type Source,
  type SourceType,
} from "../../../bindings/github.com/DingVersion3/zelverra/internal/services";
import { healthDisplay, relativeTime } from "@/lib/sources";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Switch } from "@/components/ui/switch";
import { ConfirmDialog } from "@/components/ConfirmDialog";
import { CredentialsSection } from "./CredentialsSection";

interface SourceRowProps {
  source: Source;
  type: SourceType | undefined;
  checking: boolean;
  onToggle: (enabled: boolean) => void;
  onCheck: () => void;
  onEdit: () => void;
  onRemove: () => void;
  onCredentialsChanged: () => void;
}

function PostingsLabel({ source }: { source: Source }) {
  if (source.health !== SourceHealth.SourceHealthOK) {
    return <span className="text-muted-foreground">—</span>;
  }
  const count = source.lastFetched;
  return (
    <span>
      {count}{" "}
      <span className="text-muted-foreground">
        {count === 1 ? "posting" : "postings"}
      </span>
    </span>
  );
}

/**
 * One source row: name, type, health badge, last-checked time, postings
 * returned, the on/off switch and the Check now / Edit / Remove actions.
 * Credential fields render inline when the source needs a key.
 */
export function SourceRow({
  source,
  type,
  checking,
  onToggle,
  onCheck,
  onEdit,
  onRemove,
  onCredentialsChanged,
}: SourceRowProps) {
  const health = healthDisplay(source.health);
  const checkedAgo = relativeTime(source.lastCheckedAt);

  return (
    <li className="rounded-lg border border-border">
      <div className="flex flex-col gap-3 p-4 sm:flex-row sm:items-center">
        <div className="min-w-0 flex-1">
          <div className="flex flex-wrap items-center gap-2">
            <span className="truncate text-sm font-medium text-foreground">
              {source.name}
            </span>
            <Badge variant="muted">{type?.label ?? source.kind}</Badge>
            <Badge variant={health.variant}>{health.label}</Badge>
          </div>
          <dl className="mt-1.5 flex flex-wrap gap-x-4 gap-y-1 text-xs text-muted-foreground">
            <div className="flex items-center gap-1">
              <dt>Checked</dt>
              <dd>{checkedAgo ?? "never"}</dd>
            </div>
            <div className="flex items-center gap-1">
              <dt>Returned</dt>
              <dd>
                <PostingsLabel source={source} />
              </dd>
            </div>
          </dl>
        </div>

        <div className="flex shrink-0 items-center gap-1">
          <Switch
            checked={source.enabled}
            onCheckedChange={onToggle}
            aria-label={`${source.enabled ? "Disable" : "Enable"} ${source.name}`}
          />
          <Button
            variant="ghost"
            size="sm"
            onClick={onCheck}
            disabled={checking}
            className="text-muted-foreground hover:text-foreground"
          >
            {checking ? (
              <Loader2 className="animate-spin" aria-hidden="true" />
            ) : (
              <RotateCcw aria-hidden="true" />
            )}
            Check now
          </Button>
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
            title={`Remove ${source.name}?`}
            description={`Postings ${source.name} already found are kept.`}
            confirmLabel="Remove source"
            onConfirm={onRemove}
          />
        </div>
      </div>

      {source.health === SourceHealth.SourceHealthFailing && source.lastError ? (
        <p className="border-t border-border px-4 py-2.5 text-sm text-destructive">
          {source.lastError}
        </p>
      ) : null}

      {source.needsCredentials && type ? (
        <div className="border-t border-border px-4 py-3">
          <CredentialsSection
            source={source}
            fields={type.credentialFields ?? []}
            signupUrl={type.signupUrl}
            onChanged={onCredentialsChanged}
          />
        </div>
      ) : null}
    </li>
  );
}
