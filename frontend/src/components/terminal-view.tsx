import { useEffect, useRef, useState } from "react";
import { Events } from "@wailsio/runtime";
import { FitAddon } from "@xterm/addon-fit";
import { Terminal } from "@xterm/xterm";
import "@xterm/xterm/css/xterm.css";

import * as TerminalService from "../../bindings/locafy.dev/desktop/internal/terminal/service";

type Props = {
  /** The surface that owns the session: a global tab or one project's tab. */
  scope: "global" | "project";
  projectID?: string;
  className?: string;
};

/**
 * An interactive shell in xterm.js, attached to a session the engine owns
 * (ADR-0024). The emulator renders and forwards keystrokes; it never parses
 * output. Nothing here is logged or stored: the buffer lives with the tab.
 */
export function TerminalView({ scope, projectID = "", className }: Props) {
  const host = useRef<HTMLDivElement>(null);
  const [error, setError] = useState("");
  const [exit, setExit] = useState<{ code: number; reason: string } | null>(null);
  const [started, setStarted] = useState<{ shell: string; directory: string } | null>(null);
  const [generation, setGeneration] = useState(0);

  useEffect(() => {
    const element = host.current;
    if (!element) return;

    const terminal = new Terminal({
      convertEol: true,
      cursorBlink: true,
      fontSize: 12,
      // The prompt a shell prints may use Nerd Font glyphs, so those families
      // are offered before the plain monospace fallback.
      fontFamily:
        '"Cascadia Mono NF", "Cascadia Code NF", "CaskaydiaMono NF", "JetBrainsMono Nerd Font", "Fira Code", "Cascadia Mono", "Consolas", "Menlo", monospace',
      scrollback: 5000,
      theme: {
        background: "#0D0D12",
        foreground: "#E6E6EA",
        cursor: "#8B8BFF",
        selectionBackground: "#3A3A55",
      },
    });
    const fitAddon = new FitAddon();
    terminal.loadAddon(fitAddon);
    terminal.open(element);

    let sessionID = "";
    let disposed = false;
    // Keystrokes are separate binding calls; chaining them keeps the order a
    // fast typist or a paste produced, because the shell reads bytes in order.
    let writes: Promise<unknown> = Promise.resolve();
    const send = (data: string) => {
      const id = sessionID;
      if (!id) return;
      writes = writes.then(() => TerminalService.Write(id, data)).catch(() => undefined);
    };

    const write = (text: string) => {
      if (!disposed) terminal.write(text);
    };

    const offOutput = Events.On("terminal:output", (event) => {
      const payload = event.data as { id?: string; data?: string } | undefined;
      if (!payload?.id || payload.id !== sessionID) return;
      write(payload.data ?? "");
    });
    const offExit = Events.On("terminal:exit", (event) => {
      const payload = event.data as { id?: string; code?: number; reason?: string } | undefined;
      if (!payload?.id || payload.id !== sessionID) return;
      sessionID = "";
      const code = payload.code ?? 0;
      write(`\r\n\x1b[2mThe shell exited with code ${code}.\x1b[0m\r\n`);
      if (payload.reason) write(`\x1b[31m${payload.reason}\x1b[0m\r\n`);
      setExit({ code, reason: payload.reason ?? "" });
    });

    async function start() {
      try {
        setError("");
        setExit(null);
        setStarted(null);
        fitAddon.fit();
        const session = await TerminalService.Start(scope, projectID);
        if (disposed) {
          await TerminalService.Close(session.id);
          return;
        }
        sessionID = session.id;
        // ConPTY repaints and clears the screen when it attaches, so this goes
        // above the terminal rather than into the buffer.
        setStarted({ shell: session.description, directory: session.directory });
        await TerminalService.Resize(session.id, terminal.cols, terminal.rows);
        terminal.focus();
      } catch (cause) {
        setError((cause as Error).message);
      }
    }

    void start();

    const dataListener = terminal.onData((data) => {
      if (sessionID) send(data);
      else if (data === "\r") setGeneration((value) => value + 1);
    });
    const resizeListener = terminal.onResize(({ cols, rows }) => {
      if (sessionID) void TerminalService.Resize(sessionID, cols, rows);
    });

    const observer = new ResizeObserver(() => {
      if (element.clientWidth > 0) fitAddon.fit();
    });
    observer.observe(element);

    return () => {
      disposed = true;
      observer.disconnect();
      dataListener.dispose();
      resizeListener.dispose();
      offOutput();
      offExit();
      if (sessionID) void TerminalService.Close(sessionID);
      terminal.dispose();
    };
  }, [scope, projectID, generation]);

  return (
    <div className={className}>
      {started && (
        <p className="truncate border-b border-border px-3 py-1.5 text-[11px] text-muted-foreground">
          <span className="font-mono">{started.shell}</span>
          <span className="mx-1.5 opacity-50">·</span>
          <span className="font-mono">{started.directory}</span>
        </p>
      )}
      {error && (
        <p className="border-b border-destructive/30 bg-destructive/10 px-3 py-2 text-xs text-destructive">
          {error}
        </p>
      )}
      <div ref={host} className="h-full w-full bg-[#0D0D12] px-2 py-2" />
      {exit && !error && (
        <p className="border-t border-border px-3 py-1.5 text-[11px] text-muted-foreground">
          The shell exited with code {exit.code}. Press Enter to start a new session.
        </p>
      )}
    </div>
  );
}
