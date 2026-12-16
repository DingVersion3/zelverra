import {
  useCallback,
  useEffect,
  useId,
  useRef,
  useState,
  type ReactNode,
  type RefObject,
} from "react";
import { Link } from "react-router";
import {
  CloudOff,
  Cpu,
  FileText,
  FileUp,
  Loader2,
  ScanText,
  ShieldCheck,
  Sparkles,
  TriangleAlert,
} from "lucide-react";
import { toast } from "sonner";
import { Events } from "@wailsio/runtime";

import {
  ConsentService,
  FileFormat,
  FileKind,
  ImportService,
  ReadingState,
  type CloudConsent,
  type Contact,
  type Education,
  type Experience,
  type FactBank,
  type ImportedFile,
  type ImportStatus,
  type Project,
} from "../../bindings/github.com/DingVersion3/zelverra/internal/services";
import { ImportReading } from "../../bindings/events";
import { cleanError } from "@/lib/errors";
import { ConfirmDialog } from "@/components/ConfirmDialog";
import { ErrorState } from "@/components/ErrorState";
import { LoadingSkeleton } from "@/components/LoadingSkeleton";
import { PageHeader } from "@/components/PageHeader";
import { Button } from "@/components/ui/button";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog";
import { ContactForm } from "@/components/factbank/ContactForm";
import { EducationForm } from "@/components/factbank/EducationForm";
import { ExperienceForm } from "@/components/factbank/ExperienceForm";
import { ProjectForm } from "@/components/factbank/ProjectForm";
import { StringChipsField } from "@/components/factbank/StringChipsField";

type LoadState = "loading" | "error" | "ready";

function kindLabel(kind: FileKind): string {
  return kind === FileKind.FileResume ? "Resume" : "Cover letter";
}

function formatLabel(format: FileFormat): string {
  switch (format) {
    case FileFormat.FormatPDF:
      return "PDF";
    case FileFormat.FormatDOCX:
      return "DOCX";
    case FileFormat.FormatText:
      return "Text";
    default:
      return format;
  }
}

function formatBytes(bytes: number): string {
  if (bytes < 1024) return `${bytes} B`;
  const kb = bytes / 1024;
  if (kb < 1024) return `${Math.round(kb)} KB`;
  return `${(kb / 1024).toFixed(1)} MB`;
}

interface SectionProps {
  title: string;
  description?: string;
  children: ReactNode;
}

function Section({ title, description, children }: SectionProps) {
  const headingId = useId();
  return (
    <section aria-labelledby={headingId} className="rounded-lg border border-border p-5">
      <div className="min-w-0">
        <h2 id={headingId} className="text-base font-semibold text-foreground">
          {title}
        </h2>
        {description ? (
          <p className="mt-1 text-sm text-muted-foreground">{description}</p>
        ) : null}
      </div>
      <div className="mt-4">{children}</div>
    </section>
  );
}

/**
 * The Resume import screen (/import): import resumes and cover letters, have
 * a model read them into fact bank fields, and correct and save the draft.
 * Personal data never leaves the backend except to a cloud model after the
 * user opts in, and nothing here is logged or cached beyond React state.
 */
