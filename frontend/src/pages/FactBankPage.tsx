import { useCallback, useEffect, useId, useState, type ReactNode } from "react";
import { Link } from "react-router";
import {
  BriefcaseBusiness,
  FileUp,
  FolderGit2,
  GraduationCap,
  Loader2,
  Pencil,
  Plus,
  ShieldCheck,
  Wrench,
  X,
} from "lucide-react";
import { toast } from "sonner";

import {
  FactBankService,
  type Contact,
  type Education,
  type Experience,
  type FactBank,
  type Project,
  type Skill,
} from "../../bindings/github.com/DingVersion3/zelverra/internal/services";
import { cleanError } from "@/lib/errors";
import { ConfirmDialog } from "@/components/ConfirmDialog";
import { PersonalDataLocked } from "@/components/PersonalDataLocked";
import { EmptyState } from "@/components/EmptyState";
import { ErrorState } from "@/components/ErrorState";
import { LoadingSkeleton } from "@/components/LoadingSkeleton";
import { PageHeader } from "@/components/PageHeader";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { ContactForm } from "@/components/factbank/ContactForm";
import { EducationForm } from "@/components/factbank/EducationForm";
import { EntryFormDialog } from "@/components/factbank/EntryFormDialog";
import { ExperienceForm } from "@/components/factbank/ExperienceForm";
import { ProjectForm } from "@/components/factbank/ProjectForm";

type LoadState = "loading" | "error" | "locked" | "ready";

/** Which entry list is removing one of its rows. */
type EntryKind = "experience" | "education" | "projects";

function emptyExperience(): Experience {
  return { id: 0, title: "", company: "", location: "", start: "", end: "", summary: "" };
}

function emptyEducation(): Education {
  return { id: 0, school: "", degree: "", field: "", start: "", end: "" };
}

function emptyProject(): Project {
  return { id: 0, name: "", url: "", summary: "", stack: [] };
}

/** Replaces an entry with the same id, or appends it when it's new. */
function upsert<T extends { id: number }>(list: T[], entry: T): T[] {
  const exists = list.some((item) => item.id === entry.id);
  return exists ? list.map((item) => (item.id === entry.id ? entry : item)) : [...list, entry];
}

