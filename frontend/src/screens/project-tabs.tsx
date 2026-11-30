/**
 * Project-scoped tab content components for the project workspace.
 * Each exported component is wired to a route in project-workspace.tsx.
 * All data is mock/static — Go backend wiring comes later.
 */
import { useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useOutletContext } from "react-router-dom";
import {
  AlertTriangle,
  ExternalLink,
  Info,
  Layers,
  Pencil,
  Plus,
  Terminal as TerminalIcon,
  Trash2,
} from "lucide-react";
import * as ProjectsService from "../../bindings/locafy.dev/desktop/internal/projects/service";
import * as ApplicationsService from "../../bindings/locafy.dev/desktop/internal/applications/service";
import * as EnvironmentService from "../../bindings/locafy.dev/desktop/internal/environment/service";
import type { Variable } from "../../bindings/locafy.dev/desktop/internal/environment/models";
import { LiveLogs } from "@/components/live-logs";
import { ProjectServices } from "@/components/project-services";
import { ProjectDomains } from "@/components/project-domains";
import type { Project } from "../../bindings/locafy.dev/desktop/internal/projects/models";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import {
  Card,
  CardContent,
  CardDescription,
  CardHeader,
  CardTitle,
} from "@/components/ui/card";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog";
import {
  AlertDialog,
  AlertDialogAction,
  AlertDialogCancel,
  AlertDialogContent,
  AlertDialogDescription,
  AlertDialogFooter,
  AlertDialogHeader,
  AlertDialogTitle,
} from "@/components/ui/alert-dialog";
import { Switch } from "@/components/ui/switch";
import { projectsKey } from "@/lib/projects-query";
import { notificationsKey } from "@/components/top-bar-status";
import { cn } from "@/lib/utils";

// ─── Shared primitives ────────────────────────────────────────────────────────

function SectionWrap({ children }: { children: React.ReactNode }) {
  return (
    <div className="mx-auto w-full max-w-4xl space-y-6 px-6 py-6">{children}</div>
  );
}

// ─── Services tab ─────────────────────────────────────────────────────────────

export function ProjectServicesTab() {
  const project = useOutletContext<Project>();
  return <ProjectServices projectID={project.ID} />;
}

// ─── Domains tab ──────────────────────────────────────────────────────────────

export function ProjectDomainsTab() {
  const project = useOutletContext<Project>();
  return (
    <SectionWrap>
      <ProjectDomains projectID={project.ID} />
    </SectionWrap>
  );
}

// ─── Environment tab ──────────────────────────────────────────────────────────

type EnvScope = "project" | "application";

/** One row of the table: a stored value, or one read from an application's
 * .env files, which is shown but never edited here. */
interface Row {
  id: string;
  key: string;
  value: string;
  scope: string;
  readOnly: boolean;
}

const environmentKey = (projectID: string) => ["environment", projectID] as const;
const envApplicationsKey = (projectID: string) => ["applications", projectID] as const;
const environmentPreviewKey = (projectID: string, applicationID: string) =>
  ["environment-preview", projectID, applicationID] as const;

const emptyVariable: Variable = {
  id: "",
  projectID: "",
  applicationID: "",
  key: "",
  value: "",
  createdAt: "",
  updatedAt: "",
};