export function ImportPage() {
  const [loadState, setLoadState] = useState<LoadState>("loading");
  const [status, setStatus] = useState<ImportStatus | null>(null);
  const [consent, setConsent] = useState<CloudConsent | null>(null);

  const [choosing, setChoosing] = useState<FileKind | null>(null);
  const [reading, setReading] = useState(false);
  const [removing, setRemoving] = useState<number | null>(null);
  const [saving, setSaving] = useState(false);
  const [discarding, setDiscarding] = useState(false);

  const [consentOpen, setConsentOpen] = useState(false);
  const [consentBusy, setConsentBusy] = useState(false);
  const declineRef = useRef<HTMLButtonElement | null>(null);

  const reload = useCallback(async () => {
    try {
      setStatus(await ImportService.GetImport());
    } catch {
      toast.error("Couldn't refresh the import screen.");
    }
  }, []);

  const load = useCallback(async () => {
    setLoadState("loading");
    try {
      const [nextStatus, nextConsent] = await Promise.all([
        ImportService.GetImport(),
        ConsentService.GetCloudConsent(),
      ]);
      setStatus(nextStatus);
      setConsent(nextConsent);
      setLoadState("ready");
    } catch {
      setLoadState("error");
    }
  }, []);

  useEffect(() => {
    void load();
  }, [load]);

  // The reading ends in the background; re-read the status when it does.
  useEffect(() => {
    const off = Events.On(ImportReading, () => {
      void reload();
    });
    return off;
  }, [reload]);

  const choose = async (kind: FileKind) => {
    if (choosing) return;
    setChoosing(kind);
    try {
      await ImportService.ChooseFiles(kind);
      await reload();
    } catch (err) {
      toast.error(cleanError(err));
    } finally {
      setChoosing(null);
    }
  };

  const removeFile = async (file: ImportedFile) => {
    setRemoving(file.id);
    try {
      await ImportService.RemoveFile(file.id);
    } catch (err) {
      throw new Error(cleanError(err));
    } finally {
      setRemoving(null);
    }
    toast.success(`Removed ${file.name}.`);
    await reload();
  };

  const readFiles = async () => {
    if (reading) return;
    setReading(true);
    try {
      const next = await ImportService.ReadFiles();
      setStatus(next);
      if (next.reading === ReadingState.ReadingNeedsConsent) {
        setConsentOpen(true);
      }
    } catch (err) {
      toast.error(cleanError(err));
    } finally {
      setReading(false);
    }
  };

  const giveConsent = async () => {
    setConsentBusy(true);
    try {
      await ConsentService.GiveCloudConsent();
      setConsent(await ConsentService.GetCloudConsent());
      setConsentOpen(false);
      // Read again now that consent is given.
      const next = await ImportService.ReadFiles();
      setStatus(next);
      if (next.reading === ReadingState.ReadingNeedsConsent) {
        setConsentOpen(true);
      }
    } catch (err) {
      toast.error(cleanError(err));
    } finally {
      setConsentBusy(false);
    }
  };

  const withdrawConsent = async () => {
    try {
      await ConsentService.WithdrawCloudConsent();
      setConsent(await ConsentService.GetCloudConsent());
      toast.success("Stopped sending to cloud models.");
    } catch (err) {
      toast.error(cleanError(err));
    }
  };

  const patchDraft = (draft: FactBank) => {
    setStatus((prev) => (prev ? { ...prev, draft } : prev));
  };

  const confirmDraft = async () => {
    if (!status?.draft) return;
    setSaving(true);
    try {
      await ImportService.ConfirmDraft(status.draft);
      toast.success("Saved the draft to your fact bank.");
      await reload();
    } catch (err) {
      throw new Error(cleanError(err));
    } finally {
      setSaving(false);
    }
  };

  const discardDraft = async () => {
    setDiscarding(true);
    try {
      await ImportService.DiscardDraft();
      toast.success("Draft discarded.");
      await reload();
    } catch (err) {
      throw new Error(cleanError(err));
    } finally {
      setDiscarding(false);
    }
  };

  const header = (
    <PageHeader
      title="Resume import"
      description="Import your resume and cover letters, then have a model read them into your fact bank."
    />
  );

  if (loadState === "loading") {
    return (
      <div className="p-6 md:p-8">
        {header}
        <LoadingSkeleton lines={6} className="max-w-3xl" />
      </div>
    );
  }

  if (loadState === "error") {
    return (
      <div className="p-6 md:p-8">
        {header}
        <ErrorState
          title="Couldn't load the import screen"
          message="Something went wrong reading your imported files. Try again."
          onRetry={() => void load()}
        />
      </div>
    );
  }

  const files = status?.files ?? [];
  const readingState = status?.reading ?? ReadingState.ReadingIdle;
  const coveredModels = (consent?.models ?? [])
    .filter((model) => model.covered)
    .map((model) => model.name);

  return (
    <div className="max-w-3xl p-6 md:p-8">
      {header}

      {consent?.given ? (
        <div className="mb-6 flex flex-wrap items-center justify-between gap-3 rounded-lg border border-border p-4">
          <p className="flex items-center gap-2 text-sm text-muted-foreground">
            <CloudOff className="size-4 shrink-0" aria-hidden="true" />
            Cloud reading is on
            {coveredModels.length > 0 ? ` for ${coveredModels.join(", ")}` : ""}.
          </p>
          <Button variant="ghost" size="sm" onClick={() => void withdrawConsent()}>
            <CloudOff aria-hidden="true" />
            Stop sending to cloud models
          </Button>
        </div>
      ) : null}

      <div className="space-y-8">
        <Section
          title="Files"
          description="Accepted types are PDF, .docx, .txt and .md. The system picker filters them."
        >
          <div className="flex flex-wrap gap-2">
            <Button
              onClick={() => void choose(FileKind.FileResume)}
              disabled={choosing !== null}
            >
              {choosing === FileKind.FileResume ? (
                <Loader2 className="animate-spin" aria-hidden="true" />
              ) : (
                <FileUp aria-hidden="true" />
              )}
              Import resume
            </Button>
            <Button
              variant="outline"
              onClick={() => void choose(FileKind.FileCoverLetter)}
              disabled={choosing !== null}
            >
              {choosing === FileKind.FileCoverLetter ? (
                <Loader2 className="animate-spin" aria-hidden="true" />
              ) : (
                <FileText aria-hidden="true" />
              )}
              Import cover letter
            </Button>
          </div>

          {files.length === 0 ? (
            <p className="mt-4 text-sm text-muted-foreground">
              No files imported yet. Import a resume to get started.
            </p>
          ) : (
            <ul className="mt-4 divide-y divide-border rounded-lg border border-border">
              {files.map((file) => (
                <li key={file.id} className="p-4">
                  <div className="flex items-start justify-between gap-3">
                    <div className="min-w-0">
                      <p className="text-sm font-medium text-foreground">
                        {file.name}
                        <span className="text-muted-foreground">
                          {" "}
                          · {kindLabel(file.kind)} · {formatLabel(file.format)} ·{" "}
                          {formatBytes(file.size)}
                        </span>
                      </p>
                      {!file.textFound ? (
                        <p className="mt-1 flex items-center gap-1.5 text-[13px] text-muted-foreground">
                          <TriangleAlert className="size-3.5 text-destructive-text" aria-hidden="true" />
                          No text could be read. Try a text or Word version instead.
                        </p>
                      ) : null}
                    </div>
                    <ConfirmDialog
                      triggerLabel="Remove"
                      triggerAriaLabel={`Remove ${file.name}`}
                      title="Remove this file?"
                      description={
                        <>
                          This removes{" "}
                          <span className="font-semibold text-foreground">{file.name}</span>{" "}
                          and its text.
                        </>
                      }
                      busy={removing === file.id}
                      onConfirm={() => removeFile(file)}
                    />
                  </div>
                </li>
              ))}
            </ul>
          )}
        </Section>

        <Section
          title="Read"
          description="A model reads your files into fact bank fields for you to review."
        >
          <ReadState
            state={readingState}
            status={status}
            reading={reading}
            onRead={() => void readFiles()}
            onOpenConsent={() => setConsentOpen(true)}
            onPatchDraft={patchDraft}
            onSave={() => confirmDraft()}
            onDiscard={() => discardDraft()}
            saving={saving}
            discarding={discarding}
          />
        </Section>
      </div>

      <ConsentDialog
        open={consentOpen}
        onOpenChange={(open) => {
          if (!open && !consentBusy) setConsentOpen(false);
        }}
        models={consent?.models ?? []}
        busy={consentBusy}
        declineRef={declineRef}
        onDecline={() => setConsentOpen(false)}
        onOptIn={() => void giveConsent()}
      />
    </div>
  );
}

