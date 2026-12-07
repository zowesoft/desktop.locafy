import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { Events } from "@wailsio/runtime";
import { useEffect, useState } from "react";
import { ChevronDown, ChevronRight } from "lucide-react";

import * as DownloadsService from "../../bindings/locafy.dev/desktop/internal/downloads/service";
import type { Installable, Job, Update } from "../../bindings/locafy.dev/desktop/internal/downloads/models";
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
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Card, CardContent, CardHeader, CardTitle } from "@/components/ui/card";

const jobsKey = ["downloads"] as const;
const updatesKey = ["downloads", "updates"] as const;

/*
 * The machine's install jobs. The engine emits downloads:jobs for every row
 * change, so a running download's progress arrives instead of being polled.
 */
export function useInstallJobs() {
  const client = useQueryClient();
  useEffect(() => {
    const off = Events.On("downloads:jobs", () => {
      client.invalidateQueries({ queryKey: jobsKey });
      client.invalidateQueries({ queryKey: updatesKey });
    });
    return () => off();
    // The client is stable.
  }, [client]);

  return useQuery({
    queryKey: jobsKey,
    queryFn: async () => (await DownloadsService.List()) ?? [],
  });
}

/* The engine compares every managed copy on disk with the catalogue version,
 * so a version change in the catalogue shows up as an update by itself. */
function useUpdates() {
  return useQuery({
    queryKey: updatesKey,
    queryFn: async () => (await DownloadsService.Updates()) ?? [],
  });
}

/* The catalogue is static data: what this machine can install does not change
 * while the window is open. */
function useInstallables() {
  return useQuery({
    queryKey: ["downloads", "installables"] as const,
    queryFn: async () => (await DownloadsService.Installables()) ?? [],
    staleTime: Infinity,
  });
}