export function ProjectEnvironmentTab() {
  const project = useOutletContext<Project>();
  const queryClient = useQueryClient();
  const [scope, setScope] = useState<EnvScope>("project");
  const [chosenApplication, setChosenApplication] = useState("");
  const [draft, setDraft] = useState<{ id?: string; key: string; value: string } | null>(null);
  const [removing, setRemoving] = useState<Variable | null>(null);

  const variables = useQuery({
    queryKey: environmentKey(project.ID),
    queryFn: () => EnvironmentService.List(project.ID),
  });
  const applications = useQuery({
    queryKey: envApplicationsKey(project.ID),
    queryFn: () => ApplicationsService.List(project.ID),
  });

  // The select starts on the first application once the list arrives.
  const applicationID = chosenApplication || applications.data?.[0]?.ID || "";
  const application = (applications.data ?? []).find((entry) => entry.ID === applicationID);

  const preview = useQuery({
    queryKey: environmentPreviewKey(project.ID, applicationID),
    queryFn: () => EnvironmentService.Preview(project.ID, applicationID),
    enabled: scope === "application" && applicationID !== "",
  });

  // Project scope shows what the operator stored. Application scope shows the
  // application's own rows plus what its .env files provide, the latter
  // read-only because the file, not Locafy, owns those values.
  const rows: Row[] =
    scope === "project"
      ? (variables.data ?? [])
          .filter((variable) => variable.applicationID === "")
          .map((variable) => ({
            id: variable.id,
            key: variable.key,
            value: variable.value,
            scope: "project",
            readOnly: false,
          }))
      : (preview.data ?? [])
          .filter((entry) => entry.scope !== "project")
          .map((entry) => ({
            id: `${entry.scope}:${entry.key}`,
            key: entry.key,
            value: entry.value,
            scope: entry.scope,
            readOnly: entry.scope === "file",
          }));

  const save = useMutation({
    mutationFn: (input: { id?: string; key: string; value: string }) =>
      EnvironmentService.Set({
        ...emptyVariable,
        id: input.id ?? "",
        projectID: project.ID,
        applicationID: scope === "application" ? applicationID : "",
        key: input.key,
        value: input.value,
      }),
    onSuccess: () => {
      void queryClient.invalidateQueries({ queryKey: environmentKey(project.ID) });
      void queryClient.invalidateQueries({ queryKey: environmentPreviewKey(project.ID, applicationID) });
      setDraft(null);
    },
  });

  const remove = useMutation({
    mutationFn: (id: string) => EnvironmentService.Remove(id),
    onSuccess: () => {
      void queryClient.invalidateQueries({ queryKey: environmentKey(project.ID) });
      void queryClient.invalidateQueries({ queryKey: environmentPreviewKey(project.ID, applicationID) });
      setRemoving(null);
    },
  });

  const scopeNote =
    scope === "project"
      ? "Every application of this project receives these values."
      : application
        ? `Only ${application.Name} receives these values; they override the project's. Its .env files are shown read-only and sit below anything stored here.`
        : "Add an application to give it its own values.";

  return (
    <SectionWrap>
      <div className="flex flex-wrap items-start justify-between gap-4">
        <div>
          <h2 className="text-base font-semibold">Environment</h2>
          <p className="text-xs text-muted-foreground">
            Variables injected into this project's processes when they start
          </p>
        </div>
        <Button
          size="sm"
          onClick={() => setDraft({ key: "", value: "" })}
          disabled={scope === "application" && applicationID === ""}
        >
          <Plus className="size-3.5" />
          Add variable
        </Button>
      </div>

      {/* Scope selector */}
      <div className="flex flex-wrap items-center gap-3">
        <div className="inline-flex rounded-md border border-border bg-muted/40 p-0.5">
          {(["project", "application"] as EnvScope[]).map((entry) => (
            <button
              key={entry}
              type="button"
              onClick={() => setScope(entry)}
              className={cn(
                "rounded px-3 py-1 text-sm capitalize transition-colors",
                scope === entry
                  ? "bg-card text-foreground shadow-sm"
                  : "text-muted-foreground hover:text-foreground",
              )}
            >
              {entry}
            </button>
          ))}
        </div>
        {scope === "application" && (
          <select
            aria-label="Application"
            value={applicationID}
            onChange={(event) => setChosenApplication(event.target.value)}
            className="h-8 rounded-md border border-border bg-card px-2 text-sm"
            disabled={(applications.data ?? []).length === 0}
          >
            {(applications.data ?? []).length === 0 && <option value="">No applications yet</option>}
            {(applications.data ?? []).map((entry) => (
              <option key={entry.ID} value={entry.ID}>
                {entry.Name}
              </option>
            ))}
          </select>
        )}
        <span className="text-xs text-muted-foreground">{scopeNote}</span>
      </div>

      {/* Variables */}
      <div className="overflow-hidden rounded-lg border border-border">
        <table className="w-full text-sm">
          <thead className="border-b border-border bg-muted/40">
            <tr>
              <th className="px-4 py-2.5 text-left text-xs font-medium text-muted-foreground">Key</th>
              <th className="px-4 py-2.5 text-left text-xs font-medium text-muted-foreground">Value</th>
              <th className="px-4 py-2.5 text-left text-xs font-medium text-muted-foreground">Scope</th>
              <th className="px-4 py-2.5" />
            </tr>
          </thead>
          <tbody className="divide-y divide-border">
            {rows.map((variable) => (
              <tr key={variable.id} className="hover:bg-muted/30">
                <td className="px-4 py-2.5 font-mono text-xs font-medium">{variable.key}</td>
                <td className="px-4 py-2.5 font-mono text-xs break-all">{variable.value || "—"}</td>
                <td className="px-4 py-2.5">
                  <Badge
                    variant="secondary"
                    className={cn(
                      "text-xs font-normal",
                      variable.scope === "application"
                        ? "border-primary/20 bg-primary/10 text-primary"
                        : "text-muted-foreground",
                    )}
                  >
                    {variable.scope === "application"
                      ? "Application"
                      : variable.scope === "file"
                        ? "from .env"
                        : "Project"}
                  </Badge>
                </td>
                <td className="px-4 py-2.5">
                  <div className="flex justify-end gap-1">
                    {!variable.readOnly && (
                      <>
                        <Button
                          size="sm"
                          variant="ghost"
                          className="h-7 px-2"
                          title="Edit variable"
                          onClick={() => setDraft({ id: variable.id, key: variable.key, value: variable.value })}
                        >
                          <Pencil className="size-3.5" />
                        </Button>
                        <Button
                          size="sm"
                          variant="ghost"
                          className="h-7 px-2 text-destructive hover:text-destructive"
                          title="Delete variable"
                          onClick={() =>
                            setRemoving({
                              ...emptyVariable,
                              id: variable.id,
                              projectID: project.ID,
                              key: variable.key,
                              value: variable.value,
                            })
                          }
                        >
                          <Trash2 className="size-3.5" />
                        </Button>
                      </>
                    )}
                  </div>
                </td>
              </tr>
            ))}
          </tbody>
        </table>
        {rows.length === 0 && (
          <div className="px-4 py-8 text-center text-xs text-muted-foreground">
            {variables.isLoading || (scope === "application" && preview.isLoading)
              ? "Reading variables…"
              : scope === "project"
                ? "No project variables yet. Add one, or add one to a single application."
                : application
                  ? `${application.Name} has no variables of its own; it receives the project's.`
                  : "Add an application before giving it its own variables."}
          </div>
        )}
      </div>

      {/* Effective environment */}
      {scope === "application" && applicationID !== "" && (
        <Card>
          <CardHeader className="pb-2">
            <CardTitle className="text-sm">What {application?.Name ?? "this application"} sees</CardTitle>
            <CardDescription className="text-xs">
              The project's variables with the application's overrides applied — the last word before the
              machine's own environment.
            </CardDescription>
          </CardHeader>
          <CardContent className="space-y-1">
            {(preview.data ?? []).length === 0 && (
              <p className="text-xs text-muted-foreground">No variables reach this process yet.</p>
            )}
            {(preview.data ?? []).map((entry) => (
              <div key={entry.key} className="flex items-center justify-between gap-3 text-xs">
                <span className="font-mono font-medium">{entry.key}</span>
                <span className="flex items-center gap-2">
                  {entry.overridden && (
                    <Badge variant="secondary" className="text-[10px] font-normal text-muted-foreground">
                      overrides project
                    </Badge>
                  )}
                  <span className="truncate font-mono text-muted-foreground">{entry.value || "—"}</span>
                </span>
              </div>
            ))}
          </CardContent>
        </Card>
      )}

      {/* Precedence note */}
      <div className="flex items-start gap-2 rounded-lg border border-border p-3 text-xs text-muted-foreground">
        <Info className="mt-0.5 size-3.5 shrink-0" />
        <span>
          <strong className="text-foreground">Precedence:</strong> machine → .env → project → application. A
          later scope wins on the same name, and Locafy adds its runtime path and certificate last, so those
          cannot be shadowed. It never writes into the project's source <code>.env</code> file — and a
          framework that reloads its own file over the environment still wins. Stored values live in
          Locafy's local database, which is not a secret vault: keep API keys in the app's own store.
        </span>
      </div>

      {/* Add or edit */}
      <Dialog open={draft !== null} onOpenChange={(open) => !open && setDraft(null)}>
        <DialogContent>
          <DialogHeader>
            <DialogTitle>{draft?.id ? "Edit variable" : "Add variable"}</DialogTitle>
            <DialogDescription>
              {scope === "project"
                ? "Injected into every application of this project."
                : `Injected into ${application?.Name ?? "the application"} instead of the project's value.`}
            </DialogDescription>
          </DialogHeader>
          <form
            className="space-y-3"
            onSubmit={(event) => {
              event.preventDefault();
              if (draft) save.mutate(draft);
            }}
          >
            <div className="space-y-1.5">
              <Label htmlFor="env-key">Name</Label>
              <Input
                id="env-key"
                autoFocus
                value={draft?.key ?? ""}
                onChange={(event) => setDraft((current) => (current ? { ...current, key: event.target.value } : current))}
                placeholder="DATABASE_URL"
                className="font-mono"
              />
            </div>
            <div className="space-y-1.5">
              <Label htmlFor="env-value">Value</Label>
              <Input
                id="env-value"
                value={draft?.value ?? ""}
                onChange={(event) => setDraft((current) => (current ? { ...current, value: event.target.value } : current))}
                placeholder="postgresql://locafy@127.0.0.1:5432/app"
                className="font-mono"
              />
            </div>
            {save.error && <p className="text-xs text-destructive">{messageOf(save.error)}</p>}
            <DialogFooter>
              <Button type="button" variant="ghost" onClick={() => setDraft(null)}>
                Cancel
              </Button>
              <Button type="submit" disabled={save.isPending || !draft?.key.trim()}>
                {draft?.id ? "Save" : "Add variable"}
              </Button>
            </DialogFooter>
          </form>
        </DialogContent>
      </Dialog>

      {/* Delete */}
      <AlertDialog open={removing !== null} onOpenChange={(open) => !open && setRemoving(null)}>
        <AlertDialogContent>
          <AlertDialogHeader>
            <AlertDialogTitle>Delete {removing?.key}?</AlertDialogTitle>
            <AlertDialogDescription>
              Processes started after this will no longer receive it. Nothing is written to the project's files.
            </AlertDialogDescription>
          </AlertDialogHeader>
          {remove.error && <p className="text-xs text-destructive">{messageOf(remove.error)}</p>}
          <AlertDialogFooter>
            <AlertDialogCancel>Cancel</AlertDialogCancel>
            <AlertDialogAction
              className="bg-destructive text-destructive-foreground hover:bg-destructive/90"
              onClick={(event) => {
                event.preventDefault();
                if (removing) remove.mutate(removing.id);
              }}
            >
              Delete
            </AlertDialogAction>
          </AlertDialogFooter>
        </AlertDialogContent>
      </AlertDialog>
    </SectionWrap>
  );
}

