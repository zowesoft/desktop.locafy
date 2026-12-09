import { Badge } from "@/components/ui/badge";
import { cn } from "@/lib/utils";

/*
 * The engine records who asked for an action: the window, the CLI, MCP or the
 * assistant. The label uses the words an operator uses, so `user` reads as the
 * window rather than as a person's name.
 */
const labels: Record<string, string> = {
  user: "Window",
  cli: "CLI",
  mcp: "MCP",
  assistant: "Assistant",
};

export function actorLabel(actor: string): string {
  return labels[actor] ?? actor;
}

/** A small chip naming who asked for an activity entry. */
export function ActivityActor({ actor, className }: { actor: string; className?: string }) {
  // A warning derived from a current reading has no actor, and an empty pill
  // would say nothing.
  if (!actor) return null;
  return (
    <Badge
      variant="outline"
      title={`Asked for by ${actorLabel(actor)}`}
      className={cn(
        "h-4 shrink-0 px-1 text-[0.6rem] font-medium uppercase tracking-wide text-muted-foreground",
        className,
      )}
    >
      {actorLabel(actor)}
    </Badge>
  );
}