interface ReadStateProps {
  state: ReadingState;
  status: ImportStatus | null;
  reading: boolean;
  onRead: () => void;
  onOpenConsent: () => void;
  onPatchDraft: (draft: FactBank) => void;
  onSave: () => void | Promise<void>;
  onDiscard: () => void | Promise<void>;
  saving: boolean;
  discarding: boolean;
}

/** The part of the Read section that changes with the reading state. */
function ReadState({
  state,
  status,
  reading,
  onRead,
  onOpenConsent,
  onPatchDraft,
  onSave,
  onDiscard,
  saving,
  discarding,
}: ReadStateProps) {
  const files = status?.files ?? [];

  if (state === ReadingState.ReadingRunning) {
    return (
      <div aria-busy="true" className="flex flex-col gap-2">
        <p className="flex items-center gap-2 text-sm text-foreground">
          <Loader2 className="size-4 animate-spin" aria-hidden="true" />
          Reading your files…
        </p>
        <p className="text-sm text-muted-foreground">
          This runs in the background — you can leave this screen and come back.
        </p>
      </div>
    );
  }

  if (state === ReadingState.ReadingNeedsConsent) {
    return (
      <div className="flex flex-col gap-3">
        <p className="text-sm text-muted-foreground">
          No local model can read your files, but a cloud model could. To use
          one, you must opt in to sending your resume's personal data to it.
        </p>
        <div className="flex flex-wrap gap-2">
          <Button onClick={onOpenConsent}>
            <Cpu aria-hidden="true" />
            Use a cloud model
          </Button>
          <Button variant="outline" onClick={onRead}>
            Try again
          </Button>
        </div>
      </div>
    );
  }

  if (state === ReadingState.ReadingNoModel) {
    return (
      <div className="flex flex-col gap-3">
        <p className="text-sm text-muted-foreground">
          No model can read your files, so the copy panel will use your
          resume's plain text instead.
        </p>
        <div className="flex flex-wrap gap-2">
          <Button asChild variant="outline" size="sm">
            <Link to="/settings/ai-providers">
              <Cpu aria-hidden="true" />
              Set up an AI provider
            </Link>
          </Button>
          <Button variant="outline" size="sm" onClick={onRead}>
            Try again
          </Button>
        </div>
      </div>
    );
  }

  if (state === ReadingState.ReadingFailed) {
    return (
      <div className="flex flex-col gap-3">
        <div
          role="alert"
          className="flex items-start gap-2 rounded-md border border-destructive/30 bg-destructive/10 px-3 py-2 text-sm text-destructive-text"
        >
          <TriangleAlert className="mt-0.5 size-4 shrink-0" aria-hidden="true" />
          <span>{status?.error || "The model couldn't read your files."}</span>
        </div>
        <div>
          <Button variant="outline" size="sm" onClick={onRead}>
            Try again
          </Button>
        </div>
      </div>
    );
  }

  if (state === ReadingState.ReadingDone && status?.draft) {
    return (
      <DraftEditor
        draft={status.draft}
        model={status.model}
        onChange={onPatchDraft}
        onSave={onSave}
        onDiscard={onDiscard}
        saving={saving}
        discarding={discarding}
      />
    );
  }

  // Idle (or done without a draft, which shouldn't happen): the read action.
  return (
    <div className="flex flex-col gap-3">
      <div>
        <Button onClick={onRead} disabled={files.length === 0 || reading}>
          {reading ? (
            <Loader2 className="animate-spin" aria-hidden="true" />
          ) : (
            <ScanText aria-hidden="true" />
          )}
          Read my files
        </Button>
      </div>
      {files.length === 0 ? (
        <p className="text-sm text-muted-foreground">
          Import a resume or cover letter first.
        </p>
      ) : null}
    </div>
  );
}