/** Turns a binding error into the sentence the engine sent, if it sent one. */
function messageOf(error: unknown): string {
  const message = error instanceof Error ? error.message : String(error);
  return message.replace(/^Error:\s*/, "");
}

// ─── Logs tab (project-scoped) ────────────────────────────────────────────────

export function ProjectLogsTab() {
  const project = useOutletContext<Project>();

  return (
    <div className="flex min-h-full flex-col">
      <div className="border-b border-border px-6 py-3">
        <p className="text-xs text-muted-foreground">
          Output from this project's applications and services, oldest first. Credentials are
          replaced before a line is stored; every project's output is in the Logs screen.
        </p>
      </div>
      <LiveLogs projectID={project.ID} />
    </div>
  );
}

// ─── Terminal tab (project-scoped) ────────────────────────────────────────────

export function ProjectTerminalTab() {
  const project = useOutletContext<Project>();

  return (
    <SectionWrap>
      <Card className="overflow-hidden">
        <div className="flex items-center gap-1.5 border-b border-border bg-muted/40 px-4 py-2">
          <span className="size-3 rounded-full bg-destructive/50" />
          <span className="size-3 rounded-full bg-amber-400/50" />
          <span className="size-3 rounded-full bg-success/50" />
          <span className="ml-3 font-mono text-xs text-muted-foreground">
            {project.Name} — project terminal
          </span>
        </div>
        <CardContent className="flex min-h-[280px] flex-col items-center justify-center gap-4 bg-[#0D0D12] py-14">
          <div className="flex size-12 items-center justify-center rounded-xl bg-primary/15 text-primary">
            <TerminalIcon className="size-6" />
          </div>
          <div className="text-center space-y-2">
            <p className="font-medium text-white">Built-in terminal is coming soon</p>
            <p className="text-sm text-muted-foreground max-w-xs">
              Will open in <span className="text-muted-foreground/80 font-mono">{project.RootPath}</span> using your preferred shell.
            </p>
          </div>
          <Button
            variant="outline"
            size="sm"
            className="mt-2 bg-transparent border-muted-foreground/30 text-muted-foreground hover:text-foreground hover:border-muted-foreground"
          >
            <ExternalLink className="mr-1.5 size-3.5" />
            Open in system terminal
          </Button>
        </CardContent>
      </Card>
    </SectionWrap>
  );
}

