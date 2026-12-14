import { useEffect, useRef, useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { Events } from "@wailsio/runtime";
import { MessageSquarePlus, Send, Settings2, Sparkles, Square, Trash2, X } from "lucide-react";

import * as AssistantService from "../../bindings/locafy.dev/desktop/internal/assistant/service";
import type { Settings } from "../../bindings/locafy.dev/desktop/internal/assistant/models";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { cn } from "@/lib/utils";
import { AssistantMarkdown } from "./assistant-markdown";

export const assistantSettingsKey = ["assistant", "settings"] as const;

// toMessages turns saved messages into the panel's shape.
function toMessages(
  saved:
    | {
        Role: string;
        Text: string;
        Tools: string[] | null;
        Suggestions: string[] | null;
        Stopped: boolean;
      }[]
    | null,
): Message[] {
  return (saved ?? []).map((message) => ({
    role: message.Role === "user" ? "user" : "assistant",
    text: message.Text,
    tools: message.Tools ?? [],
    suggestions: message.Suggestions ?? [],
    stopped: message.Stopped,
  }));
}

/** The top bar's assistant button, which owns the panel's open state. */
export function AssistantButton() {
  const [open, setOpen] = useState(false);
  return (
    <>
      <Button
        size="sm"
        variant="ghost"
        aria-label="Open the assistant"
        onClick={() => setOpen(true)}
      >
        <Sparkles className="size-4" />
      </Button>
      <AssistantPanel open={open} onClose={() => setOpen(false)} />
    </>
  );
}

type Message = {
  role: "user" | "assistant";
  text: string;
  tools?: string[];
  stopped?: boolean;
  // Follow-ups the engine offers for this answer, shown as buttons.
  suggestions?: string[];
};

/**
 * The assistant panel: one conversation, streamed as the provider produces it,
 * with its own settings for provider, model, key and daily limit. The key is
 * written to the engine's protected store and never read back into this window.
 */
export function AssistantPanel({ open, onClose }: { open: boolean; onClose: () => void }) {
  const queryClient = useQueryClient();
  const [messages, setMessages] = useState<Message[]>([]);
  const [prompt, setPrompt] = useState("");
  const [sending, setSending] = useState(false);
  const [failure, setFailure] = useState("");
  // The message that failed, so a click on Try again can send it once more.
  const [failedPrompt, setFailedPrompt] = useState("");
  const [showSettings, setShowSettings] = useState(false);
  // A terminal command waiting for the owner to agree. The exact command and
  // folder are shown between the chat and the input, so nothing runs unseen.
  const [pendingApproval, setPendingApproval] = useState<{
    id: string;
    command: string;
    directory: string;
  } | null>(null);
  const [draft, setDraft] = useState<Settings | null>(null);
  const [keyDraft, setKeyDraft] = useState("");
  const [keyNotice, setKeyNotice] = useState("");
  const streaming = useRef(false);
  const stopped = useRef(false);
  // The saved chat fills the panel once, so a later answer is not overwritten.
  const seeded = useRef(false);
  // The chat list itself. It scrolls to the bottom when the panel opens and
  // when a new message is sent, so the newest line is always in view.
  const chatRef = useRef<HTMLDivElement>(null);
  // True while the chat list follows the newest message. Opening the panel
  // and sending a message switch it on. It stays on while an answer streams
  // in, even as the text grows past the visible area. Only a scroll away
  // from the bottom by the reader switches it off.
  const pinnedToBottom = useRef(true);

  const settings = useQuery({
    queryKey: assistantSettingsKey,
    queryFn: () => AssistantService.Settings(),
    enabled: open,
  });

  const history = useQuery({
    queryKey: ["assistant", "history"],
    queryFn: () => AssistantService.History(),
    enabled: open,
  });

  const chats = useQuery({
    queryKey: ["assistant", "chats"],
    queryFn: () => AssistantService.Chats(),
    enabled: open,
  });

  const providers = useQuery({
    queryKey: ["assistant", "providers"],
    queryFn: () => AssistantService.Providers(),
    enabled: open,
  });

  // The current settings seed the form once, and again after a save.
  useEffect(() => {
    if (settings.data && !draft) setDraft(settings.data);
  }, [settings.data, draft]);

  // The saved chat is shown when the panel opens, so a restart continues where
  // it stopped. It is read once: the answers after it live in this window.
  // Opening always lands at the newest message: the first open and every
  // later open of this panel.
  useEffect(() => {
    if (!open) {
      seeded.current = false;
      return;
    }
    if (!seeded.current && history.data) {
      seeded.current = true;
      setMessages(toMessages(history.data));
    }
    pinnedToBottom.current = true;
  }, [open, history.data]);

  // Scroll to the bottom after a message change while following, when the
  // panel just opened, after a send, or at any point while the answer
  // streams in, even when the grown text passes the visible area.
  useEffect(() => {
    const list = chatRef.current;
    if (!list) return;
    if (pinnedToBottom.current) {
      list.scrollTop = list.scrollHeight;
    }
  }, [messages, failure, open, pendingApproval]);

  // The reader ends following only by scrolling away from the bottom.
  // Scrolling back to the bottom resumes following, so later streamed text
  // is shown again.
  useEffect(() => {
    const list = chatRef.current;
    if (!list) return;
    const onScroll = () => {
      const distance = list.scrollHeight - list.scrollTop - list.clientHeight;
      pinnedToBottom.current = distance < 8;
    };
    list.addEventListener("scroll", onScroll);
    return () => list.removeEventListener("scroll", onScroll);
  }, []);

  // Each increment of the answer appends to the last assistant message, so the
  // text grows while the request is still running.
  useEffect(() => {
    const off = Events.On("assistant:delta", (event) => {
      const payload = event.data as { text?: string } | undefined;
      if (!payload?.text || !streaming.current) return;
      setMessages((current) => {
        const next = [...current];
        const last = next[next.length - 1];
        if (last?.role === "assistant") {
          next[next.length - 1] = { ...last, text: last.text + payload.text };
        }
        return next;
      });
    });
    return () => off();
  }, []);

  // Every action the assistant takes is announced as it runs, so the panel
  // shows what it did, not only what it said.
  useEffect(() => {
    const off = Events.On("assistant:tool", (event) => {
      const payload = event.data as { name?: string } | undefined;
      if (!payload?.name || !streaming.current) return;
      setMessages((current) => {
        const next = [...current];
        const last = next[next.length - 1];
        if (last?.role === "assistant") {
          next[next.length - 1] = { ...last, tools: [...(last.tools ?? []), payload.name as string] };
        }
        return next;
      });
    });
    return () => off();
  }, []);

  // A terminal command waits here until the owner agrees. The event carries
  // the exact command and folder, and the panel pins to the bottom so the
  // prompt is seen at once.
  useEffect(() => {
    const off = Events.On("assistant:approval", (event) => {
      const payload = event.data as { id?: string; command?: string; directory?: string } | undefined;
      if (!payload?.id || !payload.command) return;
      pinnedToBottom.current = true;
      setPendingApproval({
        id: payload.id,
        command: payload.command,
        directory: payload.directory ?? "",
      });
    });
    return () => off();
  }, []);

  // Answering clears the prompt at once. The gate on the other side wakes
  // and runs or refuses the command, and the model reads the outcome.
  async function answerApproval(agreed: boolean) {
    const pending = pendingApproval;
    if (!pending) return;
    setPendingApproval(null);
    try {
      if (agreed) {
        await AssistantService.ApproveCommand(pending.id);
      } else {
        await AssistantService.RefuseCommand(pending.id);
      }
    } catch {
      // The answer already settled; the prompt is gone either way.
    }
  }

  // A new chat opens an empty chat. The earlier chats stay in the picker.
  const newChat = useMutation({
    mutationFn: () => AssistantService.NewChat(),
    onSuccess: () => {
      seeded.current = true;
      setMessages([]);
      setFailure("");
      setFailedPrompt("");
      queryClient.setQueryData(["assistant", "history"], []);
      void queryClient.invalidateQueries({ queryKey: ["assistant", "chats"] });
    },
  });

  // Choosing an earlier chat puts its messages back on screen and makes it the
  // chat the next question joins.
  const openChat = useMutation({
    mutationFn: (id: string) => AssistantService.OpenChat(id),
    onSuccess: (saved) => {
      seeded.current = true;
      setMessages(toMessages(saved));
      setFailure("");
      setFailedPrompt("");
      void queryClient.invalidateQueries({ queryKey: ["assistant", "chats"] });
    },
  });

  const saveSettings = useMutation({
    mutationFn: (next: Settings) => AssistantService.SaveSettings(next),
    onSuccess: (saved) => {
      setDraft(saved);
      queryClient.setQueryData(assistantSettingsKey, saved);
      setFailure("");
    },
  });

  const saveKey = useMutation({
    mutationFn: ({ provider, key }: { provider: string; key: string }) =>
      AssistantService.SaveKey(provider, key),
    onSuccess: () => {
      setKeyDraft("");
      setKeyNotice("The key is stored in this machine's protected store.");
      void queryClient.invalidateQueries({ queryKey: assistantSettingsKey });
    },
    onError: (error: Error) => setKeyNotice(error.message),
  });

  const removeKey = useMutation({
    mutationFn: (provider: string) => AssistantService.RemoveKey(provider),
    onSuccess: () => {
      setKeyNotice("The stored key was removed.");
      void queryClient.invalidateQueries({ queryKey: assistantSettingsKey });
    },
    onError: (error: Error) => setKeyNotice(error.message),
  });

  // send runs one message. A follow-up button passes its own text, so a click
  // starts the chat without the owner typing it.
  async function send(message = prompt) {
    const text = message.trim();
    if (!text || sending) return;

    setFailure("");
    setFailedPrompt("");
    setPrompt("");
    setSending(true);
    streaming.current = true;
    // Sending pins the list to the bottom for the sent message and for the
    // whole answer that follows, even if the reader had scrolled up.
    pinnedToBottom.current = true;
    setMessages((current) => [
      ...current,
      { role: "user", text },
      { role: "assistant", text: "" },
    ]);

    try {
      const answer = await AssistantService.Ask(text);
      // The streamed text is the answer; the returned value is the same text
      // once complete, so it replaces the accumulation rather than adding to it.
      setMessages((current) => {
        const next = [...current];
        const last = next[next.length - 1];
        if (last?.role === "assistant")
          next[next.length - 1] = {
            ...last,
            text: answer.Text,
            tools: answer.Tools ?? [],
            stopped: answer.Stopped ?? false,
            suggestions: answer.Suggestions ?? [],
          };
        return next;
      });
      stopped.current = false;
      // The first question names the chat, so the picker reads it again.
      void queryClient.invalidateQueries({ queryKey: assistantSettingsKey });
      void queryClient.invalidateQueries({ queryKey: ["assistant", "chats"] });
    } catch (error) {
      setFailure((error as Error).message);
      setFailedPrompt(text);
      setMessages((current) => {
        const next = [...current];
        if (next[next.length - 1]?.role === "assistant" && next[next.length - 1].text === "") {
          next.pop();
        }
        return next;
      });
    } finally {
      streaming.current = false;
      setSending(false);
    }
  }

  // Stop ends the provider request at once and keeps the text that arrived.
  async function stop() {
    try {
      await AssistantService.Stop();
    } catch {
      // Nothing was running; the answer has already settled.
    }
  }

  if (!open) return null;

  const current = settings.data;
  const provider = providers.data?.find((entry) => entry.ID === draft?.Provider);
  const needsBaseURL = provider?.NeedsBaseURL ?? draft?.Provider === "openai-compatible";
  // The header shows the stored choices, so the form says when it holds
  // something else. Without this, a new provider looks ignored until saved.
  const unsaved =
    !!draft &&
    !!current &&
    (draft.Provider !== current.Provider ||
      draft.Model !== current.Model ||
      draft.BaseURL !== current.BaseURL ||
      draft.DailyLimit !== current.DailyLimit);

  return (
    <div className="fixed inset-0 z-50 flex justify-end">
      <button
        aria-label="Close the assistant"
        className="absolute inset-0 bg-black/40"
        onClick={onClose}
      />
      <aside
        aria-label="Assistant"
        className="relative flex h-full w-[440px] max-w-full flex-col border-l border-border bg-card shadow-xl"
      >
        <header className="flex items-center gap-2 border-b border-border px-4 py-3">
          <Sparkles className="size-4 text-primary" />
          <div className="min-w-0 flex-1">
            <h2 className="text-sm font-semibold">Assistant</h2>
            <p className="truncate text-xs text-muted-foreground">
              {current
                ? `${current.Provider} · ${current.Model || "no model chosen"}${
                    // The count shows without a limit too, so the owner can see
                    // today's use before choosing one.
                    current.DailyLimit > 0
                      ? ` · ${current.UsedToday} of ${current.DailyLimit} today`
                      : ` · ${current.UsedToday} today`
                  }`
                : "Reading settings…"}
            </p>
          </div>
          <Button
            size="sm"
            variant="ghost"
            aria-label="Assistant settings"
            onClick={() => setShowSettings((value) => !value)}
          >
            <Settings2 className="size-4" />
          </Button>
          <Button size="sm" variant="ghost" aria-label="Close the assistant" onClick={onClose}>
            <X className="size-4" />
          </Button>
        </header>

        <div className="flex items-center gap-2 border-b border-border px-4 py-2">
          <Label htmlFor="assistant-chat" className="sr-only">
            Saved chats
          </Label>
          <select
            id="assistant-chat"
            aria-label="Saved chats"
            className="h-7 min-w-0 flex-1 rounded-md border border-border bg-card px-2 text-xs"
            value={chats.data?.find((chat) => chat.Active)?.ID ?? ""}
            disabled={sending || openChat.isPending}
            onChange={(event) => openChat.mutate(event.target.value)}
          >
            {(chats.data ?? []).map((chat) => (
              <option key={chat.ID} value={chat.ID}>
                {chat.Title}
              </option>
            ))}
          </select>
          <Button
            size="sm"
            variant="ghost"
            aria-label="Start a new chat"
            disabled={sending || newChat.isPending}
            onClick={() => newChat.mutate()}
          >
            <MessageSquarePlus className="size-4" />
          </Button>
        </div>

        {showSettings && draft && (
          <section className="space-y-3 border-b border-border bg-muted/20 px-4 py-3">
            <div className="grid grid-cols-2 gap-2">
              <div className="space-y-1">
                <Label htmlFor="assistant-provider">Provider</Label>
                <select
                  id="assistant-provider"
                  className="h-8 w-full rounded-md border border-border bg-card px-2 text-sm"
                  value={draft.Provider}
                  onChange={(event) => {
                    const chosen = event.target.value;
                    // A base URL is only shown for the providers that need one.
                    // Clear it on the others, so a hidden address cannot route
                    // the next request somewhere the owner cannot see.
                    const needsURL =
                      providers.data?.find((entry) => entry.ID === chosen)?.NeedsBaseURL ??
                      chosen === "openai-compatible";
                    setDraft({
                      ...draft,
                      Provider: chosen,
                      BaseURL: needsURL ? draft.BaseURL : "",
                    });
                  }}
                >
                  {(providers.data ?? []).map((entry) => (
                    <option key={entry.ID} value={entry.ID}>
                      {entry.Label}
                    </option>
                  ))}
                </select>
              </div>
              <div className="space-y-1">
                <Label htmlFor="assistant-model">Model</Label>
                <Input
                  id="assistant-model"
                  className="h-8"
                  list="assistant-models"
                  value={draft.Model}
                  onChange={(event) => setDraft({ ...draft, Model: event.target.value })}
                />
                <datalist id="assistant-models">
                  {(provider?.Models ?? []).map((model) => (
                    <option key={model} value={model} />
                  ))}
                </datalist>
              </div>
            </div>

            {needsBaseURL && (
              <div className="space-y-1">
                <Label htmlFor="assistant-base-url">Base URL</Label>
                <Input
                  id="assistant-base-url"
                  className="h-8"
                  placeholder="http://127.0.0.1:11434/v1"
                  value={draft.BaseURL}
                  onChange={(event) => setDraft({ ...draft, BaseURL: event.target.value })}
                />
              </div>
            )}

            <div className="space-y-1">
              <Label htmlFor="assistant-limit">Daily limit (requests, 0 for none)</Label>
              <Input
                id="assistant-limit"
                className="h-8"
                type="number"
                min={0}
                value={draft.DailyLimit}
                onChange={(event) =>
                  setDraft({ ...draft, DailyLimit: Number(event.target.value) || 0 })
                }
              />
            </div>

            <div className="space-y-1">
              <Label htmlFor="assistant-key">
                {draft.Provider} key {current?.KeyStored ? "· a key is stored" : "· no key yet"}
              </Label>
              <div className="flex gap-2">
                <Input
                  id="assistant-key"
                  className="h-8"
                  type="password"
                  autoComplete="off"
                  placeholder={current?.KeyStored ? "Replace the stored key" : "Paste the key"}
                  value={keyDraft}
                  onChange={(event) => setKeyDraft(event.target.value)}
                />
                <Button
                  size="sm"
                  variant="secondary"
                  disabled={!keyDraft.trim() || saveKey.isPending}
                  onClick={() => saveKey.mutate({ provider: draft.Provider, key: keyDraft })}
                >
                  Save
                </Button>
                {current?.KeyStored && (
                  <Button
                    size="sm"
                    variant="ghost"
                    aria-label="Remove the stored key"
                    onClick={() => removeKey.mutate(draft.Provider)}
                  >
                    <Trash2 className="size-4" />
                  </Button>
                )}
              </div>
              <p className="text-xs text-muted-foreground">
                The key goes to this machine&apos;s protected store. It is never written to the
                database, the logs or this window.
              </p>
              {keyNotice && <p className="text-xs text-muted-foreground">{keyNotice}</p>}
            </div>

            <div className="flex items-center justify-between gap-2">
              <p
                className={cn(
                  "text-xs",
                  saveSettings.isError ? "text-destructive" : "text-muted-foreground",
                )}
              >
                {saveSettings.isError
                  ? saveSettings.error.message
                  : unsaved
                    ? "These choices are not saved yet."
                    : provider?.KeyHint
                      ? `A key comes from ${provider.KeyHint}.`
                      : ""}
              </p>
              <Button
                size="sm"
                disabled={saveSettings.isPending}
                onClick={() => saveSettings.mutate(draft)}
              >
                Save settings
              </Button>
            </div>
          </section>
        )}

        <div ref={chatRef} className="flex-1 space-y-3 overflow-y-auto px-4 py-3">
          {messages.length === 0 && (
            <div className="rounded-lg border border-dashed border-border px-4 py-6 text-center">
              <p className="text-sm font-medium">Ask about this machine</p>
              <p className="mt-1 text-xs text-muted-foreground">
                The assistant reads the same engine data as the CLI and can start, stop and create
                things. Every action it takes is recorded as the assistant.
              </p>
            </div>
          )}
          {messages.map((message, index) => (
            <div
              key={index}
              className={cn(
                "rounded-lg px-3 py-2 text-sm",
                message.role === "user"
                  ? "ml-8 bg-primary/10"
                  : "mr-8 border border-border bg-background",
              )}
            >
              <div className="mb-1 flex items-center gap-2">
                <Badge variant="secondary" className="text-[0.65rem] font-normal">
                  {message.role === "user" ? "You" : "Assistant"}
                </Badge>
                {message.role === "assistant" && sending && index === messages.length - 1 && (
                  <span className="text-xs text-muted-foreground">streaming…</span>
                )}
              </div>
              {message.role === "assistant" ? (
                message.text ? (
                  <AssistantMarkdown text={message.text} />
                ) : (
                  <p>…</p>
                )
              ) : (
                <p className="whitespace-pre-wrap break-words">{message.text}</p>
              )}
              {message.tools && message.tools.length > 0 && (
                <p className="mt-1 text-xs text-muted-foreground">
                  Actions: {message.tools.join(", ")}
                </p>
              )}
              {message.stopped && (
                <p className="mt-1 text-xs text-muted-foreground">Stopped by you.</p>
              )}
              {message.role === "assistant" &&
                !sending &&
                index === messages.length - 1 &&
                (message.suggestions?.length ?? 0) > 0 && (
                  <div className="mt-2 flex flex-wrap gap-2">
                    {message.suggestions?.map((suggestion) => (
                      <Button
                        key={suggestion}
                        size="sm"
                        variant="outline"
                        className="h-7 text-xs"
                        onClick={() => void send(suggestion)}
                      >
                        {suggestion}
                      </Button>
                    ))}
                  </div>
                )}
            </div>
          ))}
          {/* A provider error can be a long string with no spaces, such as a
              JSON body or a URL, so it must be allowed to break anywhere. */}
          {failure && (
            <div className="min-w-0 rounded-lg border border-destructive/40 bg-destructive/5 px-3 py-2 text-sm break-words [overflow-wrap:anywhere] text-destructive">
              {failure}
            </div>
          )}
          {failure && failedPrompt && !sending && (
            <div className="flex flex-wrap gap-2">
              <Button
                size="sm"
                variant="outline"
                className="h-7 text-xs"
                onClick={() => void send(failedPrompt)}
              >
                Try again
              </Button>
            </div>
          )}
        </div>

        {pendingApproval && (
          <section
            aria-label="Approve a terminal command"
            className="space-y-2 border-t border-border bg-muted/20 px-4 py-3"
          >
            <p className="text-sm font-medium">Run this command?</p>
            <pre className="overflow-x-auto rounded-md border border-border bg-background px-3 py-2 font-mono text-xs break-all whitespace-pre-wrap">
              {pendingApproval.command}
            </pre>
            {pendingApproval.directory && (
              <p className="text-xs break-all text-muted-foreground">
                In folder: {pendingApproval.directory}
              </p>
            )}
            <p className="text-xs text-muted-foreground">
              A shell command can reach anywhere on this machine, not only this folder. Nothing
              runs until you agree.
            </p>
            <div className="flex gap-2">
              <Button size="sm" onClick={() => void answerApproval(true)}>
                Run command
              </Button>
              <Button
                size="sm"
                variant="outline"
                onClick={() => void answerApproval(false)}
              >
                Refuse
              </Button>
            </div>
          </section>
        )}

        <footer className="border-t border-border px-4 py-3">
          <div className="flex items-end gap-2">
            <textarea
              aria-label="Message the assistant"
              className="min-h-9 flex-1 resize-none rounded-md border border-border bg-background px-3 py-2 text-sm outline-none focus-visible:ring-2 focus-visible:ring-ring"
              rows={2}
              placeholder={
                current?.KeyStored ? "Ask the assistant…" : "Add a key in the settings first"
              }
              value={prompt}
              onChange={(event) => setPrompt(event.target.value)}
              onKeyDown={(event) => {
                if (event.key === "Enter" && !event.shiftKey) {
                  event.preventDefault();
                  void send();
                }
              }}
            />
            {sending ? (
              <Button size="sm" variant="secondary" aria-label="Stop" onClick={() => void stop()}>
                <Square className="size-3" />
              </Button>
            ) : (
              <Button
                size="sm"
                aria-label="Send"
                disabled={!prompt.trim()}
                onClick={() => void send()}
              >
                <Send className="size-4" />
              </Button>
            )}
          </div>
        </footer>
      </aside>
    </div>
  );
}
