import { useEffect, useRef, useState } from "react";
import { Events } from "@wailsio/runtime";
import { FitAddon } from "@xterm/addon-fit";
import { Terminal } from "@xterm/xterm";
import "@xterm/xterm/css/xterm.css";

import * as TerminalService from "../../bindings/locafy.dev/desktop/internal/terminal/service";
import type { Profile } from "../../bindings/locafy.dev/desktop/internal/terminal/models";
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
} from "@/components/ui/select";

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
  const [profiles, setProfiles] = useState<Profile[]>([]);
  const [selectedProfile, setSelectedProfile] = useState("");
  // The profile the next session starts with. Empty asks the engine for the
  // shell this surface last opened with, and the default when none was chosen.
  const profileRef = useRef("");

  useEffect(() => {
    let cancelled = false;
    TerminalService.Profiles()
      .then((found) => {
        if (cancelled) return;
        setProfiles(found ?? []);
      })
      .catch(() => undefined);
    return () => {
      cancelled = true;
    };
  }, []);

  const chooseProfile = (id: string | null) => {
    if (!id || id === profileRef.current) return;
    profileRef.current = id;
    setSelectedProfile(id);
    // A different shell is a new session: the old one is ended by the effect's
    // cleanup as the generation changes.
    setGeneration((value) => value + 1);
  };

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
        const session = await TerminalService.Start(scope, projectID, profileRef.current);
        if (disposed) {
          await TerminalService.Close(session.id);
          return;
        }
        sessionID = session.id;
        // The engine answers which shell actually started: the remembered one,
        // or the default when this surface has no choice yet.
        setSelectedProfile(session.profileId);
        profileRef.current = session.profileId;
        // Tell the emulator which console is behind the session: xterm.js keeps
        // ConPTY's screen in its scrollback only when it knows the backend and
        // build (VS Code does the same).
        if (session.windowsBuild > 0) {
          terminal.options.windowsPty = { backend: "conpty", buildNumber: session.windowsBuild };
        }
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
    <div className={`flex min-h-0 flex-col ${className ?? ""}`}>
      {started && (
        <div className="flex items-center justify-between gap-3 border-b border-border px-2 py-0.5 text-[11px] text-muted-foreground">
          <span className="truncate font-mono">{started.directory}</span>
          <Select value={selectedProfile} onValueChange={chooseProfile}>
            <SelectTrigger
              aria-label="Terminal profile"
              className="h-6 w-auto min-w-[130px] gap-1 border-0 bg-transparent px-1.5 font-mono text-[11px] text-foreground shadow-none focus:ring-0"
            >
              <span className="truncate font-mono">
                {profiles.find((profile) => profile.id === selectedProfile)?.name ?? "Shell"}
              </span>
            </SelectTrigger>
            <SelectContent>
              {profiles.map((profile) => (
                <SelectItem key={profile.id} value={profile.id}>
                  <span className="font-mono">{profile.name}</span>
                  <span className="ml-2 text-[11px] text-muted-foreground">
                    {profile.description}
                  </span>
                </SelectItem>
              ))}
            </SelectContent>
          </Select>
        </div>
      )}
      {error && (
        <p className="border-b border-destructive/30 bg-destructive/10 px-3 py-2 text-xs text-destructive">
          {error}
        </p>
      )}
      {/* The emulator is pinned to the card instead of sizing it: a terminal
          that grows its container loses its own scrollback viewport. */}
      <div className="relative min-h-0 flex-1 overflow-hidden">
        <div ref={host} className="absolute inset-0 bg-[#0D0D12] px-2 py-2" />
      </div>
      {exit && !error && (
        <p className="border-t border-border px-3 py-1.5 text-[11px] text-muted-foreground">
          The shell exited with code {exit.code}. Press Enter to start a new session.
        </p>
      )}
    </div>
  );
}