// ─── Processes tab ────────────────────────────────────────────────────────────

export function ProjectProcessesTab() {
  return (
    <SectionWrap>
      <div>
        <h2 className="text-base font-semibold">Processes</h2>
        <p className="text-xs text-muted-foreground">
          Only processes Locafy launched for this project — unrelated system processes are never
          shown
        </p>
      </div>

      <div className="rounded-lg border border-dashed border-border py-16 text-center">
        <div className="mx-auto mb-3 flex size-12 items-center justify-center rounded-full bg-muted">
          <Layers className="size-5 text-muted-foreground/60" />
        </div>
        <p className="text-sm font-medium">Process supervision coming later</p>
        <p className="mt-1 max-w-xs mx-auto text-xs text-muted-foreground">
          Per-process CPU, memory and status monitoring arrives with application lifecycle (Phase
          3). For now, check the Logs tab for application output.
        </p>
      </div>
    </SectionWrap>
  );
}

// ─── Project Settings tab ─────────────────────────────────────────────────────

function formatDate(iso: string): string {
  const ts = Date.parse(iso);
  return Number.isNaN(ts) ? iso : new Date(ts).toLocaleString();
}

function OverrideCard({ project }: { project: Project }) {
  const queryClient = useQueryClient();
  const key = ["projects", project.ID, "override"] as const;
  const status = useQuery({
    queryKey: key,
    queryFn: () => ProjectsService.OverrideStatus(project.ID),
  });
  const toggle = useMutation({
    mutationFn: (enabled: boolean) => ProjectsService.SetOverrideFile(project.ID, enabled),
    onSuccess: (state) => {
      queryClient.setQueryData(key, state);
      void queryClient.invalidateQueries({ queryKey: projectsKey, exact: true });
      void queryClient.invalidateQueries({ queryKey: notificationsKey });
    },
  });

  const present = status.data?.Present ?? false;

  return (
    <Card>
      <CardHeader>
        <CardTitle className="text-sm">Project settings file</CardTitle>
        <CardDescription>
          Locafy keeps this project's settings in its own database. Add an override file only when
          you want to change them from inside the project folder.
        </CardDescription>
      </CardHeader>
      <CardContent className="space-y-3">
        <div className="flex items-start justify-between gap-4 rounded-lg border border-border p-4">
          <div className="min-w-0 flex-1 space-y-1">
            <p className="text-sm font-medium">Override settings from locafy.project.json</p>
            <p className="text-xs text-muted-foreground">
              While the file exists, its name and description replace the stored values. Nothing is
              written into the folder until you turn this on, and turning it off removes the file.
            </p>
          </div>
          <Switch
            aria-label="Override settings from locafy.project.json"
            checked={present}
            disabled={status.isPending || toggle.isPending}
            onCheckedChange={(next) => toggle.mutate(next)}
          />
        </div>

        {present && status.data && (
          <p className="break-all font-mono text-xs text-muted-foreground">{status.data.Path}</p>
        )}

        {(status.error ?? toggle.error) && (
          <p role="alert" className="text-xs text-destructive">
            {String(status.error ?? toggle.error)}
          </p>
        )}
      </CardContent>
    </Card>
  );
}

