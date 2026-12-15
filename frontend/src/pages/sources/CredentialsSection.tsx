import { useState } from "react";
import { KeyRound, Loader2 } from "lucide-react";

import {
  SourceService,
  type Source,
  type SourceField,
} from "../../../bindings/github.com/DingVersion3/zelverra/internal/services";
import { cleanError } from "@/lib/sources";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { ConfirmDialog } from "@/components/ConfirmDialog";
import { ExternalLink } from "@/components/ExternalLink";

interface CredentialsSectionProps {
  source: Source;
  fields: SourceField[];
  signupUrl: string;
  /** Called after a successful save or clear so the list can refresh. */
  onChanged: () => void;
}

/**
 * The key fields for a source that needs credentials. A saved key is never
 * shown: blank fields leave it unchanged, and only a "Saved" badge confirms
 * one is present.
 */
export function CredentialsSection({
  source,
  fields,
  signupUrl,
  onChanged,
}: CredentialsSectionProps) {
  const [values, setValues] = useState<Record<string, string>>({});
  const [saving, setSaving] = useState(false);
  const [error, setError] = useState<string | null>(null);

  const hasInput = Object.values(values).some((value) => value.trim() !== "");

  const save = async () => {
    setSaving(true);
    setError(null);
    try {
      const submitted: { [key: string]: string } = {};
      for (const field of fields) {
        const value = values[field.key]?.trim() ?? "";
        if (value) submitted[field.key] = value;
      }
      await SourceService.SetSourceCredentials(source.id, submitted);
      // Never keep the key around after saving.
      setValues({});
      onChanged();
    } catch (err) {
      setError(cleanError(err));
    } finally {
      setSaving(false);
    }
  };

  const clear = async () => {
    await SourceService.ClearSourceCredentials(source.id);
    onChanged();
  };

  return (
    <div className="space-y-3 rounded-md border border-border bg-muted/40 p-3">
      <div className="flex items-center gap-2">
        <KeyRound className="size-4 text-muted-foreground" aria-hidden="true" />
        <span className="text-sm font-medium">
          {source.hasCredentials ? "Key" : "Needs a key"}
        </span>
        {source.hasCredentials ? (
          <Badge variant="muted">Saved</Badge>
        ) : null}
        {signupUrl ? (
          <ExternalLink href={signupUrl} className="ml-auto text-sm">
            Get a key
          </ExternalLink>
        ) : null}
      </div>

      {!source.hasCredentials && fields.length > 0 ? (
        <p className="text-xs text-muted-foreground">
          Add a key so this source can be checked.
        </p>
      ) : null}

      <div className="space-y-3">
        {fields.map((field) => (
          <div key={field.key} className="space-y-1.5">
            <Label htmlFor={`credential-${source.id}-${field.key}`}>
              {field.label}
            </Label>
            <Input
              id={`credential-${source.id}-${field.key}`}
              type="password"
              autoComplete="off"
              placeholder={
                source.hasCredentials
                  ? "Saved — leave blank to keep"
                  : field.placeholder
              }
              value={values[field.key] ?? ""}
              onChange={(event) =>
                setValues((prev) => ({
                  ...prev,
                  [field.key]: event.target.value,
                }))
              }
            />
            {field.help ? (
              <p className="text-xs text-muted-foreground">{field.help}</p>
            ) : null}
          </div>
        ))}
      </div>

      {error ? (
        <p
          role="alert"
          className="rounded-md border border-destructive/30 bg-destructive/10 px-3 py-2 text-sm text-destructive-text"
        >
          {error}
        </p>
      ) : null}

      <div className="flex items-center gap-2">
        <Button
          variant="secondary"
          size="sm"
          onClick={() => void save()}
          disabled={saving || !hasInput}
        >
          {saving ? (
            <Loader2 className="animate-spin" aria-hidden="true" />
          ) : null}
          Save
        </Button>
        {source.hasCredentials ? (
          <ConfirmDialog
            triggerLabel="Clear key"
            title="Clear this key?"
            description={`Zelverra will forget the saved key for ${source.name}.`}
            confirmLabel="Clear key"
            onConfirm={clear}
          />
        ) : null}
      </div>
    </div>
  );
}