export function DownloadsScreen() {
  const jobs = useInstallJobs();
  const installables = useInstallables();
  const updates = useUpdates();
  const client = useQueryClient();
  const refresh = () => {
    client.invalidateQueries({ queryKey: jobsKey });
    client.invalidateQueries({ queryKey: updatesKey });
  };
  const updateByKind = new Map((updates.data ?? []).map((entry) => [entry.kind, entry]));
  const entries = jobs.data ?? [];
  // Engine installs share this history but are not managed runtimes: the
  // catalogue decides which rows can be retried or uninstalled from here.
  const managedKinds = new Set((installables.data ?? []).map((installable) => installable.kind));
  const running = entries.filter((job) => job.state === "running" || job.state === "queued");
  const finished = entries.filter((job) => job.state !== "running" && job.state !== "queued");

  // The folder an uninstall just deleted, so the screen can say where the
  // files went instead of leaving their absence unexplained.
  const [removed, setRemoved] = useState<{ label: string; path: string } | null>(null);

  const install = useMutation({
    mutationFn: (offer: { kind: string; version: string }) =>
      DownloadsService.InstallVersion(offer.kind, offer.version),
    onSuccess: refresh,
  });
  // Ask each vendor for its newest version once per screen visit. The engine
  // caches the answers and the check is bounded, so an offline machine just
  // keeps the versions this release knows.
  const checkLatest = useMutation({
    mutationFn: () => DownloadsService.CheckLatest(),
    onSuccess: refresh,
  });
  useEffect(() => {
    checkLatest.mutate();
    // Once, on open; the mutation object is not stable across renders.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, []);
  const unreachable = checkLatest.data?.failed ?? [];
  const uninstall = useMutation({
    mutationFn: (entry: Job) => DownloadsService.Uninstall(entry.id),
    onSuccess: (path, entry) => {
      setRemoved({ label: entry.label, path });
      refresh();
    },
  });
  const retry = useMutation({
    mutationFn: (id: string) => DownloadsService.Retry(id),
    onSuccess: refresh,
  });
  const cancel = useMutation({
    mutationFn: (id: string) => DownloadsService.Cancel(id),
    onSuccess: refresh,
  });
  const remove = useMutation({
    mutationFn: (id: string) => DownloadsService.Remove(id),
    onSuccess: refresh,
  });

  return (
    <div className="flex min-h-full flex-col">
      <div className="border-b border-border px-6 py-5">
        <h1 className="text-lg font-semibold tracking-tight">Downloads</h1>
        <p className="mt-0.5 text-xs text-muted-foreground">
          Runtimes and components Locafy installs itself — machine-scoped, no account
        </p>
      </div>

      <div className="flex-1 space-y-6 px-6 py-6">
        {jobs.isPending ? (
          <p className="text-sm text-muted-foreground">Reading the install jobs…</p>
        ) : jobs.isError ? (
          <p role="alert" className="text-sm text-destructive">
            Could not read the install jobs: {String(jobs.error)}
          </p>
        ) : (
          <>
            {removed && (
              <div role="status" className="rounded-xl border border-border bg-muted/40 px-4 py-3 text-sm">
                <span className="font-medium">Deleted {removed.label}.</span>{" "}
                The folder <span className="break-all font-mono text-[11px]">{removed.path}</span> and
                everything in it are gone from disk, and its history row was removed.
              </div>
            )}

            <section>
              <h2 className="mb-2 text-xs font-medium uppercase tracking-wide text-muted-foreground">
                Available to install
              </h2>
              {checkLatest.isPending && (
                <p className="mb-2 text-xs text-muted-foreground">Checking the vendors for newer versions…</p>
              )}
              {unreachable.length > 0 && (
                <p className="mb-2 text-xs text-muted-foreground">
                  Could not reach {unreachable.join(", ")}; those kinds show the version this release
                  knows.
                </p>
              )}
              {/* items-start keeps each card its own height: a grid row stretches
                  its items to the tallest one, which would leave a folded card
                  as tall as the card beside it. */}
              <div className="grid items-start gap-3 sm:grid-cols-2">
                {runtimeGroups(installables.data ?? []).map((group) => (
                  <RuntimeCard
                    key={group.kind}
                    group={group}
                    update={updateByKind.get(group.kind)}
                    onInstall={(version) => install.mutate({ kind: group.kind, version })}
                    busy={install.isPending}
                  />
                ))}
                {!(installables.data ?? []).length && (
                  <p className="text-sm text-muted-foreground">
                    The catalogue has nothing for this machine yet.
                  </p>
                )}
              </div>
              {install.error && (
                <p role="alert" className="mt-2 text-xs text-destructive">
                  {String(install.error)}
                </p>
              )}
              {updates.isError && (
                <p role="alert" className="mt-2 text-xs text-destructive">
                  Could not check the installed copies: {String(updates.error)}
                </p>
              )}
            </section>

            {running.length > 0 && (
              <FoldSection title="In progress">
                <ul className="space-y-3">
                  {running.map((job) => (
                    <li key={job.id}>
                      <JobRow job={job}>
                        <Button variant="outline" size="sm" onClick={() => cancel.mutate(job.id)}>
                          Cancel
                        </Button>
                      </JobRow>
                    </li>
                  ))}
                </ul>
              </FoldSection>
            )}

            {finished.length > 0 && (
              <FoldSection title="History">
                <ul className="space-y-3">
                  {finished.map((job) => {
                    const managed = managedKinds.has(job.kindId);
                    return (
                      <li key={job.id}>
                        <JobRow job={job}>
                          {!managed && (
                            <Button variant="ghost" size="sm" onClick={() => remove.mutate(job.id)}>
                              Remove
                            </Button>
                          )}
                          {managed && (job.state === "failed" || job.state === "cancelled") && (
                            <>
                              <Button variant="outline" size="sm" onClick={() => retry.mutate(job.id)}>
                                Retry
                              </Button>
                              <Button variant="ghost" size="sm" onClick={() => remove.mutate(job.id)}>
                                Remove
                              </Button>
                            </>
                          )}
                          {managed && job.state === "succeeded" && (
                            <UninstallButton
                              job={job}
                              busy={uninstall.isPending}
                              onConfirm={() => uninstall.mutate(job)}
                            />
                          )}
                        </JobRow>
                      </li>
                    );
                  })}
                </ul>
                {uninstall.isError && (
                  <p role="alert" className="mt-2 text-xs text-destructive">
                    {String(uninstall.error)}
                  </p>
                )}
              </FoldSection>
            )}

            {entries.length === 0 && (
              <p className="rounded-xl border border-dashed border-border px-6 py-10 text-center text-sm text-muted-foreground">
                Nothing has been installed yet. Install a runtime above and it appears in the
                Runtimes screen as Locafy-managed.
              </p>
            )}
          </>
        )}
      </div>
    </div>
  );
}

/*
 * The catalogue is read from the engine; no local cache beyond the query.
 */

/*
 * The catalogue lists every version of a runtime, so the screen groups it by
 * kind and shows one card per runtime: the newest version leads, and the older
 * lines a project may still pin sit under it, each installable on its own.
 */
type RuntimeGroup = { kind: string; versions: Installable[] };

function runtimeGroups(entries: Installable[]): RuntimeGroup[] {
  const groups: RuntimeGroup[] = [];
  for (const entry of entries) {
    const group = groups.find((candidate) => candidate.kind === entry.kind);
    if (group) group.versions.push(entry);
    else groups.push({ kind: entry.kind, versions: [entry] });
  }
  return groups;
}

const runtimeNames: Record<string, string> = {
  node: "Node.js",
  python: "Python",
  go: "Go",
  java: "Java",
  dotnet: ".NET SDK",
  php: "PHP",
};

function RuntimeCard({
  group,
  update,
  onInstall,
  busy,
}: {
  group: RuntimeGroup;
  update?: Update;
  onInstall: (version: string) => void;
  busy: boolean;
}) {
  // The card is driven by the engine's update check, never by the job list: a
  // finished job row outlives the folder it installed, so trusting it would
  // claim a runtime is installed after the folder was deleted outside Locafy.
  // No update entry yet means the check has not answered.
  const state = update?.state ?? "checking";
  const outdated = state === "update";
  const newest = group.versions[0];
  // The offered version is the newest one known: a vendor check can offer
  // something newer than this Locafy release ships.
  const offered = update?.latest ?? newest.version;
  const title = update?.label ?? newest.label;
  // The offered version's archive, not the catalogue's: they differ as soon as
  // a vendor check finds something newer.
  const archive = update?.url || newest.spec.url;
  const installed = update?.versions?.length
    ? update.versions
    : update?.installed
      ? [update.installed]
      : [];
  // The offered version leads; the catalogue's own ladder follows, newest
  // first, without repeating it.
  const versions = [offered, ...group.versions.map((entry) => entry.version).filter((version) => version !== offered)];
  const badge =
    state === "update"
      ? "Update available"
      : state === "ahead"
        ? "Newer than this release"
        : state === "current"
          ? "Installed"
          : state === "missing"
            ? "Not installed"
            : "Checking…";
  // Each card folds, so a long catalogue stays readable: the header keeps the
  // runtime's name, its offered version and its state while the versions, the
  // archive and the update note hide.
  const [open, setOpen] = useState(true);
  return (
    <Card>
      <CardHeader className="pb-2">
        <div className="flex items-center justify-between gap-2">
          <button
            type="button"
            aria-expanded={open}
            onClick={() => setOpen((value) => !value)}
            className="flex min-w-0 items-center gap-1.5 rounded-sm text-left hover:text-foreground"
          >
            {open ? (
              <ChevronDown aria-hidden className="size-3.5 shrink-0 text-muted-foreground" />
            ) : (
              <ChevronRight aria-hidden className="size-3.5 shrink-0 text-muted-foreground" />
            )}
            <CardTitle className="text-sm">{runtimeNames[group.kind] ?? group.kind}</CardTitle>
          </button>
          <Badge variant={state === "update" || state === "missing" ? "outline" : "secondary"}>{badge}</Badge>
        </div>
        <p className="truncate pl-5 text-[11px] text-muted-foreground">{title}</p>
      </CardHeader>
      {open && (
        <CardContent className="pt-0">
          <p className="mb-3 truncate font-mono text-[11px] text-muted-foreground" title={archive}>
            {archive}
          </p>
          <ul className="space-y-1.5">
            {versions.map((version) => {
              const isOffered = version === offered;
              const isInstalled = installed.includes(version);
              const label =
                !isOffered && isInstalled
                  ? "Installed"
                  : isOffered && outdated
                    ? `Update to ${version}`
                    : isInstalled
                      ? "Installed"
                      : `Install ${version}`;
              return (
                <li key={version} className="flex items-center gap-2">
                  <span className="font-mono text-xs">{version}</span>
                  {isOffered && <Badge variant="outline">Newest</Badge>}
                  <Button
                    className="ml-auto"
                    variant={isOffered && outdated ? "default" : "outline"}
                    size="sm"
                    disabled={busy || state === "checking" || isInstalled}
                    onClick={() => onInstall(version)}
                  >
                    {label}
                  </Button>
                </li>
              );
            })}
          </ul>
          {outdated && update ? (
            <p className="mt-2 text-[11px] text-muted-foreground">
              {update.installed} is installed at{" "}
              <span className="break-all font-mono">{update.targetDir}</span>. Updating adds {offered}{" "}
              beside it; remove the older copy from the history below when it is no longer in use.
            </p>
          ) : null}
        </CardContent>
      )}
    </Card>
  );
}

/* A section of the screen the operator can fold away: the heading stays, the
 * rows hide. History grows without bound, so it must not push the catalogue
 * off the screen. */
function FoldSection({ title, children }: { title: string; children: React.ReactNode }) {
  const [open, setOpen] = useState(true);
  return (
    <section>
      <h2 className="mb-2 text-xs font-medium uppercase tracking-wide text-muted-foreground">
        <button
          type="button"
          aria-expanded={open}
          onClick={() => setOpen((value) => !value)}
          className="inline-flex items-center gap-1.5 rounded-sm hover:text-foreground"
        >
          {open ? (
            <ChevronDown aria-hidden className="size-3.5" />
          ) : (
            <ChevronRight aria-hidden className="size-3.5" />
          )}
          {title}
        </button>
      </h2>
      {open && children}
    </section>
  );
}

/* A succeeded job owns a folder on disk, so its action deletes that folder
 * after naming it: dropping the row alone would leave the files behind with
 * no way to remove them from the interface. */
function UninstallButton({ job, busy, onConfirm }: { job: Job; busy: boolean; onConfirm: () => void }) {
  const [open, setOpen] = useState(false);
  return (
    <>
      <Button variant="outline" size="sm" disabled={busy} onClick={() => setOpen(true)}>
        Uninstall
      </Button>
      <AlertDialog open={open} onOpenChange={setOpen}>
        <AlertDialogContent>
          <AlertDialogHeader>
            <AlertDialogTitle>Uninstall {job.label}?</AlertDialogTitle>
            <AlertDialogDescription>
              Locafy deletes this folder and every file in it:
              <span className="mt-2 block break-all font-mono text-[11px]">{job.targetDir}</span>
              An application pinned to this copy must switch to another one first — while one still
              uses it, nothing is deleted.
            </AlertDialogDescription>
          </AlertDialogHeader>
          <AlertDialogFooter>
            <AlertDialogCancel disabled={busy}>Cancel</AlertDialogCancel>
            <AlertDialogAction
              disabled={busy}
              onClick={(event) => {
                event.preventDefault();
                setOpen(false);
                onConfirm();
              }}
            >
              Delete folder
            </AlertDialogAction>
          </AlertDialogFooter>
        </AlertDialogContent>
      </AlertDialog>
    </>
  );
}

function stateBadge(state: string) {
  if (state === "succeeded") return <Badge variant="secondary">Installed</Badge>;
  if (state === "failed") return <Badge variant="destructive">Failed</Badge>;
  if (state === "cancelled") return <Badge variant="outline">Cancelled</Badge>;
  return <Badge variant="outline">Queued</Badge>;
}

function JobRow({ job, children }: { job: Job; children: React.ReactNode }) {
  const installing = job.state === "running";
  const fraction = job.total > 0 ? Math.min(1, job.progress / job.total) : 0;
  return (
    <div className="rounded-xl border border-border bg-card px-4 py-3 text-sm">
      <div className="flex flex-wrap items-center gap-2">
        <span className="font-medium">{job.label}</span>
        {installing ? (
          <span className="inline-flex items-center gap-1.5 text-xs text-primary">
            <span className="size-1.5 animate-pulse rounded-full bg-primary" />
            Installing…
          </span>
        ) : (
          stateBadge(job.state)
        )}
        <span className="ml-auto flex gap-2">{children}</span>
      </div>
      {installing && (
        <div className="mt-2 space-y-1">
          <div className="h-1.5 overflow-hidden rounded-full bg-muted">
            <div className="h-full rounded-full bg-primary transition-all" style={{ width: `${Math.round(fraction * 100)}%` }} />
          </div>
          <p className="text-[11px] text-muted-foreground">
            {formatBytes(job.progress)} of {job.total > 0 ? formatBytes(job.total) : "unknown size"}
          </p>
        </div>
      )}
      {job.error && (
        <p role="alert" className="mt-2 text-xs text-destructive">
          {job.error}
        </p>
      )}
      {job.state === "succeeded" && job.targetDir && (
        <p className="mt-1 truncate font-mono text-[11px] text-muted-foreground" title={job.targetDir}>
          {job.targetDir}
        </p>
      )}
    </div>
  );
}

function formatBytes(value: number): string {
  if (value < 1024 * 1024) return `${Math.round(value / 1024)} KB`;
  return `${(value / (1024 * 1024)).toFixed(1)} MB`;
}
