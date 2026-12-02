import { TerminalView } from "@/components/terminal-view";
import { Card } from "@/components/ui/card";

export function TerminalScreen() {
  return (
    <div className="flex h-full min-h-0 flex-col">
      <div className="border-b border-border px-6 py-5">
        <h1 className="text-lg font-semibold tracking-tight">Terminal</h1>
        <p className="mt-0.5 text-xs text-muted-foreground">
          Machine-scope terminal — runs in your home directory with your own login shell
        </p>
      </div>

      <div className="flex min-h-0 flex-1 flex-col px-6 py-6">
        <Card className="flex min-h-0 flex-1 flex-col overflow-hidden">
          <div className="flex items-center gap-1.5 border-b border-border bg-muted/40 px-4 py-2">
            <span className="size-3 rounded-full bg-destructive/50" />
            <span className="size-3 rounded-full bg-amber-400/50" />
            <span className="size-3 rounded-full bg-success/50" />
            <span className="ml-3 font-mono text-xs text-muted-foreground">
              locafy — machine terminal
            </span>
          </div>
          <TerminalView scope="global" className="min-h-0 flex-1" />
        </Card>
      </div>
    </div>
  );
}
