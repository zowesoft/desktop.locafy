import { useEffect, useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useOutletContext } from "react-router-dom";
import { Events } from "@wailsio/runtime";

import * as ApplicationsService from "../../bindings/locafy.dev/desktop/internal/applications/service";
import * as RuntimesService from "../../bindings/locafy.dev/desktop/internal/runtimes/service";
import type {
  Application,
  CreateInput,
  Detection,
} from "../../bindings/locafy.dev/desktop/internal/applications/models";
import type { Project } from "../../bindings/locafy.dev/desktop/internal/projects/models";
import { ScaffoldForm } from "@/components/scaffold-form";
import { ScaffoldHistoryDialog } from "@/components/scaffold-history";
import { notificationsKey } from "@/components/top-bar-status";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { useRuntimeCatalog } from "@/lib/runtimes-query";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog";

const applicationsKey = (projectID: string) => ["applications", projectID] as const;
const detectionKey = (projectID: string) => ["applications", projectID, "detect"] as const;

/* The stored status is a process state; the badge spells it out for the
 * operator instead of showing the column value. */
const statusLabels: Record<string, string> = {
  starting: "Starting",
  running: "Running",
  stopping: "Stopping",
  error: "Failed",
};

const statusLabel = (status: string) => statusLabels[status] ?? "Stopped";

type LifecycleAction = "start" | "stop" | "restart";

/* A draft is what the operator is looking at before it becomes a record: the
 * proposal's fields, freely editable, and nothing saved. */
type Draft = {
  name: string;
  directory: string;
  language: string;
  framework: string;
  marker: string;
  startCommand: string;
  stopCommand: string;
  detected: boolean;
};

const emptyDraft: Draft = {
  name: "",
  directory: "",
  language: "",
  framework: "",
  marker: "",
  startCommand: "",
  stopCommand: "",
  detected: false,
};

function draftFromDetection(detection: Detection): Draft {
  return {
    name: detection.Name,
    directory: detection.Directory,
    language: detection.Language,
    framework: detection.Framework,
    marker: detection.Marker,
    startCommand: detection.StartCommand,
    stopCommand: "",
    detected: true,
  };
}

function inputFor(draft: Draft): CreateInput {
  return {
    Name: draft.name.trim(),
    Directory: draft.directory.trim(),
    Language: draft.language.trim(),
    Framework: draft.framework.trim(),
    Marker: draft.detected ? draft.marker : "",
    StartCommand: draft.startCommand.trim(),
    StopCommand: draft.stopCommand.trim(),
    Source: draft.detected ? "detected" : "manual",
    ScaffoldRecipe: "",
    ScaffoldOptions: "",
  };
}

/*
 * The project's applications: what runs, where, and what has to run first.
 * Detection proposes records from the folders; only a confirmed draft is saved,
 * and no command runs from this screen.
 */