/** The dates a job ran, written out as one line. */
function dateRange(start: string, end: string): string {
  return [start, end].filter(Boolean).join(" – ");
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
 * The Fact bank screen (/fact-bank): the user's own details, in five sections
 * — Contact, Experience, Education, Projects and Skills. Every change saves
 * through FactBankService and renders from the entry the backend returns.
 */
export function FactBankPage() {
  const [bank, setBank] = useState<FactBank | null>(null);
  const [loadState, setLoadState] = useState<LoadState>("loading");

  const [contact, setContact] = useState<Contact | null>(null);
  const [contactSaving, setContactSaving] = useState(false);
  const [contactError, setContactError] = useState<string | null>(null);

  const [expOpen, setExpOpen] = useState(false);
  const [expEditing, setExpEditing] = useState<Experience | null>(null);
  const [eduOpen, setEduOpen] = useState(false);
  const [eduEditing, setEduEditing] = useState<Education | null>(null);
  const [projOpen, setProjOpen] = useState(false);
  const [projEditing, setProjEditing] = useState<Project | null>(null);

  const [removing, setRemoving] = useState<{ kind: EntryKind; id: number } | null>(null);

  const [skillInput, setSkillInput] = useState("");
  const [skillSaving, setSkillSaving] = useState(false);
  const [skillError, setSkillError] = useState<string | null>(null);

  const load = useCallback(async () => {
    setLoadState("loading");
    try {
      if (await FactBankService.IsLocked()) {
        setLoadState("locked");
        return;
      }
      const next = await FactBankService.GetFactBank();
      setBank(next);
      setContact(next.contact);
      setLoadState("ready");
    } catch {
      setLoadState("error");
    }
  }, []);

  useEffect(() => {
    void load();
  }, [load]);

  const saveContact = async () => {
    if (!contact || contactSaving) return;
    setContactSaving(true);
    setContactError(null);
    try {
      const saved = await FactBankService.SaveContact(contact);
      setBank((prev) => (prev ? { ...prev, contact: saved } : prev));
      setContact(saved);
      toast.success("Saved your contact details.");
    } catch (err) {
      setContactError(cleanError(err));
    } finally {
      setContactSaving(false);
    }
  };

  const saveExperience = async (draft: Experience) => {
    const saved = await FactBankService.SaveExperience(draft);
    setBank((prev) =>
      prev ? { ...prev, experience: upsert(prev.experience ?? [], saved) } : prev,
    );
    toast.success(draft.id === 0 ? "Added a job to your experience." : "Saved the job.");
  };

  const saveEducation = async (draft: Education) => {
    const saved = await FactBankService.SaveEducation(draft);
    setBank((prev) =>
      prev ? { ...prev, education: upsert(prev.education ?? [], saved) } : prev,
    );
    toast.success(draft.id === 0 ? "Added an education entry." : "Saved the education entry.");
  };

  const saveProject = async (draft: Project) => {
    const saved = await FactBankService.SaveProject(draft);
    setBank((prev) =>
      prev ? { ...prev, projects: upsert(prev.projects ?? [], saved) } : prev,
    );
    toast.success(draft.id === 0 ? "Added a project." : "Saved the project.");
  };

  // Rejects with a cleaned message so the confirm dialog shows it inline.
  const removeEntry = async (kind: EntryKind, id: number, name: string) => {
    setRemoving({ kind, id });
    try {
      if (kind === "experience") await FactBankService.DeleteExperience(id);
      else if (kind === "education") await FactBankService.DeleteEducation(id);
      else await FactBankService.DeleteProject(id);
    } catch (err) {
      throw new Error(cleanError(err));
    } finally {
      setRemoving(null);
    }
    setBank((prev) => {
      if (!prev) return prev;
      if (kind === "experience")
        return { ...prev, experience: (prev.experience ?? []).filter((e) => e.id !== id) };
      if (kind === "education")
        return { ...prev, education: (prev.education ?? []).filter((e) => e.id !== id) };
      return { ...prev, projects: (prev.projects ?? []).filter((p) => p.id !== id) };
    });
    toast.success(`Removed ${name}.`);
  };

  const addSkill = async () => {
    const name = skillInput.trim();
    if (!name || skillSaving) return;
    setSkillSaving(true);
    setSkillError(null);
    try {
      const saved = await FactBankService.SaveSkill({ id: 0, name });
      setBank((prev) =>
        prev ? { ...prev, skills: [...(prev.skills ?? []), saved] } : prev,
      );
      setSkillInput("");
    } catch (err) {
      setSkillError(cleanError(err));
    } finally {
      setSkillSaving(false);
    }
  };

  const removeSkill = async (skill: Skill) => {
    if (skillSaving) return;
    setSkillSaving(true);
    setSkillError(null);
    try {
      await FactBankService.DeleteSkill(skill.id);
      setBank((prev) =>
        prev ? { ...prev, skills: (prev.skills ?? []).filter((s) => s.id !== skill.id) } : prev,
      );
    } catch (err) {
      setSkillError(cleanError(err));
    } finally {
      setSkillSaving(false);
    }
  };

  const addButton = (label: string, onClick: () => void) => (
    <Button variant="outline" size="sm" onClick={onClick}>
      <Plus aria-hidden="true" />
      {label}
    </Button>
  );

  const header = (
    <PageHeader
      title="Fact bank"
      description="Your experience, projects, skills and contact details, used to fill in applications."
    />
  );

  if (loadState === "loading" || (loadState === "ready" && !bank)) {
    return (
      <div className="p-6 md:p-8">
        {header}
        <LoadingSkeleton lines={6} className="max-w-3xl" />
      </div>
    );
  }

  if (loadState === "locked") {
    return (
      <div className="max-w-3xl p-6 md:p-8">
        {header}
        <PersonalDataLocked showErase onErased={() => load()} />
      </div>
    );
  }

  if (loadState === "error" || !bank || !contact) {
    return (
      <div className="p-6 md:p-8">
        {header}
        <ErrorState
          title="Couldn't load your fact bank"
          message="Something went wrong reading your details. Try again."
          onRetry={() => void load()}
        />
      </div>
    );
  }

  const experience = bank.experience ?? [];
  const education = bank.education ?? [];
  const projects = bank.projects ?? [];
  const skills = bank.skills ?? [];

  return (
    <div className="max-w-3xl p-6 md:p-8">
      {header}

      <div className="mb-6 flex flex-wrap items-center justify-between gap-3">
        <p className="flex items-center gap-2 text-sm text-muted-foreground">
          <ShieldCheck className="size-4 shrink-0" aria-hidden="true" />
          These details stay on this computer and are never sent to an AI model.
        </p>
        <Button asChild variant="outline" size="sm">
          <Link to="/import">
            <FileUp aria-hidden="true" />
            Import a resume
          </Link>
        </Button>
      </div>

      <div className="space-y-8">
        <Section
          title="Contact"
          description="How employers reach you. Every field is optional."
        >
          <ContactForm
            value={contact}
            onChange={setContact}
            disabled={contactSaving}
          />
          {contactError ? (
            <p role="alert" className="mt-3 text-sm text-destructive-text">
              {contactError}
            </p>
          ) : null}
          <div className="mt-4">
            <Button onClick={() => void saveContact()} disabled={contactSaving}>
              {contactSaving ? (
                <Loader2 className="animate-spin" aria-hidden="true" />
              ) : null}
              Save
            </Button>
          </div>
        </Section>

        <Section title="Experience" description="The jobs you've held.">
          {experience.length === 0 ? (
            <EmptyState
              icon={BriefcaseBusiness}
              title="No jobs yet."
              action={addButton("Add job", () => {
                setExpEditing(null);
                setExpOpen(true);
              })}
              className="py-8"
            />
          ) : (
            <>
              <ul className="divide-y divide-border rounded-lg border border-border">
                {experience.map((job) => (
                  <li key={job.id} className="p-4">
                    <div className="flex items-start justify-between gap-3">
                      <div className="min-w-0">
                        <p className="text-sm font-medium text-foreground">
                          {job.title || "Untitled job"}
                          {job.company ? (
                            <span className="text-muted-foreground">
                              {" "}
                              · {job.company}
                            </span>
                          ) : null}
                        </p>
                        {job.location || job.start || job.end ? (
                          <p className="mt-0.5 text-[13px] text-muted-foreground">
                            {[job.location, dateRange(job.start, job.end)]
                              .filter(Boolean)
                              .join(" · ")}
                          </p>
                        ) : null}
                        {job.summary ? (
                          <p className="mt-1.5 text-sm text-muted-foreground">
                            {job.summary}
                          </p>
                        ) : null}
                      </div>
                      <div className="flex shrink-0 items-center gap-1">
                        <Button
                          variant="ghost"
                          size="sm"
                          aria-label={`Edit ${job.title || "job"}`}
                          onClick={() => {
                            setExpEditing(job);
                            setExpOpen(true);
                          }}
                        >
                          <Pencil aria-hidden="true" />
                          Edit
                        </Button>
                        <ConfirmDialog
                          triggerLabel="Remove"
                          triggerAriaLabel={`Remove ${job.title || "job"}`}
                          title="Remove this job?"
                          description={
                            <>
                              This removes{" "}
                              <span className="font-semibold text-foreground">
                                {job.title || "this job"}
                              </span>{" "}
                              from your experience.
                            </>
                          }
                          busy={removing?.kind === "experience" && removing.id === job.id}
                          onConfirm={() =>
                            removeEntry("experience", job.id, job.title || "this job")
                          }
                        />
                      </div>
                    </div>
                  </li>
                ))}
              </ul>
              <div className="mt-3">
                {addButton("Add job", () => {
                  setExpEditing(null);
                  setExpOpen(true);
                })}
              </div>
            </>
          )}
        </Section>

        <Section title="Education" description="Schools, courses and certificates.">
          {education.length === 0 ? (
            <EmptyState
              icon={GraduationCap}
              title="No education yet."
              action={addButton("Add education", () => {
                setEduEditing(null);
                setEduOpen(true);
              })}
              className="py-8"
            />
          ) : (
            <>
              <ul className="divide-y divide-border rounded-lg border border-border">
                {education.map((edu) => (
                  <li key={edu.id} className="p-4">
                    <div className="flex items-start justify-between gap-3">
                      <div className="min-w-0">
                        <p className="text-sm font-medium text-foreground">
                          {[edu.degree, edu.field].filter(Boolean).join(" in ") ||
                            edu.school ||
                            "Untitled"}
                          {edu.school ? (
                            <span className="text-muted-foreground">
                              {" "}
                              · {edu.school}
                            </span>
                          ) : null}
                        </p>
                        {edu.start || edu.end ? (
                          <p className="mt-0.5 text-[13px] text-muted-foreground">
                            {dateRange(edu.start, edu.end)}
                          </p>
                        ) : null}
                      </div>
                      <div className="flex shrink-0 items-center gap-1">
                        <Button
                          variant="ghost"
                          size="sm"
                          aria-label={`Edit ${edu.school || "education entry"}`}
                          onClick={() => {
                            setEduEditing(edu);
                            setEduOpen(true);
                          }}
                        >
                          <Pencil aria-hidden="true" />
                          Edit
                        </Button>
                        <ConfirmDialog
                          triggerLabel="Remove"
                          triggerAriaLabel={`Remove ${edu.school || "education entry"}`}
                          title="Remove this education entry?"
                          description={
                            <>
                              This removes{" "}
                              <span className="font-semibold text-foreground">
                                {edu.school || "this education entry"}
                              </span>{" "}
                              from your education.
                            </>
                          }
                          busy={removing?.kind === "education" && removing.id === edu.id}
                          onConfirm={() =>
                            removeEntry("education", edu.id, edu.school || "this education entry")
                          }
                        />
                      </div>
                    </div>
                  </li>
                ))}
              </ul>
              <div className="mt-3">
                {addButton("Add education", () => {
                  setEduEditing(null);
                  setEduOpen(true);
                })}
              </div>
            </>
          )}
        </Section>

        <Section title="Projects" description="Things you've built.">
          {projects.length === 0 ? (
            <EmptyState
              icon={FolderGit2}
              title="No projects yet."
              action={addButton("Add project", () => {
                setProjEditing(null);
                setProjOpen(true);
              })}
              className="py-8"
            />
          ) : (
            <>
              <ul className="divide-y divide-border rounded-lg border border-border">
                {projects.map((project) => (
                  <li key={project.id} className="p-4">
                    <div className="flex items-start justify-between gap-3">
                      <div className="min-w-0">
                        <p className="text-sm font-medium text-foreground">
                          {project.name || "Untitled project"}
                        </p>
                        {project.url ? (
                          <p className="mt-0.5 truncate text-[13px] text-muted-foreground">
                            {project.url}
                          </p>
                        ) : null}
                        {project.summary ? (
                          <p className="mt-1.5 text-sm text-muted-foreground">
                            {project.summary}
                          </p>
                        ) : null}
                        {(project.stack ?? []).length > 0 ? (
                          <ul className="mt-2 flex flex-wrap gap-1.5">
                            {(project.stack ?? []).map((item) => (
                              <li
                                key={item}
                                className="rounded-md border border-border bg-muted px-2 py-0.5 text-xs text-foreground"
                              >
                                {item}
                              </li>
                            ))}
                          </ul>
                        ) : null}
                      </div>
                      <div className="flex shrink-0 items-center gap-1">
                        <Button
                          variant="ghost"
                          size="sm"
                          aria-label={`Edit ${project.name || "project"}`}
                          onClick={() => {
                            setProjEditing(project);
                            setProjOpen(true);
                          }}
                        >
                          <Pencil aria-hidden="true" />
                          Edit
                        </Button>
                        <ConfirmDialog
                          triggerLabel="Remove"
                          triggerAriaLabel={`Remove ${project.name || "project"}`}
                          title="Remove this project?"
                          description={
                            <>
                              This removes{" "}
                              <span className="font-semibold text-foreground">
                                {project.name || "this project"}
                              </span>{" "}
                              from your projects.
                            </>
                          }
                          busy={removing?.kind === "projects" && removing.id === project.id}
                          onConfirm={() =>
                            removeEntry("projects", project.id, project.name || "this project")
                          }
                        />
                      </div>
                    </div>
                  </li>
                ))}
              </ul>
              <div className="mt-3">
                {addButton("Add project", () => {
                  setProjEditing(null);
                  setProjOpen(true);
                })}
              </div>
            </>
          )}
        </Section>

        <Section title="Skills" description="The skills you're applying with.">
          {skills.length === 0 ? (
            <EmptyState
              icon={Wrench}
              title="No skills yet."
              className="py-8"
            />
          ) : (
            <ul className="flex flex-wrap gap-2">
              {skills.map((skill) => (
                <li
                  key={skill.id}
                  className="flex items-center gap-1 rounded-md border border-border bg-muted py-0.5 pr-0.5 pl-2 text-sm text-foreground"
                >
                  <span>{skill.name}</span>
                  <Button
                    type="button"
                    variant="ghost"
                    size="sm"
                    className="size-6 p-0 text-muted-foreground hover:text-foreground"
                    aria-label={`Remove ${skill.name}`}
                    disabled={skillSaving}
                    onClick={() => void removeSkill(skill)}
                  >
                    <X aria-hidden="true" />
                  </Button>
                </li>
              ))}
            </ul>
          )}
          <div className="mt-4">
            <Label htmlFor="skill-input">Add a skill</Label>
            <div className="mt-1.5 flex items-center gap-2">
              <Input
                id="skill-input"
                value={skillInput}
                placeholder="For example, Go"
                readOnly={skillSaving}
                aria-busy={skillSaving || undefined}
                aria-invalid={skillError ? true : undefined}
                aria-describedby={skillError ? "skill-error" : undefined}
                onChange={(event) => {
                  setSkillInput(event.target.value);
                  setSkillError(null);
                }}
                onKeyDown={(event) => {
                  if (event.key === "Enter") {
                    event.preventDefault();
                    void addSkill();
                  }
                }}
              />
              <Button
                variant="outline"
                disabled={skillSaving || !skillInput.trim()}
                onClick={() => void addSkill()}
              >
                {skillSaving ? (
                  <Loader2 className="animate-spin" aria-hidden="true" />
                ) : (
                  <Plus aria-hidden="true" />
                )}
                Add
              </Button>
            </div>
            {skillError ? (
              <p id="skill-error" role="alert" className="mt-1.5 text-sm text-destructive-text">
                {skillError}
              </p>
            ) : null}
          </div>
        </Section>
      </div>

      <EntryFormDialog
        open={expOpen}
        onOpenChange={setExpOpen}
        editing={expEditing}
        empty={emptyExperience}
        title={expEditing ? "Edit job" : "Add job"}
        description="Start and end can be anything, like “Mar 2022” or “Present”."
        submitLabel={expEditing ? "Save changes" : "Add job"}
        onSave={saveExperience}
      >
        {(draft, setDraft) => <ExperienceForm value={draft} onChange={setDraft} />}
      </EntryFormDialog>

      <EntryFormDialog
        open={eduOpen}
        onOpenChange={setEduOpen}
        editing={eduEditing}
        empty={emptyEducation}
        title={eduEditing ? "Edit education" : "Add education"}
        description="A school, course or certificate."
        submitLabel={eduEditing ? "Save changes" : "Add education"}
        onSave={saveEducation}
      >
        {(draft, setDraft) => <EducationForm value={draft} onChange={setDraft} />}
      </EntryFormDialog>

      <EntryFormDialog
        open={projOpen}
        onOpenChange={setProjOpen}
        editing={projEditing}
        empty={emptyProject}
        title={projEditing ? "Edit project" : "Add project"}
        description="A project you've built, with its link and stack."
        submitLabel={projEditing ? "Save changes" : "Add project"}
        onSave={saveProject}
      >
        {(draft, setDraft) => <ProjectForm value={draft} onChange={setDraft} />}
      </EntryFormDialog>
    </div>
  );
}
