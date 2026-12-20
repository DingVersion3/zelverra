import {
  useCallback,
  useEffect,
  useRef,
  useState,
  type ReactNode,
} from "react";
import { Bell, Loader2, Send, TriangleAlert } from "lucide-react";
import { toast } from "sonner";
import { Events } from "@wailsio/runtime";

import {
  AlertService,
  AlertStatus,
  EmailSecurity,
  type AlertsView,
  type EmailAccountInput,
  type EmailPreset,
} from "../../../bindings/github.com/DingVersion3/zelverra/internal/services";
import { AlertsChanged } from "../../../bindings/events";
import { cleanError } from "@/lib/errors";
import { formatDate } from "@/lib/postings";
import { ConfirmDialog } from "@/components/ConfirmDialog";
import { ErrorState } from "@/components/ErrorState";
import { ExternalLink } from "@/components/ExternalLink";
import { LoadingSkeleton } from "@/components/LoadingSkeleton";
import { Alert, AlertDescription, AlertTitle } from "@/components/ui/alert";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "@/components/ui/select";

type LoadState = "loading" | "error" | "ready";

type Action = "send-test" | "turn-off" | "save-digest" | null;

interface FieldErrors {
  preset?: string;
  host?: string;
  port?: string;
  security?: string;
  username?: string;
  to?: string;
  password?: string;
  general?: string;
}

const STATUS_LABELS: Partial<Record<AlertStatus, string>> = {
  [AlertStatus.AlertStatusNoEmail]: "No email account",
  [AlertStatus.AlertStatusOff]: "Off",
  [AlertStatus.AlertStatusOn]: "On",
  [AlertStatus.AlertStatusFailing]: "Failing",
};

function statusLabel(status: AlertStatus): string {
  return STATUS_LABELS[status] ?? status;
}

function statusBadgeVariant(
  status: AlertStatus,
): "success" | "destructive" | "muted" {
  if (status === AlertStatus.AlertStatusOn) return "success";
  if (status === AlertStatus.AlertStatusFailing) return "destructive";
  return "muted";
}

function securityLabel(security: EmailSecurity): string {
  if (security === EmailSecurity.EmailSecurityTLS) return "TLS";
  if (security === EmailSecurity.EmailSecurityStartTLS) return "STARTTLS";
  return security;
}

function presetName(presets: EmailPreset[], presetId: string): string {
  return presets.find((preset) => preset.id === presetId)?.name ?? presetId;
}