export function ApplicationsSection() {
  const project = useOutletContext<Project>();
  const queryClient = useQueryClient();
  const [adding, setAdding] = useState(false);
  const [scaffolding, setScaffolding] = useState(false);
  const [historyOpen, setHistoryOpen] = useState(false);
  const [editingDependencies, setEditingDependencies] = useState<Application | null>(null);
  const [editingRuntime, setEditingRuntime] = useState<Application | null>(null);
  const [editing, setEditing] = useState<Application | null>(null);
  const [removing, setRemoving] = useState<Application | null>(null);
  // Output arrives as events and stays here while the screen is open; the
  // supervisor keeps only the live process's buffer.
  const [output, setOutput] = useState<Record<string, string[]>>({});

  const applications = useQuery({
    queryKey: applicationsKey(project.ID),
    queryFn: async () => (await ApplicationsService.List(project.ID)) ?? [],
  });

  useEffect(() => {
    const offOutput = Events.On("application:output", (event) => {
      const data = event.data as { applicationId?: string; line?: string };
      if (!data.applicationId || typeof data.line !== "string") return;
      setOutput((current) => ({
        ...current,
        [data.applicationId!]: [...(current[data.applicationId!] ?? []), data.line as string].slice(-300),
      }));
    });
    // Process, port and health changes all change what the card shows, so
    // they share one refresh.
    const offChanges = ["application:state", "application:ports", "application:health"].map((name) =>
      Events.On(name, (event) => {
        const data = event.data as { applicationId?: string };
        if (!data.applicationId) return;
        void queryClient.invalidateQueries({ queryKey: ["applications"] });
        if (name === "application:state") {
          void queryClient.invalidateQueries({ queryKey: notificationsKey });
        }
      }),
    );
    return () => {
      offOutput();
      offChanges.forEach((off) => off());
    };
  }, [queryClient]);

  const refresh = () => {
    void queryClient.invalidateQueries({ queryKey: applicationsKey(project.ID) });
    void queryClient.invalidateQueries({ queryKey: notificationsKey });
  };

  const entries = applications.data ?? [];

  const lifecycle = useMutation({
    mutationFn: async ({ id, action }: { id: string; action: LifecycleAction }) => {
      if (action === "start") return ApplicationsService.Start(id);
      if (action === "stop") return ApplicationsService.Stop(id);
      return ApplicationsService.Restart(id);
    },
    onMutate: ({ id, action }) => {
      if (action !== "stop") {
        setOutput((current) => ({ ...current, [id]: [] }));
      }
    },
    onSettled: () => {
      void queryClient.invalidateQueries({ queryKey: applicationsKey(project.ID) });
      void queryClient.invalidateQueries({ queryKey: notificationsKey });
    },
  });

  return (
    <div className="mx-auto w-full max-w-4xl space-y-4 px-6 py-6">
      <div className="flex flex-wrap items-start justify-between gap-3">
        <div className="space-y-1">
          <h2 className="text-lg font-medium">Applications</h2>
          <p className="max-w-xl text-sm text-muted-foreground">
            What runs in this project. Locafy proposes applications it finds in the folders; nothing
            is saved or started until you confirm it.
          </p>
        </div>
        <div className="flex flex-wrap gap-2">
          <Button variant="outline" onClick={() => setAdding(true)}>
            Add existing
          </Button>
          <Button variant="outline" onClick={() => setHistoryOpen(true)}>
            History
          </Button>
          <Button onClick={() => setScaffolding(true)}>New application</Button>
        </div>
      </div>

      {applications.isPending ? (
        <p className="text-sm text-muted-foreground">Loading applications…</p>
      ) : applications.isError ? (
        <p role="alert" className="text-sm text-destructive">
          Could not read applications: {String(applications.error)}
        </p>
      ) : entries.length === 0 ? (
        <div className="rounded-xl border border-dashed border-border px-6 py-10 text-center">
          <p className="text-sm font-medium">No applications yet</p>
          <p className="mx-auto mt-1 max-w-md text-sm text-muted-foreground">
            Add one by hand, or let Locafy read the project's folders and propose the applications it
            recognizes.
          </p>
        </div>
      ) : (
        <ul className="space-y-3">
          {entries.map((app) => {
            const dependencies = (app.DependsOn ?? [])
              .map((id) => entries.find((candidate) => candidate.ID === id)?.Name)
              .filter((name): name is string => Boolean(name));

            return (
              <li
                key={app.ID}
                className="rounded-xl border border-border bg-card px-4 py-3 text-sm"
              >
                <div className="flex flex-wrap items-center gap-2">
                  <span className="font-medium">{app.Name}</span>
                  {app.Language && <Badge variant="secondary">{app.Language}</Badge>}
                  {app.Framework && <Badge variant="outline">{app.Framework}</Badge>}
                  <Badge variant="outline">{app.Source === "detected" ? "Detected" : "Added"}</Badge>
                  {app.Health === "healthy" && <Badge variant="secondary">Answering</Badge>}
                  {app.Health === "unhealthy" && <Badge variant="destructive">Not answering</Badge>}
                  <Badge
                    variant={app.Status === "error" ? "destructive" : "secondary"}
                    className="ml-auto"
                  >
                    {statusLabel(app.Status)}
                  </Badge>
                </div>

                {app.HealthDetail && (
                  <p
                    className={
                      app.Health === "unhealthy"
                        ? "mt-1 text-xs text-destructive"
                        : "mt-1 text-xs text-muted-foreground"
                    }
                  >
                    {app.HealthDetail}
                  </p>
                )}

                {app.PortConflict && (
                  <p
                    role="alert"
                    className="mt-2 rounded-lg border border-amber-500/40 bg-amber-500/10 px-2 py-1.5 text-xs text-amber-200"
                  >
                    {app.PortConflict}
                  </p>
                )}

                {(app.Error || app.ExitCode != null) && (
                  <p
                    className={
                      app.Status === "error"
                        ? "mt-2 text-xs text-destructive"
                        : "mt-2 text-xs text-muted-foreground"
                    }
                  >
                    {app.Error}
                    {app.ExitCode != null && (
                      <span className={app.Error ? " ml-1" : ""}>Exit code {app.ExitCode}.</span>
                    )}
                  </p>
                )}

                <dl className="mt-2 grid gap-1.5 text-xs sm:grid-cols-[7rem_1fr]">
                  <dt className="text-muted-foreground">Folder</dt>
                  <dd className="break-all font-mono">{app.Directory}</dd>
                  <dt className="text-muted-foreground">Start</dt>
                  <dd className="break-all font-mono">
                    {app.StartCommand || "— none recorded —"}
                  </dd>
                  {app.Port != null && (
                    <>
                      <dt className="text-muted-foreground">Port</dt>
                      <dd className="font-mono">{app.Port}</dd>
                    </>
                  )}
                  <dt className="text-muted-foreground">Needs first</dt>
                  <dd>
                    {dependencies.length > 0 ? (
                      dependencies.join(", ")
                    ) : (
                      <span className="text-muted-foreground">Nothing</span>
                    )}
                  </dd>
                  <dt className="text-muted-foreground">Runtime</dt>
                  <dd>
                    {app.RuntimeID ? (
                      <span className="break-all font-mono">{app.RuntimeID.split("@")[1]}</span>
                    ) : (
                      <span className="text-muted-foreground">Machine default</span>
                    )}
                  </dd>
                </dl>

                <div className="mt-3 flex flex-wrap gap-2">
                  <Button
                    size="sm"
                    aria-label={`Start ${app.Name}`}
                    disabled={
                      lifecycle.isPending || app.Status === "running" || app.Status === "starting"
                    }
                    onClick={() => lifecycle.mutate({ id: app.ID, action: "start" })}
                  >
                    Start
                  </Button>
                  <Button
                    variant="outline"
                    size="sm"
                    aria-label={`Stop ${app.Name}`}
                    disabled={
                      lifecycle.isPending || (app.Status !== "running" && app.Status !== "starting")
                    }
                    onClick={() => lifecycle.mutate({ id: app.ID, action: "stop" })}
                  >
                    Stop
                  </Button>
                  <Button
                    variant="outline"
                    size="sm"
                    aria-label={`Restart ${app.Name}`}
                    disabled={lifecycle.isPending || app.Status === "stopping"}
                    onClick={() => lifecycle.mutate({ id: app.ID, action: "restart" })}
                  >
                    Restart
                  </Button>
                  <Button
                    variant="outline"
                    size="sm"
                    aria-label={`Edit dependencies of ${app.Name}`}
                    onClick={() => setEditingDependencies(app)}
                  >
                    Dependencies
                  </Button>
                  <Button
                    variant="outline"
                    size="sm"
                    aria-label={`Edit ${app.Name}`}
                    onClick={() => setEditing(app)}
                  >
                    Edit
                  </Button>
                  <Button
                    variant="outline"
                    size="sm"
                    className="text-destructive hover:text-destructive"
                    aria-label={`Delete ${app.Name}`}
                    disabled={app.Status === "running" || app.Status === "starting"}
                    onClick={() => setRemoving(app)}
                  >
                    Delete
                  </Button>
                  <Button
                    variant="outline"
                    size="sm"
                    aria-label={`Choose the runtime of ${app.Name}`}
                    onClick={() => setEditingRuntime(app)}
                  >
                    Runtime
                  </Button>
                </div>

                {lifecycle.error && lifecycle.variables?.id === app.ID && !app.PortConflict && (
                  <p role="alert" className="mt-2 text-xs text-destructive">
                    {String(lifecycle.error)}
                  </p>
                )}

                {(output[app.ID] ?? []).length > 0 && (
                  <pre
                    aria-label={`Output of ${app.Name}`}
                    className="mt-3 max-h-40 overflow-auto whitespace-pre-wrap break-all rounded-lg bg-black/40 p-2 font-mono text-[11px] text-foreground"
                  >
                    {(output[app.ID] ?? []).slice(-60).join("\n")}
                  </pre>
                )}
              </li>
            );
          })}
        </ul>
      )}

      <Dialog open={scaffolding} onOpenChange={(next) => !next && setScaffolding(false)}>
        <DialogContent className="sm:max-w-xl">
          <DialogHeader>
            <DialogTitle>New application from a framework</DialogTitle>
            <DialogDescription>
              The framework's installer runs in a new folder inside this project, and the application
              is recorded only after its files exist.
            </DialogDescription>
          </DialogHeader>
          <div className="mt-4 max-h-[60vh] overflow-y-auto pr-1">
            <ScaffoldForm
              mode="application"
              projectID={project.ID}
              onDone={() => {
                setScaffolding(false);
                refresh();
              }}
              onCancel={() => setScaffolding(false)}
            />
          </div>
        </DialogContent>
      </Dialog>

      <ScaffoldHistoryDialog open={historyOpen} onClose={() => setHistoryOpen(false)} />

      <AddApplicationDialog
        project={project}
        open={adding}
        onClose={() => setAdding(false)}
        onSaved={() => {
          setAdding(false);
          refresh();
        }}
      />

      {editingDependencies && (
        <DependenciesDialog
          app={editingDependencies}
          applications={entries}
          onClose={() => setEditingDependencies(null)}
          onSaved={() => {
            setEditingDependencies(null);
            refresh();
          }}
        />
      )}

      {editingRuntime && (
        <RuntimeDialog
          app={editingRuntime}
          onClose={() => setEditingRuntime(null)}
          onSaved={() => {
            setEditingRuntime(null);
            refresh();
          }}
        />
      )}

      {editing && (
        <EditDialog
          app={editing}
          onClose={() => setEditing(null)}
          onSaved={() => {
            setEditing(null);
            refresh();
          }}
        />
      )}

      {removing && (
        <RemoveDialog
          app={removing}
          onClose={() => setRemoving(null)}
          onSaved={() => {
            setRemoving(null);
            refresh();
          }}
        />
      )}
    </div>
  );
}

