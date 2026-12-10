import { Fragment, useEffect, useRef, useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { Link } from "react-router-dom";
import {
  Bell,
  CircleCheck,
  HardDrive,
  Layers,
  Monitor,
  Clock,
  TriangleExclamationPoint,
  XIcon,
} from "lucide-react";
import * as StatusService from "../../bindings/locafy.dev/desktop/internal/status/service";
import * as ApplicationsService from "../../bindings/locafy.dev/desktop/internal/applications/service";
import * as ServicesService from "../../bindings/locafy.dev/desktop/internal/services/service";
import { ActivityActor } from "@/components/activity-actor";
import { buttonVariants } from "@/components/ui/button";
import {
  Popover,
  PopoverContent,
  PopoverDescription,
  PopoverHeader,
  PopoverTitle,
  PopoverTrigger,
} from "@/components/ui/popover";
import { cn } from "@/lib/utils";
import { useMachineStatus } from "@/lib/usage-query";
import { playNotificationSound } from "@/lib/notification-sound";

// Exported so other screens can refetch the bell after they record activity.
export const notificationsKey = ["notifications"] as const;
// Shared with Settings, which writes these choices.
export const notificationPreferencesKey = ["notifications", "preferences"] as const;
const gibibyte = 1024 ** 3;
// Matches the service's page ceiling; the bell grows by 20 until it gets here.
const maxNotificationsShown = 200;
const pageSizeStorageKey = "locafy.notifications.page";

/*
 * How many entries the bell has asked for. It outlives the popover and a reload
 * of the shell, so reopening the bell shows the page the operator grew to rather
 * than starting again at ten.
 */
function readPageSize(): number {
  const stored = Number(sessionStorage.getItem(pageSizeStorageKey));
  if (!Number.isFinite(stored) || stored < 10 || stored > maxNotificationsShown) return 10;
  return stored;
}

function writePageSize(size: number) {
  sessionStorage.setItem(pageSizeStorageKey, String(size));
}

function formatBytes(bytes: number): string {
  if (!Number.isFinite(bytes) || bytes <= 0) return "0 GB";
  if (bytes >= gibibyte) {
    const value = bytes / gibibyte;
    return `${value >= 10 ? Math.round(value) : value.toFixed(1)} GB`;
  }
  return `${Math.round(bytes / 1024 ** 2)} MB`;
}

/** Pressure is shown as colour plus the percentage, so it never relies on colour alone. */
function usageTone(percent: number): string {
  if (percent >= 90) return "bg-destructive";
  if (percent >= 75) return "bg-accent";
  return "bg-success";
}

function formatUptime(seconds: number): string {
  const hours = Math.floor(seconds / 3600);
  const minutes = Math.floor((seconds % 3600) / 60);
  if (hours > 0) return `${hours}h ${minutes}m`;
  if (minutes > 0) return `${minutes}m`;
  return `${seconds}s`;
}

function formatRelative(iso: string, now: number = Date.now()): string {
  const timestamp = Date.parse(iso);
  if (Number.isNaN(timestamp)) return "";
  const seconds = Math.max(0, Math.round((now - timestamp) / 1000));
  if (seconds < 60) return "just now";
  const minutes = Math.round(seconds / 60);
  if (minutes < 60) return `${minutes}m ago`;
  const hours = Math.round(minutes / 60);
  if (hours < 24) return `${hours}h ago`;
  return `${Math.round(hours / 24)}d ago`;
}

function DetailRow({
  icon: Icon,
  label,
  value,
}: {
  icon: typeof Monitor;
  label: string;
  value: string;
}) {
  return (
    <div className="flex items-start gap-2">
      <Icon className="mt-0.5 size-3.5 shrink-0 text-muted-foreground" />
      <span className="w-20 shrink-0 text-muted-foreground">{label}</span>
      <span className="min-w-0 flex-1 break-words text-right">{value}</span>
    </div>
  );
}

function ResourceBar({
  label,
  percent,
  detail,
}: {
  label: string;
  percent: number;
  detail: string;
}) {
  const bounded = Math.min(100, Math.max(0, Math.round(percent)));

  return (
    <div className="space-y-1">
      <div className="flex items-baseline justify-between gap-2 text-xs">
        <span className="text-muted-foreground">{label}</span>
        <span className="font-medium tabular-nums">{bounded}%</span>
      </div>
      <div
        role="progressbar"
        aria-label={label}
        aria-valuenow={bounded}
        aria-valuemin={0}
        aria-valuemax={100}
        className="h-1.5 overflow-hidden rounded-full bg-muted"
      >
        <div
          className={cn("h-full rounded-full transition-[width]", usageTone(bounded))}
          style={{ width: `${bounded}%` }}
        />
      </div>
      <p className="text-[0.7rem] text-muted-foreground">{detail}</p>
    </div>
  );
}

/** Engine and machine state, read from the backend rather than assumed. */
export function EngineStatus() {
  const status = useMachineStatus();
  // The same reads the project's Processes tab uses, with no project id, so
  // the top bar counts every process Locafy started on this machine.
  const processes = useQuery({
    queryKey: ["processes", "machine"],
    queryFn: async () => {
      const [applications, services] = await Promise.all([
        ApplicationsService.Processes(""),
        ServicesService.Processes(""),
      ]);
      return [...(applications ?? []), ...(services ?? [])].sort((left, right) =>
        left.Name.localeCompare(right.Name),
      );
    },
    refetchInterval: 2000,
  });
  const running = processes.data ?? [];

  const healthy = status.data?.Healthy === true;
  const label = status.isPending
    ? "Checking…"
    : status.isError || !status.data
      ? "Status unavailable"
      : healthy
        ? "Locafy running"
        : "Needs attention";

  return (
    <Popover>
      {/* The trigger is the button itself: passing a component through `render`
          would drop the anchor ref it needs to position the popover. */}
      <PopoverTrigger
        className={cn(buttonVariants({ variant: "secondary", size: "sm" }), "gap-2 font-normal")}
      >
        <span
          className={cn(
            "size-1.5 rounded-full",
            status.isPending
              ? "bg-muted-foreground"
              : healthy
                ? "bg-success"
                : "bg-destructive",
          )}
        />
        {label}
        {healthy && status.data && (
          <span className="tabular-nums text-muted-foreground">
            {Math.round(status.data.CPUPercent)}% CPU
          </span>
        )}
      </PopoverTrigger>
      <PopoverContent align="end" className="w-80">
        <PopoverHeader>
          <PopoverTitle className="flex items-center gap-2">
            <CircleCheck
              className={cn("size-4", healthy ? "text-success" : "text-destructive")}
            />
            {status.data?.Name ?? "Locafy"}
          </PopoverTitle>
          <PopoverDescription>
            {status.isError
              ? "The engine did not respond to a status request."
              : (status.data?.Summary ?? "Reading engine status…")}
          </PopoverDescription>
        </PopoverHeader>

        {status.data && (
          <div className="mt-3 space-y-1.5 text-xs">
            <DetailRow icon={Monitor} label="Machine" value={status.data.Hostname} />
            <DetailRow
              icon={Monitor}
              label="Platform"
              value={`${status.data.Platform} · ${status.data.Architecture}`}
            />
            <DetailRow
              icon={HardDrive}
              label="Database"
              value={
                status.data.DatabaseOK ? (status.data.DatabasePath ?? "Connected") : "Unavailable"
              }
            />
            <DetailRow
              icon={Clock}
              label="Uptime"
              value={formatUptime(status.data.UptimeSeconds)}
            />
          </div>
        )}

        <div className="mt-4 space-y-1.5 border-t border-border pt-3 text-xs">
          <p className="flex items-center justify-between font-medium">
            <span>Running processes</span>
            <span className="tabular-nums text-muted-foreground">{running.length}</span>
          </p>
          {processes.isError ? (
            <p className="text-destructive">The process list could not be read.</p>
          ) : running.length === 0 ? (
            <p className="text-muted-foreground">No process is running.</p>
          ) : (
            <ul className="space-y-1">
              {running.slice(0, 5).map((process) => (
                <li key={`${process.Kind}-${process.ID}`} className="flex items-center gap-2">
                  <Layers className="size-3.5 shrink-0 text-muted-foreground" />
                  <span className="min-w-0 flex-1 truncate">{process.Name}</span>
                  <span className="shrink-0 text-muted-foreground">
                    {process.Kind === "service" ? "Service" : "App"} · {process.PID}
                  </span>
                </li>
              ))}
            </ul>
          )}
          {running.length > 5 && (
            <p className="text-muted-foreground">and {running.length - 5} more</p>
          )}
        </div>

        {status.data && (
          <div className="mt-4 space-y-3 border-t border-border pt-3">
            <ResourceBar
              label="CPU"
              percent={status.data.CPUPercent}
              detail="Averaged over the last few seconds"
            />
            <ResourceBar
              label="Memory"
              percent={status.data.Memory.Percent}
              detail={`${formatBytes(status.data.Memory.UsedBytes)} of ${formatBytes(status.data.Memory.TotalBytes)} in use`}
            />
            <ResourceBar
              label="Disk"
              percent={status.data.Disk.Percent}
              detail={`${formatBytes(status.data.Disk.UsedBytes)} of ${formatBytes(status.data.Disk.TotalBytes)} on the data volume`}
            />
          </div>
        )}
      </PopoverContent>
    </Popover>
  );
}

/** Recent engine activity, so warnings and failures have somewhere to appear. */
export function Notifications() {
  const queryClient = useQueryClient();
  const [open, setOpen] = useState(false);
  // The list grows a page at a time instead of hiding entries behind a fixed
  // cap, so a run of project actions cannot push machine events out of reach.
  const [limit, setLimit] = useState(readPageSize);
  // Needed only to explain an empty list: nothing recorded and everything muted
  // look identical without them.
  const preferences = useQuery({
    queryKey: notificationPreferencesKey,
    queryFn: () => StatusService.NotificationPreferences(),
  });
  // Ages are relative, so they have to move while the list is visible; a bell
  // left open on "just now" would otherwise keep saying that for hours.
  const [now, setNow] = useState(() => Date.now());
  useEffect(() => {
    if (!open) return;
    const timer = window.setInterval(() => setNow(Date.now()), 30_000);
    return () => window.clearInterval(timer);
  }, [open]);

  const notifications = useQuery({
    queryKey: [...notificationsKey, limit],
    queryFn: async () => (await StatusService.Notifications(limit)) ?? [],
    refetchInterval: 60_000,
  });
  // The badge describes what is waiting, not how much of the list was loaded.
  const unreadQuery = useQuery({
    queryKey: [...notificationsKey, "unread"],
    queryFn: () => StatusService.UnreadNotifications(),
    refetchInterval: 60_000,
  });
  const markSeen = useMutation({
    mutationFn: () => StatusService.MarkNotificationsSeen(),
    onSuccess: () => {
      void queryClient.invalidateQueries({ queryKey: notificationsKey });
    },
  });
  // Which entries were new when the bell opened. Held here rather than read
  // from the refetched list, so the divider does not vanish the moment opening
  // the bell marks them seen.
  const [newIDs, setNewIDs] = useState<ReadonlySet<string>>(() => new Set());
  // Collapsed rows the operator has opened.
  const [expanded, setExpanded] = useState<ReadonlySet<string>>(() => new Set());

  const refresh = () => queryClient.invalidateQueries({ queryKey: notificationsKey });
  const dismiss = useMutation({
    // A collapsed row hides every entry it stands for.
    mutationFn: async (ids: string[]) => {
      for (const id of ids) await StatusService.Dismiss(id);
    },
    onSuccess: refresh,
  });
  const clear = useMutation({
    mutationFn: () => StatusService.ClearNotifications(),
    onSuccess: refresh,
  });
  const openFolder = useMutation({
    mutationFn: () => StatusService.OpenDataFolder(),
  });

  const entries = notifications.data ?? [];
  const count = entries.length;
  const unread = unreadQuery.data ?? 0;
  const muted = preferences.data
    ? !preferences.data.Machine && !preferences.data.Project && !preferences.data.Warnings
    : false;
  const label = unread > 0 ? `Notifications, ${unread} unread` : "Notifications";

  /*
   * New activity is announced with a chime. The first load is history, not news,
   * so the IDs present then are remembered silently and only later arrivals make
   * a sound; the list polls, so a change here means something was recorded.
   */
  const announced = useRef<ReadonlySet<string> | null>(null);
  const sound = preferences.data?.Sound ?? false;
  useEffect(() => {
    if (!notifications.isSuccess) return;
    const ids = (notifications.data ?? [])
      .filter((entry) => entry.Dismissible && !entry.Seen)
      .map((entry) => entry.ID);
    const previous = announced.current;
    const known = new Set(previous ?? []);
    for (const id of ids) known.add(id);
    announced.current = known;
    if (previous === null || !sound) return;
    if (ids.some((id) => !previous.has(id))) playNotificationSound();
  }, [notifications.isSuccess, notifications.data, sound]);

  useEffect(() => {
    if (!open || !notifications.isSuccess) return;
    const unseen = new Set(
      (notifications.data ?? [])
        .filter((entry) => entry.Dismissible && !entry.Seen)
        .map((entry) => entry.ID),
    );
    setNewIDs(unseen);
    markSeen.mutate();
    // Only when the bell opens: refetches must not move the divider.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [open, notifications.isSuccess]);

  /*
   * Repeated actions collapse into one counted row: five identical engine events
   * take one line instead of five. Grouping keeps seen and unseen apart so the
   * New divider still means what it says, and the rows stay in the order their
   * newest member arrived.
   */
  const groups: { key: string; members: typeof entries }[] = [];
  const byKey = new Map<string, { key: string; members: typeof entries }>();
  for (const entry of entries) {
    const key = [entry.Scope, entry.ScopeID, entry.Action, entry.Detail, entry.Seen].join("\u0000");
    const group = byKey.get(key);
    if (group) {
      group.members.push(entry);
    } else {
      const created = { key, members: [entry] };
      byKey.set(key, created);
      groups.push(created);
    }
  }

  const toggleGroup = (key: string) =>
    setExpanded((current) => {
      const next = new Set(current);
      if (next.has(key)) {
        next.delete(key);
      } else {
        next.add(key);
      }
      return next;
    });

  // Newest first, so the new rows are at the top and the divider sits below the
  // last of them — after any leading warning, which is current state rather than
  // news and is never new itself.
  const lastNew = groups.reduce(
    (last, group, index) => (newIDs.has(group.members[0].ID) ? index : last),
    -1,
  );
  const dividerAfter = lastNew >= 0 && lastNew < groups.length - 1 ? lastNew + 1 : -1;

  return (
    <Popover open={open} onOpenChange={setOpen}>
      <PopoverTrigger
        aria-label={label}
        className={cn(buttonVariants({ variant: "ghost", size: "icon" }), "relative")}
      >
        <Bell />
        {unread > 0 && (
          <span className="absolute -right-0.5 -top-0.5 flex min-w-4 items-center justify-center rounded-full bg-accent px-1 text-[0.6rem] font-medium leading-4 text-accent-foreground">
            {unread > 9 ? "9+" : unread}
          </span>
        )}
      </PopoverTrigger>
      <PopoverContent align="end" className="w-80">
        <PopoverHeader>
          <PopoverTitle>Notifications</PopoverTitle>
          <PopoverDescription>
            Recent engine activity. Warnings and failures are recorded here as features add them.
          </PopoverDescription>
          {count > 0 && (
            <button
              type="button"
              aria-label="Clear notifications"
              disabled={clear.isPending}
              onClick={() => clear.mutate()}
              className={cn(buttonVariants({ variant: "ghost", size: "sm" }), "mt-1 h-7 self-start px-2 text-xs")}
            >
              Clear all
            </button>
          )}
          {(dismiss.error || clear.error || openFolder.error) && (
            <p role="alert" className="text-xs text-destructive">
              Could not update notifications: {String(dismiss.error ?? clear.error ?? openFolder.error)}
            </p>
          )}
        </PopoverHeader>

        {notifications.isPending ? (
          <p className="mt-3 text-xs text-muted-foreground">Loading…</p>
        ) : notifications.isError ? (
          <p role="alert" className="mt-3 text-xs text-destructive">
            Could not read activity: {String(notifications.error)}
          </p>
        ) : count === 0 ? (
          muted ? (
            <p className="mt-3 text-xs text-muted-foreground">
              Every notification type is turned off. Choose which ones to show in{" "}
              <Link
                to="/settings"
                onClick={() => setOpen(false)}
                className="text-accent underline-offset-2 hover:underline"
              >
                Settings
              </Link>
              .
            </p>
          ) : (
            <p className="mt-3 text-xs text-muted-foreground">Nothing recorded yet.</p>
          )
        ) : (
          <>
          <ul className="mt-3 max-h-64 divide-y divide-border overflow-y-auto">
            {groups.map((group, index) => {
              const entry = group.members[0];
              const isExpanded = expanded.has(group.key);
              const isWarning = entry.Severity === "warning";
              // Project entries open the project they describe; machine entries
              // have nowhere to go.
              const projectHref =
                entry.Scope === "project" && entry.ScopeID
                  ? `/projects/${encodeURIComponent(entry.ScopeID)}`
                  : null;

              const content = (
                <>
                  {isWarning ? (
                    <TriangleExclamationPoint className="mt-0.5 size-3.5 shrink-0 text-accent" />
                  ) : (
                    <span className="mt-1 size-1.5 shrink-0 rounded-full bg-muted-foreground/60" />
                  )}
                  <div className="min-w-0 flex-1">
                    <p className="flex items-center gap-1.5 truncate text-xs">
                      {entry.Action}
                      {group.members.length > 1 && (
                        <button
                          type="button"
                          aria-expanded={isExpanded}
                          aria-label={`${isExpanded ? "Hide" : "Show"} ${group.members.length} occurrences of ${entry.Action}`}
                          onClick={() => toggleGroup(group.key)}
                          className="shrink-0 rounded bg-muted px-1 text-[0.65rem] font-medium text-muted-foreground hover:bg-muted/70"
                        >
                          ×{group.members.length}
                        </button>
                      )}
                      {isWarning && (
                        <span className="shrink-0 text-[0.65rem] font-medium uppercase tracking-wide text-accent">
                          Warning
                        </span>
                      )}
                      <ActivityActor actor={entry.Actor} />
                    </p>
                    <p className="truncate text-[0.7rem] text-muted-foreground">
                      {entry.Scope}
                      {entry.Detail ? ` · ${entry.Detail}` : ""}
                    </p>
                  </div>
                </>
              );

              return (
                <Fragment key={group.key}>
                {index === dividerAfter && (
                  <li className="flex items-center gap-2 py-1">
                    <span className="h-px flex-1 bg-border" />
                    <span className="text-[0.6rem] font-medium uppercase tracking-wide text-muted-foreground">
                      New
                    </span>
                    <span className="h-px flex-1 bg-border" />
                  </li>
                )}
                <li className="py-2">
                <div className="flex items-start gap-2">
                  {projectHref ? (
                    <Link
                      to={projectHref}
                      aria-label={`Open project ${entry.Detail}`}
                      onClick={() => setOpen(false)}
                      className="flex min-w-0 flex-1 items-start gap-2 hover:bg-muted/40 focus-visible:bg-muted/40"
                    >
                      {content}
                    </Link>
                  ) : (
                    <div className="flex min-w-0 flex-1 items-start gap-2">{content}</div>
                  )}
                  <span
                    className="shrink-0 text-[0.7rem] text-muted-foreground"
                    title={new Date(entry.CreatedAt).toLocaleString()}
                  >
                    {formatRelative(entry.CreatedAt, now)}
                  </span>
                  {entry.OpenPath && (
                    <button
                      type="button"
                      aria-label="Open data folder"
                      title={entry.OpenPath}
                      disabled={openFolder.isPending}
                      onClick={() => openFolder.mutate()}
                      className="shrink-0 rounded px-1 py-0.5 text-[0.65rem] font-medium text-accent hover:bg-muted"
                    >
                      Open folder
                    </button>
                  )}
                  {entry.Dismissible && (
                    <button
                      type="button"
                      aria-label={`Dismiss ${entry.Action}`}
                      disabled={dismiss.isPending}
                      onClick={() => dismiss.mutate(group.members.map((member) => member.ID))}
                      className="shrink-0 rounded p-0.5 text-muted-foreground hover:bg-muted hover:text-foreground"
                    >
                      <XIcon className="size-3" />
                    </button>
                  )}
                </div>
                {isExpanded && (
                  <ul className="mt-1 space-y-0.5 pl-5">
                    {group.members.map((member) => (
                      <li
                        key={member.ID}
                        className="flex items-center justify-between gap-2 text-[0.65rem] text-muted-foreground"
                      >
                        <span>{formatRelative(member.CreatedAt, now)}</span>
                        <span title={new Date(member.CreatedAt).toLocaleString()}>
                          {new Date(member.CreatedAt).toLocaleTimeString()}
                        </span>
                      </li>
                    ))}
                  </ul>
                )}
                </li>
                </Fragment>
              );
            })}
          </ul>
          {count === limit && limit < maxNotificationsShown && (
            <button
              type="button"
              onClick={() =>
                setLimit((current) => {
                  const next = Math.min(current + 20, maxNotificationsShown);
                  writePageSize(next);
                  return next;
                })
              }
              className={cn(buttonVariants({ variant: "ghost", size: "sm" }), "mt-2 w-full")}
            >
              Show more activity
            </button>
          )}
          </>
        )}
      </PopoverContent>
    </Popover>
  );
}