/** A bare address, with no display name, line break or whitespace. */
function looksLikeBareAddress(value: string): boolean {
  const trimmed = value.trim();
  return (
    trimmed.length > 0 &&
    !/\s/.test(trimmed) &&
    !/[<>,"]/.test(trimmed) &&
    trimmed.includes("@") &&
    !trimmed.startsWith("@") &&
    !trimmed.endsWith("@")
  );
}

/**
 * Route a backend SaveEmail error to the field it is about. The messages are
 * the plain-words errors from internal/services/alerts.go.
 */
function accountErrors(message: string, input: EmailAccountInput): FieldErrors {
  const lower = message.toLowerCase();
  if (lower.includes("email provider")) {
    return { preset: message };
  }
  if (lower.includes("email address")) {
    // The same error is used for the From and To addresses. Route it to the
    // From address when that one looks wrong, otherwise to To.
    if (!looksLikeBareAddress(input.username)) {
      return { username: message };
    }
    return { to: message };
  }
  if (lower.includes("app password")) {
    return { password: message };
  }
  if (lower.includes("mail server")) {
    const host = input.host.trim();
    if (!host || /[ /:@]/.test(host)) {
      return { host: message };
    }
    if (
      !Number.isInteger(input.port) ||
      input.port < 1 ||
      input.port > 65535
    ) {
      return { port: message };
    }
    return { security: message };
  }
  return { general: message };
}

function Section({
  title,
  action,
  children,
}: {
  title: string;
  action?: ReactNode;
  children: ReactNode;
}) {
  return (
    <section className="rounded-lg border border-border p-5">
      <div className="flex flex-wrap items-start justify-between gap-3">
        <h2 className="text-base font-semibold text-foreground">{title}</h2>
        {action}
      </div>
      <div className="mt-4">{children}</div>
    </section>
  );
}

function FieldError({ id, message }: { id: string; message?: string }) {
  if (!message) return null;
  return (
    <p id={id} role="alert" className="text-sm text-destructive-text">
      {message}
    </p>
  );
}

/**
 * The Alerts settings content: the alert status, the email account, the daily
 * digest time and which matches send an instant alert. Used on the Alerts
 * screen and in first-run setup. Pass `header` to wrap it as a full page.
 */
export function AlertsSettings({ header }: { header?: ReactNode }) {
  const [loadState, setLoadState] = useState<LoadState>("loading");
  const [view, setView] = useState<AlertsView | null>(null);
  const [presets, setPresets] = useState<EmailPreset[]>([]);

  const [presetId, setPresetId] = useState("");
  const [host, setHost] = useState("");
  const [port, setPort] = useState("587");
  const [security, setSecurity] = useState<EmailSecurity>(
    EmailSecurity.EmailSecurityStartTLS,
  );
  const [username, setUsername] = useState("");
  const [to, setTo] = useState("");
  const [appPassword, setAppPassword] = useState("");
  const [fieldErrors, setFieldErrors] = useState<FieldErrors>({});
  const [savingAccount, setSavingAccount] = useState(false);

  const [action, setAction] = useState<Action>(null);
  const [turningOn, setTurningOn] = useState(false);
  const [removing, setRemoving] = useState(false);
  const [statusError, setStatusError] = useState<string | null>(null);
  const [sendError, setSendError] = useState<string | null>(null);

  const [digestDraft, setDigestDraft] = useState("");
  const [digestError, setDigestError] = useState<string | null>(null);

  // Every event is newer than any in-flight initial load or action reply.
  const eventVersion = useRef(0);
  // The last saved account we copied into the form, so events about sending
  // don't wipe out edits the user is typing.
  const appliedAccount = useRef<string | null>(null);

  const load = useCallback(async () => {
    setLoadState("loading");
    const version = eventVersion.current;
    try {
      const [alerts, presetList] = await Promise.all([
        AlertService.GetAlerts(),
        AlertService.ListEmailPresets(),
      ]);
      if (eventVersion.current === version) {
        setView(alerts);
        setLoadState("ready");
      }
      setPresets(presetList ?? []);
    } catch {
      if (eventVersion.current === version) {
        setLoadState("error");
      } else {
        setLoadState("ready");
      }
    }
  }, []);

  useEffect(() => {
    void load();
  }, [load]);

  // The backend sends the whole view whenever the settings or last send
  // result change.
  useEffect(() => {
    const off = Events.On(AlertsChanged, (event) => {
      const data = event.data as AlertsView | undefined;
      if (!data || !data.status) return;
      eventVersion.current += 1;
      setView(data);
      setLoadState("ready");
    });
    return off;
  }, []);

  const savedSignature = view?.email
    ? JSON.stringify([
        view.email.presetId,
        view.email.host,
        view.email.port,
        view.email.security,
        view.email.username,
        view.email.to,
        view.email.hasPassword,
      ])
    : "none";

  useEffect(() => {
    if (!view || appliedAccount.current === savedSignature) return;
    appliedAccount.current = savedSignature;
    if (view.email) {
      setPresetId(view.email.presetId);
      setHost(view.email.host);
      setPort(String(view.email.port));
      setSecurity(view.email.security);
      setUsername(view.email.username);
      setTo(view.email.to);
    } else {
      setPresetId("");
      setHost("");
      setPort("587");
      setSecurity(EmailSecurity.EmailSecurityStartTLS);
      setUsername("");
      setTo("");
    }
    setAppPassword("");
    setFieldErrors({});
  }, [view, savedSignature]);

  const savedDigestTime = view?.digestTime ?? "";
  useEffect(() => {
    setDigestDraft(savedDigestTime);
    setDigestError(null);
  }, [savedDigestTime]);

  const applyView = (updated: AlertsView, version: number) => {
    if (eventVersion.current === version) setView(updated);
  };

  const clearError = (field: keyof FieldErrors) => {
    setFieldErrors((previous) => {
      if (!previous[field] && !previous.general) return previous;
      const next = { ...previous };
      delete next[field];
      delete next.general;
      return next;
    });
  };

  const handlePresetChange = (nextId: string) => {
    setPresetId(nextId);
    const preset = presets.find((item) => item.id === nextId);
    if (preset) {
      setHost(preset.host);
      setPort(String(preset.port));
      setSecurity(preset.security);
    }
    setFieldErrors((previous) => {
      const next = { ...previous };
      delete next.preset;
      delete next.host;
      delete next.port;
      delete next.security;
      delete next.general;
      return next;
    });
  };

  const selectedPreset = presets.find((preset) => preset.id === presetId);
  const isOther = presetId === "other";
  const hasSavedAccount = view?.email != null;

  const handleSaveAccount = async () => {
    if (savingAccount) return;
    setSavingAccount(true);
    setFieldErrors({});
    const portNumber = Number.parseInt(port.trim(), 10);
    const input: EmailAccountInput = {
      presetId,
      host: isOther ? host.trim() : (selectedPreset?.host ?? ""),
      port: isOther
        ? Number.isFinite(portNumber)
          ? portNumber
          : 0
        : (selectedPreset?.port ?? 0),
      security: isOther
        ? security
        : (selectedPreset?.security ?? security),
      username: username.trim(),
      to: to.trim(),
      appPassword,
    };
    const version = eventVersion.current;
    try {
      const updated = await AlertService.SaveEmail(input);
      applyView(updated, version);
      // Never keep a typed password in memory after it saves.
      setAppPassword("");
      setFieldErrors({});
      toast.success("Email account saved.");
    } catch (err) {
      const message = cleanError(err);
      setFieldErrors(accountErrors(message, input));
    } finally {
      setSavingAccount(false);
    }
  };

  const handleRemoveAccount = async () => {
    if (removing) return;
    setRemoving(true);
    const version = eventVersion.current;
    try {
      const updated = await AlertService.RemoveEmail();
      applyView(updated, version);
      setStatusError(null);
      setSendError(null);
      toast.success("Email account removed.");
    } catch (err) {
      throw new Error(cleanError(err));
    } finally {
      setRemoving(false);
    }
  };

  const handleTurnOn = async () => {
    if (turningOn) return;
    setTurningOn(true);
    setStatusError(null);
    const version = eventVersion.current;
    try {
      const updated = await AlertService.SetAlertsOn(true);
      applyView(updated, version);
      toast.success("Alerts are on.");
    } catch (err) {
      throw new Error(cleanError(err));
    } finally {
      setTurningOn(false);
    }
  };

  const handleTurnOff = async () => {
    if (action !== null || turningOn) return;
    setAction("turn-off");
    setStatusError(null);
    const version = eventVersion.current;
    try {
      const updated = await AlertService.SetAlertsOn(false);
      applyView(updated, version);
      toast.success("Alerts are off.");
    } catch (err) {
      setStatusError(cleanError(err));
    } finally {
      setAction(null);
    }
  };

  const handleSendTest = async () => {
    if (action !== null || turningOn) return;
    setAction("send-test");
    setSendError(null);
    const version = eventVersion.current;
    try {
      const updated = await AlertService.SendTestEmail();
      applyView(updated, version);
      if (!updated.lastError) {
        toast.success("Test email sent.");
      }
    } catch (err) {
      setSendError(cleanError(err));
    } finally {
      setAction(null);
    }
  };

  const handleSaveDigest = async () => {
    if (action !== null) return;
    setAction("save-digest");
    setDigestError(null);
    const version = eventVersion.current;
    try {
      const updated = await AlertService.SetDigestTime(digestDraft);
      applyView(updated, version);
      toast.success("Digest time saved.");
    } catch (err) {
      setDigestError(cleanError(err));
    } finally {
      setAction(null);
    }
  };

  if (loadState === "loading") {
    const content = <LoadingSkeleton lines={6} className="max-w-3xl" />;
    return header ? (
      <div className="p-6 md:p-8">
        {header}
        {content}
      </div>
    ) : (
      content
    );
  }

  if (loadState === "error" || !view) {
    const content = (
      <ErrorState
        title="Couldn't load alerts"
        message="Something went wrong reading your alert settings. Try again."
        onRetry={() => void load()}
      />
    );
    return header ? (
      <div className="p-6 md:p-8">
        {header}
        {content}
      </div>
    ) : (
      content
    );
  }

  const status = view.status;
  const email = view.email;
  const parsedPort = Number.parseInt(port.trim(), 10);
  const effectiveHost = isOther ? host.trim() : (selectedPreset?.host ?? "");
  const effectivePort = isOther
    ? Number.isFinite(parsedPort)
      ? parsedPort
      : 0
    : (selectedPreset?.port ?? 0);
  const accountMoved =
    email != null &&
    (effectiveHost !== email.host ||
      effectivePort !== email.port ||
      username.trim() !== email.username);
  const keepsPassword = Boolean(email?.hasPassword) && !accountMoved;
  const needsNewPassword = accountMoved && appPassword.trim() === "";
  const busy = action !== null || turningOn || removing || savingAccount;
  const sendTestBusy = action === "send-test";
  const failing = status === AlertStatus.AlertStatusFailing;
  const digestLocal = view.nextDigestAt
    ? formatDate(view.nextDigestAt) || view.nextDigestAt
    : "";
  const lastSentLocal = view.lastSentAt
    ? formatDate(view.lastSentAt) || view.lastSentAt
    : "";

  const content = (
    <div className="max-w-3xl space-y-6">
        <Section
          title="Alerts"
          action={
            <Badge variant={statusBadgeVariant(status)}>
              {statusLabel(status)}
            </Badge>
          }
        >
          {status === AlertStatus.AlertStatusNoEmail ? (
            <p className="text-sm text-muted-foreground">
              No email account yet. Save an email account below to send alerts.
            </p>
          ) : status === AlertStatus.AlertStatusOff ? (
            <p className="text-sm text-muted-foreground">
              Alerts are off. Turn them on to send instant alerts and a daily
              digest.
            </p>
          ) : status === AlertStatus.AlertStatusOn ? (
            <p className="text-sm text-muted-foreground">
              Alerts are on. Instant alerts and the daily digest are sent from
              your saved account.
            </p>
          ) : (
            <p className="text-sm text-muted-foreground">
              Alerts are on, but the last send failed.
            </p>
          )}

          {view.lastError ? (
            <Alert variant="destructive" className="mt-4">
              <TriangleAlert aria-hidden="true" />
              <AlertTitle>
                {failing
                  ? "The last email couldn't be sent"
                  : "The last email failed"}
              </AlertTitle>
              <AlertDescription className="whitespace-pre-wrap">
                {view.lastError}
              </AlertDescription>
            </Alert>
          ) : null}

          <div className="mt-4 flex flex-wrap items-center gap-2">
            {!email ? (
              <Button variant="outline" disabled>
                <Bell aria-hidden="true" />
                Turn on alerts
              </Button>
            ) : status === AlertStatus.AlertStatusOff ? (
              <ConfirmDialog
                triggerLabel="Turn on alerts"
                triggerVariant="outline"
                triggerSize="default"
                triggerDisabled={busy}
                title="Turn on alerts?"
                description={
                  <>
                    Zelverra will send instant alerts and the daily digest from{" "}
                    <span className="font-medium text-foreground">
                      {email.username}
                    </span>{" "}
                    to{" "}
                    <span className="font-medium text-foreground">
                      {email.to}
                    </span>{" "}
                    while it is open.
                  </>
                }
                confirmLabel="Turn on alerts"
                busy={turningOn}
                destructive={false}
                onConfirm={handleTurnOn}
              />
            ) : (
              <Button
                variant="outline"
                onClick={() => void handleTurnOff()}
                disabled={busy}
                aria-busy={action === "turn-off" || undefined}
              >
                {action === "turn-off" ? (
                  <Loader2 className="animate-spin" aria-hidden="true" />
                ) : (
                  <Bell aria-hidden="true" />
                )}
                Turn off alerts
              </Button>
            )}

            {email ? (
              <Button
                variant="outline"
                onClick={() => void handleSendTest()}
                disabled={busy}
                aria-busy={sendTestBusy || undefined}
              >
                {sendTestBusy ? (
                  <Loader2 className="animate-spin" aria-hidden="true" />
                ) : (
                  <Send aria-hidden="true" />
                )}
                Send test email
              </Button>
            ) : null}
          </div>

          {!email ? (
            <p className="mt-2 text-xs text-muted-foreground">
              Save an email account first.
            </p>
          ) : null}

          {statusError ? (
            <p
              role="alert"
              className="mt-3 rounded-md border border-destructive/30 bg-destructive/10 px-3 py-2 text-sm text-destructive-text"
            >
              {statusError}
            </p>
          ) : null}
          {sendError ? (
            <p
              role="alert"
              className="mt-3 rounded-md border border-destructive/30 bg-destructive/10 px-3 py-2 text-sm text-destructive-text"
            >
              {sendError}
            </p>
          ) : null}

          <p className="mt-4 text-sm text-muted-foreground">
            {lastSentLocal ? (
              <>
                Last sent{" "}
                <time dateTime={view.lastSentAt || undefined}>
                  {lastSentLocal}
                </time>
              </>
            ) : (
              "No alert or test has been sent yet."
            )}
          </p>

          {email ? (
            <dl className="mt-4 grid gap-x-6 gap-y-3 rounded-md border border-border bg-muted/40 px-4 py-3 text-sm sm:grid-cols-2">
              <div>
                <dt className="text-muted-foreground">Provider</dt>
                <dd className="mt-0.5 font-medium text-foreground">
                  {presetName(presets, email.presetId)}
                </dd>
              </div>
              <div>
                <dt className="text-muted-foreground">Server</dt>
                <dd className="mt-0.5 font-medium text-foreground">
                  {email.host}:{email.port} · {securityLabel(email.security)}
                </dd>
              </div>
              <div>
                <dt className="text-muted-foreground">Sends from</dt>
                <dd className="mt-0.5 break-words font-medium text-foreground">
                  {email.username}
                </dd>
              </div>
              <div>
                <dt className="text-muted-foreground">Alerts go to</dt>
                <dd className="mt-0.5 break-words font-medium text-foreground">
                  {email.to}
                </dd>
              </div>
              <div className="sm:col-span-2">
                <dt className="text-muted-foreground">App password</dt>
                <dd className="mt-0.5 font-medium text-foreground">
                  {email.hasPassword ? "Saved" : "Not saved"}
                </dd>
              </div>
            </dl>
          ) : null}
        </Section>

        <Section title="Email account">
          <div className="space-y-4">
            <div className="space-y-2">
              <Label htmlFor="alerts-provider">Provider</Label>
              <Select
                value={presetId || undefined}
                onValueChange={handlePresetChange}
                disabled={savingAccount}
              >
                <SelectTrigger
                  id="alerts-provider"
                  aria-invalid={fieldErrors.preset ? true : undefined}
                  aria-describedby={
                    fieldErrors.preset ? "alerts-provider-error" : undefined
                  }
                >
                  <SelectValue placeholder="Choose a provider" />
                </SelectTrigger>
                <SelectContent>
                  {presets.map((preset) => (
                    <SelectItem key={preset.id} value={preset.id}>
                      {preset.name}
                    </SelectItem>
                  ))}
                </SelectContent>
              </Select>
              <FieldError
                id="alerts-provider-error"
                message={fieldErrors.preset}
              />
              {selectedPreset?.note ? (
                <p className="text-sm text-muted-foreground">
                  {selectedPreset.note}
                </p>
              ) : null}
              {selectedPreset?.helpUrl ? (
                <p className="text-sm">
                  <ExternalLink href={selectedPreset.helpUrl}>
                    How to make an app password
                  </ExternalLink>
                </p>
              ) : null}
              {!isOther && selectedPreset ? (
                <p className="text-xs text-muted-foreground">
                  Server: {selectedPreset.host} · port {selectedPreset.port} ·{" "}
                  {securityLabel(selectedPreset.security)}
                </p>
              ) : null}
            </div>

            {isOther ? (
              <>
                <div className="grid gap-4 sm:grid-cols-[1fr_8rem]">
                  <div className="space-y-2">
                    <Label htmlFor="alerts-host">Server</Label>
                    <Input
                      id="alerts-host"
                      value={host}
                      placeholder="smtp.example.com"
                      autoComplete="off"
                      disabled={savingAccount}
                      aria-invalid={fieldErrors.host ? true : undefined}
                      aria-describedby={
                        fieldErrors.host ? "alerts-host-error" : undefined
                      }
                      onChange={(event) => {
                        setHost(event.target.value);
                        clearError("host");
                      }}
                    />
                    <FieldError
                      id="alerts-host-error"
                      message={fieldErrors.host}
                    />
                  </div>
                  <div className="space-y-2">
                    <Label htmlFor="alerts-port">Port</Label>
                    <Input
                      id="alerts-port"
                      value={port}
                      inputMode="numeric"
                      autoComplete="off"
                      disabled={savingAccount}
                      aria-invalid={fieldErrors.port ? true : undefined}
                      aria-describedby={
                        fieldErrors.port ? "alerts-port-error" : undefined
                      }
                      onChange={(event) => {
                        setPort(event.target.value);
                        clearError("port");
                      }}
                    />
                    <FieldError
                      id="alerts-port-error"
                      message={fieldErrors.port}
                    />
                  </div>
                </div>

                <div className="space-y-2">
                  <Label htmlFor="alerts-security">Security</Label>
                  <Select
                    value={security}
                    onValueChange={(value) => {
                      setSecurity(value as EmailSecurity);
                      clearError("security");
                    }}
                    disabled={savingAccount}
                  >
                    <SelectTrigger
                      id="alerts-security"
                      className="max-w-xs"
                      aria-invalid={fieldErrors.security ? true : undefined}
                      aria-describedby={
                        fieldErrors.security
                          ? "alerts-security-error alerts-security-help"
                          : "alerts-security-help"
                      }
                    >
                      <SelectValue />
                    </SelectTrigger>
                    <SelectContent>
                      <SelectItem value={EmailSecurity.EmailSecurityTLS}>
                        TLS
                      </SelectItem>
                      <SelectItem value={EmailSecurity.EmailSecurityStartTLS}>
                        STARTTLS
                      </SelectItem>
                    </SelectContent>
                  </Select>
                  <p
                    id="alerts-security-help"
                    className="text-xs text-muted-foreground"
                  >
                    TLS is usually port 465; STARTTLS is usually port 587.
                    Unencrypted SMTP is never used.
                  </p>
                  <FieldError
                    id="alerts-security-error"
                    message={fieldErrors.security}
                  />
                </div>
              </>
            ) : null}

            <div className="space-y-2">
              <Label htmlFor="alerts-username">Email address</Label>
              <Input
                id="alerts-username"
                type="email"
                value={username}
                placeholder="name@example.com"
                autoComplete="off"
                disabled={savingAccount}
                aria-invalid={fieldErrors.username ? true : undefined}
                aria-describedby={
                  fieldErrors.username ? "alerts-username-error" : undefined
                }
                onChange={(event) => {
                  setUsername(event.target.value);
                  clearError("username");
                }}
              />
              <p className="text-xs text-muted-foreground">
                The address Zelverra sends from. It is also used to log in.
              </p>
              <FieldError
                id="alerts-username-error"
                message={fieldErrors.username}
              />
            </div>

            <div className="space-y-2">
              <Label htmlFor="alerts-password">App password</Label>
              <Input
                id="alerts-password"
                type="password"
                value={appPassword}
                autoComplete="off"
                disabled={savingAccount}
                placeholder={
                  keepsPassword ? "Saved — leave blank to keep" : "Required"
                }
                aria-invalid={fieldErrors.password ? true : undefined}
                aria-describedby={
                  fieldErrors.password
                    ? "alerts-password-note alerts-password-error"
                    : "alerts-password-note"
                }
                onChange={(event) => {
                  setAppPassword(event.target.value);
                  clearError("password");
                }}
              />
              <p
                id="alerts-password-note"
                className="text-xs text-muted-foreground"
              >
                {accountMoved && email?.hasPassword
                  ? `The saved app password was for ${email.username} on ${email.host}, so it won't be used here. Enter the app password for this account.`
                  : keepsPassword
                    ? "An app password is saved. Leave this blank to keep the saved one; it is never shown again."
                    : "Use an app password from your email provider, not your account password."}
              </p>
              <FieldError
                id="alerts-password-error"
                message={fieldErrors.password}
              />
            </div>

            <div className="space-y-2">
              <Label htmlFor="alerts-to">Send alerts to (optional)</Label>
              <Input
                id="alerts-to"
                type="email"
                value={to}
                placeholder={username.trim() || "name@example.com"}
                autoComplete="off"
                disabled={savingAccount}
                aria-invalid={fieldErrors.to ? true : undefined}
                aria-describedby={
                  fieldErrors.to
                    ? "alerts-to-note alerts-to-error"
                    : "alerts-to-note"
                }
                onChange={(event) => {
                  setTo(event.target.value);
                  clearError("to");
                }}
              />
              <p id="alerts-to-note" className="text-xs text-muted-foreground">
                Leave blank to send alerts to the email address above.
              </p>
              <FieldError id="alerts-to-error" message={fieldErrors.to} />
            </div>

            {fieldErrors.general ? (
              <p
                role="alert"
                className="rounded-md border border-destructive/30 bg-destructive/10 px-3 py-2 text-sm text-destructive-text"
              >
                {fieldErrors.general}
              </p>
            ) : null}
          </div>

          <div className="mt-5 flex flex-wrap items-center gap-2">
            <Button
              onClick={() => void handleSaveAccount()}
              disabled={savingAccount || busy || needsNewPassword}
              aria-busy={savingAccount || undefined}
            >
              {savingAccount ? (
                <Loader2 className="animate-spin" aria-hidden="true" />
              ) : null}
              Save email account
            </Button>
            {hasSavedAccount ? (
              <ConfirmDialog
                triggerLabel="Remove email account"
                triggerVariant="outline"
                triggerSize="default"
                triggerDisabled={busy}
                title="Remove the email account?"
                description={
                  <>
                    This removes the saved email account
                    {email ? (
                      <>
                        {" "}
                        for{" "}
                        <span className="font-semibold text-foreground">
                          {email.username}
                        </span>
                      </>
                    ) : null}{" "}
                    and its app password, and turns alerts off.
                  </>
                }
                confirmLabel="Remove email account"
                busy={removing}
                onConfirm={handleRemoveAccount}
              />
            ) : null}
          </div>
        </Section>

        <Section title="Daily digest">
          <div className="space-y-4">
            <div className="space-y-2">
              <Label htmlFor="alerts-digest-time">
                Digest time
              </Label>
              <div className="flex flex-wrap items-start gap-2">
                <Input
                  id="alerts-digest-time"
                  type="time"
                  step={60}
                  value={digestDraft}
                  disabled={action === "save-digest"}
                  className="w-36"
                  aria-invalid={digestError ? true : undefined}
                  aria-describedby={
                    digestError
                      ? "alerts-digest-help alerts-digest-error"
                      : "alerts-digest-help"
                  }
                  onChange={(event) => {
                    setDigestDraft(event.target.value);
                    setDigestError(null);
                  }}
                />
                <Button
                  variant="outline"
                  onClick={() => void handleSaveDigest()}
                  disabled={digestDraft === savedDigestTime || action !== null}
                  aria-busy={action === "save-digest" || undefined}
                >
                  {action === "save-digest" ? (
                    <Loader2 className="animate-spin" aria-hidden="true" />
                  ) : null}
                  Save time
                </Button>
              </div>
              <p id="alerts-digest-help" className="text-xs text-muted-foreground">
                Your computer's local time.
              </p>
              <FieldError
                id="alerts-digest-error"
                message={digestError ?? undefined}
              />
            </div>

            <dl className="grid gap-x-6 gap-y-3 text-sm sm:grid-cols-2">
              <div>
                <dt className="text-muted-foreground">Next digest</dt>
                <dd className="mt-0.5 font-medium text-foreground">
                  {digestLocal ? (
                    <time dateTime={view.nextDigestAt || undefined}>
                      {digestLocal}
                    </time>
                  ) : (
                    "Not scheduled yet"
                  )}
                </dd>
              </div>
              <div>
                <dt className="text-muted-foreground">Waiting for digest</dt>
                <dd className="mt-0.5 font-medium text-foreground tabular-nums">
                  {view.waitingForDigest}{" "}
                  {view.waitingForDigest === 1 ? "posting" : "postings"}
                </dd>
              </div>
            </dl>

            <p className="text-sm text-muted-foreground">
              Zelverra sends only while it is open. A missed digest goes out on
              the next start.
            </p>
          </div>
        </Section>

        <Section title="What gets sent">
          <div className="space-y-3 text-sm text-muted-foreground">
            <p>
              <span className="font-medium text-foreground">
                Instant alert:
              </span>{" "}
              A Tier 1 company that passes every rule, with nothing waiting in
              the review queue, not ghost-flagged, and at most one of the
              posting's skills missing.
            </p>
            <p>
              At most 5 instant alerts go out an hour; matches over that go in
              the next digest.
            </p>
            <p>Every other match goes in the daily digest.</p>
            <p>
              Alerts contain only public job information: title, company, place,
              salary and link.
            </p>
          </div>
        </Section>
    </div>
  );

  return header ? (
    <div className="p-6 md:p-8">
      {header}
      {content}
    </div>
  ) : (
    content
  );
}