interface DraftEditorProps {
  draft: FactBank;
  model: string;
  onChange: (draft: FactBank) => void;
  onSave: () => void | Promise<void>;
  onDiscard: () => void | Promise<void>;
  saving: boolean;
  discarding: boolean;
}

/** The draft read by a model, corrected with the fact bank section forms. */
function DraftEditor({
  draft,
  model,
  onChange,
  onSave,
  onDiscard,
  saving,
  discarding,
}: DraftEditorProps) {
  const experience = draft.experience ?? [];
  const education = draft.education ?? [];
  const projects = draft.projects ?? [];
  const skills = (draft.skills ?? []).map((skill) => skill.name);

  const patchContact = (contact: Contact) => onChange({ ...draft, contact });
  const patchExperience = (index: number, entry: Experience) => {
    const list = [...experience];
    list[index] = entry;
    onChange({ ...draft, experience: list });
  };
  const patchEducation = (index: number, entry: Education) => {
    const list = [...education];
    list[index] = entry;
    onChange({ ...draft, education: list });
  };
  const patchProject = (index: number, entry: Project) => {
    const list = [...projects];
    list[index] = entry;
    onChange({ ...draft, projects: list });
  };
  const patchSkills = (names: string[]) =>
    onChange({ ...draft, skills: names.map((name) => ({ id: 0, name })) });

  const subheading = "text-sm font-semibold text-foreground";

  return (
    <div className="space-y-6">
      <p className="flex items-center gap-2 text-sm text-muted-foreground">
        <Sparkles className="size-4 shrink-0" aria-hidden="true" />
        Read by <span className="font-medium text-foreground">{model || "a model"}</span>.
        Correct anything that's wrong before you save.
      </p>

      <div className="space-y-3">
        <h3 className={subheading}>Contact</h3>
        <ContactForm value={draft.contact} onChange={patchContact} />
      </div>

      <div className="space-y-3">
        <h3 className={subheading}>Experience</h3>
        {experience.length === 0 ? (
          <p className="text-sm text-muted-foreground">No experience read.</p>
        ) : (
          experience.map((entry, index) => (
            <div key={index} className="rounded-lg border border-border p-4">
              <ExperienceForm
                value={entry}
                onChange={(next) => patchExperience(index, next)}
              />
            </div>
          ))
        )}
      </div>

      <div className="space-y-3">
        <h3 className={subheading}>Education</h3>
        {education.length === 0 ? (
          <p className="text-sm text-muted-foreground">No education read.</p>
        ) : (
          education.map((entry, index) => (
            <div key={index} className="rounded-lg border border-border p-4">
              <EducationForm
                value={entry}
                onChange={(next) => patchEducation(index, next)}
              />
            </div>
          ))
        )}
      </div>

      <div className="space-y-3">
        <h3 className={subheading}>Projects</h3>
        {projects.length === 0 ? (
          <p className="text-sm text-muted-foreground">No projects read.</p>
        ) : (
          projects.map((entry, index) => (
            <div key={index} className="rounded-lg border border-border p-4">
              <ProjectForm
                value={entry}
                onChange={(next) => patchProject(index, next)}
              />
            </div>
          ))
        )}
      </div>

      <div className="space-y-3">
        <h3 className={subheading}>Skills</h3>
        <StringChipsField
          label="Skills"
          value={skills}
          onChange={patchSkills}
          placeholder="For example, Go"
        />
      </div>

      <div className="flex flex-wrap items-center gap-3 border-t border-border pt-4">
        <ConfirmDialog
          triggerLabel="Save to fact bank"
          triggerVariant="default"
          triggerSize="default"
          title="Replace your fact bank?"
          description={
            <>
              This replaces your current fact bank with the draft you corrected.
              <ShieldCheck
                className="mr-1 inline size-4 align-text-bottom text-muted-foreground"
                aria-hidden="true"
              />
              It stays on this computer and is never sent to an AI model.
            </>
          }
          confirmLabel="Save to fact bank"
          destructive={false}
          busy={saving}
          onConfirm={onSave}
        />
        <ConfirmDialog
          triggerLabel="Discard"
          title="Discard this draft?"
          description="The draft read from your files is thrown away; your fact bank is unchanged."
          confirmLabel="Discard"
          busy={discarding}
          onConfirm={onDiscard}
        />
      </div>
    </div>
  );
}

