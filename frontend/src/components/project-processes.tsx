import { useQuery } from "@tanstack/react-query";
import { Layers } from "lucide-react";

import * as ApplicationsService from "../../bindings/locafy.dev/desktop/internal/applications/service";
import * as ServicesService from "../../bindings/locafy.dev/desktop/internal/services/service";
import { Badge } from "@/components/ui/badge";
import { cn } from "@/lib/utils";

/**
 * One row of the project's process table. Applications and services arrive
 * from different packages with the same shape, so the view merges them into
 * one table rather than joining records on the client.
 */
type ProcessRow = {
  ID: string;
  Name: string;
  Kind: string;
  Status: string;
  PID: number;
  Port: number;
  StartedAt: string;
  Health: string;
  CPUPercent: number;
  MemoryBytes: number;
  Measured: boolean;
};

export const projectProcessesKey = (projectID: string) => ["project-processes", projectID] as const;

export function formatProcessUptime(startedAt: string, now: number = Date.now()): string {
  const started = Date.parse(startedAt);
  if (Number.isNaN(started)) return "—";
  const seconds = Math.max(0, Math.round((now - started) / 1000));
  const hours = Math.floor(seconds / 3600);
  const minutes = Math.floor((seconds % 3600) / 60);
  if (hours > 0) return `${hours}h ${minutes}m`;
  if (minutes > 0) return `${minutes}m ${seconds % 60}s`;
  return `${seconds}s`;
}

function formatProcessMemory(bytes: number): string {
  if (!Number.isFinite(bytes) || bytes <= 0) return "—";
  if (bytes >= 1024 ** 3) return `${(bytes / 1024 ** 3).toFixed(1)} GB`;
  return `${Math.round(bytes / 1024 ** 2)} MB`;
}

function processStatusClass(status: string): string {
  if (status === "running") return "border-success/30 bg-success/10 text-success";
  if (status === "error") return "border-destructive/30 bg-destructive/10 text-destructive";
  return "text-muted-foreground";
}

/** The project's Processes tab: what Locafy started for it and still runs. */
export function ProjectProcesses({ projectID }: { projectID: string }) {
  const processes = useQuery({
    queryKey: projectProcessesKey(projectID),
    queryFn: async (): Promise<ProcessRow[]> => {
      const [applications, services] = await Promise.all([
        ApplicationsService.Processes(projectID),
        ServicesService.Processes(projectID),
      ]);
      return [...(applications ?? []), ...(services ?? [])]
        .map((process) => process as ProcessRow)
        .sort((left, right) => left.Name.localeCompare(right.Name));
    },
    // A process can start or exit without this tab being touched, so the table
    // is read again once a second, like the live log stream.
    refetchInterval: 1000,
  });

  const rows = processes.data ?? [];

  return (
    <>
      {processes.isError ? (
        <div className="rounded-lg border border-destructive/40 bg-destructive/5 px-4 py-3 text-sm text-destructive">
          Could not read this project&apos;s processes: {(processes.error as Error).message}
        </div>
      ) : rows.length === 0 ? (
        <div className="rounded-lg border border-dashed border-border py-16 text-center">
          <div className="mx-auto mb-3 flex size-12 items-center justify-center rounded-full bg-muted">
            <Layers className="size-5 text-muted-foreground/60" />
          </div>
          <p className="text-sm font-medium">No process is running</p>
          <p className="mt-1 max-w-xs mx-auto text-xs text-muted-foreground">
            Start an application or a service and its process appears here with its identifier,
            port and usage.
          </p>
        </div>
      ) : (
        <div className="overflow-hidden rounded-lg border border-border">
          <table className="w-full text-sm">
            <thead className="border-b border-border bg-muted/40">
              <tr>
                {["Process", "Kind", "PID", "Port", "CPU", "Memory", "Running for", "Status"].map(
                  (heading) => (
                    <th
                      key={heading}
                      className="px-4 py-2.5 text-left text-xs font-medium text-muted-foreground"
                    >
                      {heading}
                    </th>
                  ),
                )}
              </tr>
            </thead>
            <tbody className="divide-y divide-border">
              {rows.map((process) => (
                <tr key={process.ID} className="hover:bg-muted/30">
                  <td className="px-4 py-2.5 font-medium">{process.Name}</td>
                  <td className="px-4 py-2.5 text-muted-foreground">
                    {process.Kind === "service" ? "Service" : "Application"}
                  </td>
                  <td className="px-4 py-2.5 font-mono text-xs">{process.PID}</td>
                  <td className="px-4 py-2.5 font-mono text-xs">{process.Port || "—"}</td>
                  <td className="px-4 py-2.5 font-mono text-xs">
                    {process.Measured ? `${process.CPUPercent.toFixed(1)}%` : "—"}
                  </td>
                  <td className="px-4 py-2.5 font-mono text-xs">
                    {process.Measured ? formatProcessMemory(process.MemoryBytes) : "—"}
                  </td>
                  <td className="px-4 py-2.5 text-xs text-muted-foreground">
                    {formatProcessUptime(process.StartedAt)}
                  </td>
                  <td className="px-4 py-2.5">
                    <Badge
                      variant="secondary"
                      className={cn("text-xs font-normal", processStatusClass(process.Status))}
                    >
                      {process.Status || "unknown"}
                    </Badge>
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      )}

      <p className="text-xs text-muted-foreground">
        CPU is the process tree&apos;s share of every core. Applications and service engines are both
        measured; a row shows a dash until its first reading arrives.
      </p>
    </>
  );
}