function AddApplicationDialog({
  project,
  open,
  onClose,
  onSaved,
}: {
  project: Project;
  open: boolean;
  onClose: () => void;
  onSaved: () => void;
}) {
  const [draft, setDraft] = useState<Draft>(emptyDraft);

  const detections = useQuery({
    queryKey: detectionKey(project.ID),
    queryFn: async () => (await ApplicationsService.Detect(project.ID)) ?? [],
    enabled: open,
  });

  // Each opening starts from the first proposal, or from nothing when the files
  // suggest no application at all.
  useEffect(() => {
    if (!open) return;
    setDraft(emptyDraft);
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [open]);

  useEffect(() => {
    if (!open || !detections.isSuccess) return;
    const first = detections.data?.[0];
    if (first) setDraft(draftFromDetection(first));
    // Only when detection answers: editing must not be undone by a refetch.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [open, detections.isSuccess, detections.data]);

  const create = useMutation({
    mutationFn: (input: CreateInput) => ApplicationsService.Create(project.ID, input),
    onSuccess: onSaved,
  });

  const proposals = detections.data ?? [];
  const canSubmit = draft.name.trim() !== "" && draft.directory.trim() !== "" && !create.isPending;

  const update = (field: keyof Draft, value: string) =>
    setDraft((current) => ({ ...current, [field]: value }));

  return (
    <Dialog open={open} onOpenChange={(next) => !next && onClose()}>
      <DialogContent className="sm:max-w-lg">
        <form
          onSubmit={(event) => {
            event.preventDefault();
            if (canSubmit) create.mutate(inputFor(draft));
          }}
        >
          <DialogHeader>
            <DialogTitle>Add an application</DialogTitle>
            <DialogDescription>
              Locafy read the project's folders. Choose a proposal and change anything that is
              wrong, or add one by hand. Nothing is saved until you confirm.
            </DialogDescription>
          </DialogHeader>

          <div className="mt-4 space-y-3">
            <div className="space-y-1.5">
              <span className="text-xs font-medium text-muted-foreground">Detected in the folders</span>
              {detections.isPending ? (
                <p className="text-xs text-muted-foreground">Reading the project's folders…</p>
              ) : detections.isError ? (
                <p role="alert" className="text-xs text-destructive">
                  Could not read the folders: {String(detections.error)}
                </p>
              ) : proposals.length === 0 ? (
                <p className="text-xs text-muted-foreground">
                  Nothing recognizable was found. Add the application by hand below.
                </p>
              ) : (
                <ul className="space-y-1.5">
                  {proposals.map((detection) => {
                    const chosen = draft.detected && draft.directory === detection.Directory;
                    return (
                      <li key={`${detection.Directory}:${detection.Marker}`}>
                        <button
                          type="button"
                          aria-pressed={chosen}
                          aria-label={`Use the ${detection.Name} proposal`}
                          onClick={() => setDraft(draftFromDetection(detection))}
                          className={
                            "flex w-full flex-wrap items-center gap-2 rounded-lg border px-3 py-2 text-left text-xs " +
                            (chosen
                              ? "border-primary bg-primary/10 text-foreground"
                              : "border-border hover:bg-muted/50")
                          }
                        >
                          <span className="font-medium">{detection.Name}</span>
                          <span className="font-mono text-muted-foreground">{detection.Directory}</span>
                          <span className="text-muted-foreground">{detection.Marker}</span>
                          <span className="ml-auto flex gap-1.5">
                            {detection.Language && <Badge variant="secondary">{detection.Language}</Badge>}
                            {detection.Framework && <Badge variant="outline">{detection.Framework}</Badge>}
                          </span>
                        </button>
                      </li>
                    );
                  })}
                </ul>
              )}
            </div>

            <div className="grid gap-2 sm:grid-cols-2">
              <label className="space-y-1">
                <span className="text-xs font-medium text-muted-foreground">Name</span>
                <input
                  aria-label="Application name"
                  className="h-8 w-full rounded-lg border border-border bg-background px-2 text-sm outline-none focus-visible:border-ring"
                  value={draft.name}
                  onChange={(event) => update("name", event.target.value)}
                />
              </label>
              <label className="space-y-1">
                <span className="text-xs font-medium text-muted-foreground">
                  Folder inside the project
                </span>
                <input
                  aria-label="Application folder"
                  className="h-8 w-full rounded-lg border border-border bg-background px-2 font-mono text-sm outline-none focus-visible:border-ring"
                  placeholder=". or apps/web"
                  value={draft.directory}
                  onChange={(event) =>
                    // Typing a folder by hand makes this a manual record: the
                    // marker described the folder detection proposed, not this one.
                    setDraft((current) => ({
                      ...current,
                      directory: event.target.value,
                      detected: current.detected && event.target.value === current.directory,
                    }))
                  }
                />
              </label>
              <label className="space-y-1">
                <span className="text-xs font-medium text-muted-foreground">Language</span>
                <input
                  aria-label="Language"
                  className="h-8 w-full rounded-lg border border-border bg-background px-2 text-sm outline-none focus-visible:border-ring"
                  placeholder="TypeScript"
                  value={draft.language}
                  onChange={(event) => update("language", event.target.value)}
                />
              </label>
              <label className="space-y-1">
                <span className="text-xs font-medium text-muted-foreground">Framework</span>
                <input
                  aria-label="Framework"
                  className="h-8 w-full rounded-lg border border-border bg-background px-2 text-sm outline-none focus-visible:border-ring"
                  placeholder="Next.js"
                  value={draft.framework}
                  onChange={(event) => update("framework", event.target.value)}
                />
              </label>
              <label className="space-y-1 sm:col-span-2">
                <span className="text-xs font-medium text-muted-foreground">Start command</span>
                <input
                  aria-label="Start command"
                  className="h-8 w-full rounded-lg border border-border bg-background px-2 font-mono text-sm outline-none focus-visible:border-ring"
                  placeholder="npm run dev"
                  value={draft.startCommand}
                  onChange={(event) => update("startCommand", event.target.value)}
                />
              </label>
              <label className="space-y-1 sm:col-span-2">
                <span className="text-xs font-medium text-muted-foreground">Stop command</span>
                <input
                  aria-label="Stop command"
                  className="h-8 w-full rounded-lg border border-border bg-background px-2 font-mono text-sm outline-none focus-visible:border-ring"
                  placeholder="Optional"
                  value={draft.stopCommand}
                  onChange={(event) => update("stopCommand", event.target.value)}
                />
              </label>
            </div>

            {create.error && (
              <p role="alert" className="text-sm text-destructive">
                Could not add the application: {String(create.error)}
              </p>
            )}
          </div>

          <DialogFooter className="mt-5">
            <Button type="button" variant="outline" onClick={onClose}>
              Cancel
            </Button>
            <Button type="submit" disabled={!canSubmit}>
              {create.isPending ? "Adding…" : "Add"}
            </Button>
          </DialogFooter>
        </form>
      </DialogContent>
    </Dialog>
  );
}

function DependenciesDialog({
  app,
  applications,
  onClose,
  onSaved,
}: {
  app: Application;
  applications: Application[];
  onClose: () => void;
  onSaved: () => void;
}) {
  const [selected, setSelected] = useState<ReadonlySet<string>>(
    () => new Set(app.DependsOn ?? []),
  );

  const others = applications.filter((candidate) => candidate.ID !== app.ID);

  const save = useMutation({
    // The service validates the graph before writing; a cycle comes back as an
    // error and leaves the stored edges alone.
    mutationFn: () => ApplicationsService.SetDependencies(app.ID, [...selected]),
    onSuccess: onSaved,
  });

  const toggle = (id: string) =>
    setSelected((current) => {
      const next = new Set(current);
      if (next.has(id)) {
        next.delete(id);
      } else {
        next.add(id);
      }
      return next;
    });

  return (
    <Dialog open onOpenChange={(next) => !next && onClose()}>
      <DialogContent>
        <DialogHeader>
          <DialogTitle>What {app.Name} needs first</DialogTitle>
          <DialogDescription>
            The selected applications are started before {app.Name}. Locafy refuses a choice that
            would make them wait on each other.
          </DialogDescription>
        </DialogHeader>

        <div className="mt-4 space-y-2">
          {others.length === 0 ? (
            <p className="text-sm text-muted-foreground">
              This is the project's only application, so it has nothing to depend on.
            </p>
          ) : (
            others.map((candidate) => (
              <label key={candidate.ID} className="flex items-start gap-2 text-sm">
                <input
                  type="checkbox"
                  className="mt-1 size-4 accent-primary"
                  aria-label={`Depend on ${candidate.Name}`}
                  checked={selected.has(candidate.ID)}
                  disabled={save.isPending}
                  onChange={() => toggle(candidate.ID)}
                />
                <span className="min-w-0">
                  <span className="block">{candidate.Name}</span>
                  <span className="block truncate font-mono text-xs text-muted-foreground">
                    {candidate.Directory}
                  </span>
                </span>
              </label>
            ))
          )}

          {save.error && (
            <p role="alert" className="text-sm text-destructive">
              Could not save the dependencies: {String(save.error)}
            </p>
          )}
        </div>

        <DialogFooter className="mt-5">
          <Button type="button" variant="outline" onClick={onClose}>
            Cancel
          </Button>
          <Button type="button" disabled={save.isPending} onClick={() => save.mutate()}>
            {save.isPending ? "Saving…" : "Save dependencies"}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}

function RuntimeDialog({
  app,
  onClose,
  onSaved,
}: {
  app: Application;
  onClose: () => void;
  onSaved: () => void;
}) {
  const catalog = useRuntimeCatalog();

  // The application's language names a runtime kind; the mapping lives in the
  // engine so the picker and the start agree on it.
  const kind = useQuery({
    queryKey: ["runtimes", "kind", app.Language],
    queryFn: () => RuntimesService.KindFor(app.Language),
    enabled: app.Language !== "",
  });

  const save = useMutation({
    // The service refuses an id whose file is gone, so a stale list cannot
    // store an assignment the next start would fail on.
    mutationFn: (runtimeID: string) => ApplicationsService.SetRuntime(app.ID, runtimeID),
    onSuccess: onSaved,
  });

  const entries = catalog.data ?? [];
  // A language that is not recorded cannot name a kind, so every kind's
  // copies are offered, grouped, instead of nothing.
  const grouped = kind.data
    ? [{
        label: app.Language,
        copies: entries.find((entry) => entry.kind.id === kind.data)?.copies ?? [],
      }]
    : entries.map((entry) => ({ label: entry.kind.label, copies: entry.copies ?? [] }));
  const totalCopies = grouped.reduce((count, group) => count + group.copies.length, 0);

  return (
    <Dialog open onOpenChange={(next) => !next && onClose()}>
      <DialogContent>
        <DialogHeader>
          <DialogTitle>Which {app.Language || "runtime"} runs {app.Name}</DialogTitle>
          <DialogDescription>
            The chosen copy's folder is placed ahead of the machine's PATH when {app.Name} starts.
            Leave it on the machine default to keep the PATH order.
          </DialogDescription>
        </DialogHeader>

        <div className="mt-4 max-h-[50vh] space-y-2 overflow-y-auto pr-1">
          {catalog.isPending ? (
            <p className="text-sm text-muted-foreground">Reading the machine…</p>
          ) : catalog.isError ? (
            <p role="alert" className="text-sm text-destructive">
              Could not read the runtimes: {String(catalog.error)}
            </p>
          ) : (
            <>
              <label className="flex items-start gap-2 text-sm">
                <input
                  type="radio"
                  name="runtime"
                  className="mt-1 size-4 accent-primary"
                  aria-label="Machine default"
                  checked={app.RuntimeID === ""}
                  disabled={save.isPending}
                  onChange={() => save.mutate("")}
                />
                <span>
                  <span className="block">Machine default</span>
                  <span className="block text-xs text-muted-foreground">
                    Whichever copy PATH finds first
                  </span>
                </span>
              </label>
              {totalCopies === 0 ? (
                <p className="text-xs text-muted-foreground">
                  No {app.Language || "runtime"} copy is installed on this machine.
                </p>
              ) : (
                grouped.map((group) => (
                  <div key={group.label}>
                    {!kind.data && (
                      <p className="mb-1 mt-2 text-xs font-medium text-muted-foreground">{group.label}</p>
                    )}
                    {group.copies.map((copy) => (
                      <label key={copy.id} className="flex items-start gap-2 text-sm">
                        <input
                          type="radio"
                          name="runtime"
                          className="mt-1 size-4 accent-primary"
                          aria-label={copy.id}
                          checked={app.RuntimeID === copy.id}
                          disabled={save.isPending}
                          onChange={() => save.mutate(copy.id)}
                        />
                        <span className="min-w-0">
                          <span className="block font-mono text-xs">
                            {copy.version || "unknown version"}
                          </span>
                          <span className="block truncate font-mono text-xs text-muted-foreground">
                            {copy.path}
                          </span>
                        </span>
                      </label>
                    ))}
                  </div>
                ))
              )}
            </>
          )}

          {save.error && (
            <p role="alert" className="text-sm text-destructive">
              Could not save the runtime: {String(save.error)}
            </p>
          )}
        </div>

        <DialogFooter className="mt-5">
          <Button type="button" variant="outline" onClick={onClose}>
            Close
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}

function EditDialog({
  app,
  onClose,
  onSaved,
}: {
  app: Application;
  onClose: () => void;
  onSaved: () => void;
}) {
  const [name, setName] = useState(app.Name);
  const [directory, setDirectory] = useState(app.Directory);
  const [language, setLanguage] = useState(app.Language);
  const [framework, setFramework] = useState(app.Framework);
  const [marker, setMarker] = useState(app.Marker);
  const [startCommand, setStartCommand] = useState(app.StartCommand);
  const [stopCommand, setStopCommand] = useState(app.StopCommand);

  const save = useMutation({
    // The engine re-validates the folder inside the project and refuses a
    // running application, so the record never outlives the process it
    // describes.
    mutationFn: () =>
      ApplicationsService.Update(app.ID, {
        Name: name,
        Directory: directory,
        Language: language,
        Framework: framework,
        Marker: marker,
        StartCommand: startCommand,
        StopCommand: stopCommand,
      }),
    onSuccess: onSaved,
  });

  const field = "h-8 w-full rounded-lg border border-border bg-background px-2 text-sm outline-none focus-visible:border-ring";

  return (
    <Dialog open onOpenChange={(next) => !next && onClose()}>
      <DialogContent>
        <DialogHeader>
          <DialogTitle>Edit {app.Name}</DialogTitle>
          <DialogDescription>
            The folder is re-checked inside the project, and the start command is what the next
            start runs. A running application has to be stopped first.
          </DialogDescription>
        </DialogHeader>

        <div className="mt-4 grid gap-3 sm:grid-cols-2">
          <label className="space-y-1">
            <span className="text-xs font-medium text-muted-foreground">Name</span>
            <input
              aria-label="Application name"
              className={field}
              value={name}
              onChange={(event) => setName(event.target.value)}
            />
          </label>
          <label className="space-y-1">
            <span className="text-xs font-medium text-muted-foreground">Folder in the project</span>
            <input
              aria-label="Application folder"
              className={`${field} font-mono`}
              placeholder=". or apps/web"
              value={directory}
              onChange={(event) => setDirectory(event.target.value)}
            />
          </label>
          <label className="space-y-1">
            <span className="text-xs font-medium text-muted-foreground">Language</span>
            <input
              aria-label="Language"
              className={field}
              placeholder="TypeScript"
              value={language}
              onChange={(event) => setLanguage(event.target.value)}
            />
          </label>
          <label className="space-y-1">
            <span className="text-xs font-medium text-muted-foreground">Framework</span>
            <input
              aria-label="Framework"
              className={field}
              placeholder="Next.js"
              value={framework}
              onChange={(event) => setFramework(event.target.value)}
            />
          </label>
          <label className="space-y-1">
            <span className="text-xs font-medium text-muted-foreground">Marker file</span>
            <input
              aria-label="Marker file"
              className={`${field} font-mono`}
              placeholder="package.json"
              value={marker}
              onChange={(event) => setMarker(event.target.value)}
            />
          </label>
          <label className="space-y-1 sm:col-span-2">
            <span className="text-xs font-medium text-muted-foreground">Start command</span>
            <input
              aria-label="Start command"
              className={`${field} font-mono`}
              placeholder="npm run dev"
              value={startCommand}
              onChange={(event) => setStartCommand(event.target.value)}
            />
          </label>
          <label className="space-y-1 sm:col-span-2">
            <span className="text-xs font-medium text-muted-foreground">Stop command</span>
            <input
              aria-label="Stop command"
              className={`${field} font-mono`}
              placeholder="Optional"
              value={stopCommand}
              onChange={(event) => setStopCommand(event.target.value)}
            />
          </label>
        </div>

        {save.error && (
          <p role="alert" className="mt-3 text-sm text-destructive">
            Could not save the changes: {String(save.error)}
          </p>
        )}

        <DialogFooter className="mt-5">
          <Button type="button" variant="outline" onClick={onClose}>
            Cancel
          </Button>
          <Button type="button" disabled={save.isPending} onClick={() => save.mutate()}>
            {save.isPending ? "Saving…" : "Save changes"}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}

function RemoveDialog({
  app,
  onClose,
  onSaved,
}: {
  app: Application;
  onClose: () => void;
  onSaved: () => void;
}) {
  const remove = useMutation({
    // Deleting takes the record and its dependency links out of Locafy. The
    // engine stops the application first, and its folder is never touched.
    mutationFn: () => ApplicationsService.Remove(app.ID),
    onSuccess: onSaved,
  });

  return (
    <Dialog open onOpenChange={(next) => !next && onClose()}>
      <DialogContent>
        <DialogHeader>
          <DialogTitle>Delete {app.Name}?</DialogTitle>
          <DialogDescription>
            The application's Locafy record and its dependency links go away, and it is stopped
            first if it runs. Its files stay exactly as they are in {" "}
            <span className="font-mono text-foreground">{app.Directory}</span>.
          </DialogDescription>
        </DialogHeader>

        {remove.error && (
          <p role="alert" className="text-sm text-destructive">
            Could not delete the application: {String(remove.error)}
          </p>
        )}

        <DialogFooter className="mt-5">
          <Button type="button" variant="outline" onClick={onClose}>
            Cancel
          </Button>
          <Button
            type="button"
            variant="destructive"
            disabled={remove.isPending}
            onClick={() => remove.mutate()}
          >
            {remove.isPending ? "Deleting…" : "Delete"}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}