interface ConsentDialogProps {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  models: { slotId: number; name: string; covered: boolean }[];
  busy: boolean;
  declineRef: RefObject<HTMLButtonElement | null>;
  onDecline: () => void;
  onOptIn: () => void;
}

/** The cloud opt-in warning: personal data leaves the computer, Decline is default. */
function ConsentDialog({
  open,
  onOpenChange,
  models,
  busy,
  declineRef,
  onDecline,
  onOptIn,
}: ConsentDialogProps) {
  const names = models.map((model) => model.name);

  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent
        showCloseButton={false}
        onOpenAutoFocus={(event) => {
          event.preventDefault();
          declineRef.current?.focus();
        }}
      >
        <DialogHeader>
          <DialogTitle>Send your resume to a cloud model?</DialogTitle>
          <DialogDescription>
            Your resume's personal data will leave this computer and go to{" "}
            {names.length > 0 ? names.join(", ") : "a cloud model"}.
          </DialogDescription>
        </DialogHeader>
        {names.length > 0 ? (
          <ul className="list-inside list-disc space-y-1 text-sm text-muted-foreground">
            {names.map((name) => (
              <li key={name}>{name}</li>
            ))}
          </ul>
        ) : null}
        <p className="text-sm text-muted-foreground">
          Declining keeps your data on this computer; a local model would be
          needed to read your files.
        </p>
        <DialogFooter>
          <Button
            ref={declineRef}
            variant="outline"
            disabled={busy}
            onClick={onDecline}
          >
            Decline
          </Button>
          <Button onClick={onOptIn} disabled={busy}>
            {busy ? <Loader2 className="animate-spin" aria-hidden="true" /> : null}
            Opt in
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}