export function ProjectSettingsTab() {
  const project = useOutletContext<Project>();
  const [name, setName] = useState(project.Name);
  const [description, setDescription] = useState(project.Description ?? "");

  return (
    <SectionWrap>
      {/* Basic info */}
      <Card>
        <CardHeader>
          <CardTitle className="text-sm">Project details</CardTitle>
        </CardHeader>
        <CardContent className="space-y-4">
          <div className="space-y-1.5">
            <Label className="text-xs">Project name</Label>
            <Input
              value={name}
              onChange={(e) => setName(e.target.value)}
              className="max-w-sm"
            />
          </div>
          <div className="space-y-1.5">
            <Label className="text-xs">Description</Label>
            <Input
              value={description}
              onChange={(e) => setDescription(e.target.value)}
              placeholder="Optional short description"
              className="max-w-sm"
            />
          </div>
          <div className="space-y-1.5">
            <Label className="text-xs text-muted-foreground">Root directory</Label>
            <Input
              value={project.RootPath}
              readOnly
              className="max-w-sm font-mono text-xs text-muted-foreground"
            />
          </div>
          <div className="grid grid-cols-2 gap-4 max-w-sm">
            <div>
              <Label className="text-xs text-muted-foreground">Kind</Label>
              <p className="mt-0.5 text-sm capitalize">{project.Kind}</p>
            </div>
            <div>
              <Label className="text-xs text-muted-foreground">Created</Label>
              <p className="mt-0.5 text-xs">{formatDate(project.CreatedAt)}</p>
            </div>
          </div>
          <Button size="sm">Save changes</Button>
        </CardContent>
      </Card>

      <OverrideCard project={project} />

      {/* Danger zone */}
      <Card className="border-destructive/30">
        <CardHeader>
          <CardTitle className="flex items-center gap-2 text-sm text-destructive">
            <AlertTriangle className="size-4" />
            Danger zone
          </CardTitle>
          <CardDescription>
            These actions cannot be undone from within Locafy.
          </CardDescription>
        </CardHeader>
        <CardContent className="space-y-4">
          <div className="flex flex-wrap items-start justify-between gap-4 rounded-lg border border-destructive/20 bg-destructive/5 p-4">
            <div className="space-y-1">
              <p className="text-sm font-medium">Remove project from Locafy</p>
              <p className="text-xs text-muted-foreground">
                Removes <strong className="text-foreground">{project.Name}</strong> from Locafy's
                list. The folder and all its files are <strong className="text-foreground">never
                deleted</strong> — only the Locafy record is removed. Services and runtimes for
                this project are stopped first.
              </p>
            </div>
            <Button
              variant="destructive"
              size="sm"
              className="shrink-0"
            >
              <Trash2 className="mr-1.5 size-3.5" />
              Remove from Locafy
            </Button>
          </div>
        </CardContent>
      </Card>
    </SectionWrap>
  );
}

