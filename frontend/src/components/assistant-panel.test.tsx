import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { act, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { beforeEach, describe, expect, it, vi } from "vitest";

import * as AssistantService from "../../bindings/locafy.dev/desktop/internal/assistant/service";
import type { Settings } from "../../bindings/locafy.dev/desktop/internal/assistant/models";
import { AssistantPanel } from "./assistant-panel";

const handlers = new Map<string, (event: { data: unknown }) => void>();

vi.mock("@wailsio/runtime", () => ({
  Events: {
    On: (name: string, callback: (event: { data: unknown }) => void) => {
      handlers.set(name, callback);
      return () => handlers.delete(name);
    },
  },
}));

vi.mock("../../bindings/locafy.dev/desktop/internal/assistant/service", () => ({
  Settings: vi.fn(),
  Providers: vi.fn(),
  SaveSettings: vi.fn(),
  SaveKey: vi.fn(),
  RemoveKey: vi.fn(),
  Ask: vi.fn(),
  Stop: vi.fn(),
  History: vi.fn(),
  NewChat: vi.fn(),
  Chats: vi.fn(),
  OpenChat: vi.fn(),
  ApproveCommand: vi.fn(),
  RefuseCommand: vi.fn(),
}));

const settings: Settings = {
  Provider: "anthropic",
  Model: "claude-test",
  BaseURL: "",
  DailyLimit: 20,
  KeyStored: true,
  UsedToday: 3,
};

function renderPanel() {
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false, gcTime: 0 }, mutations: { retry: false } },
  });
  return render(
    <QueryClientProvider client={client}>
      <AssistantPanel open onClose={() => {}} />
    </QueryClientProvider>,
  );
}

// jsdom has no layout, so the chat list reports no height. Give it one, so a
// scroll to the bottom means scrollTop becomes the full height. The height
// can grow, as it does when streamed text passes the visible area.
function fakeChatHeight(panel: HTMLElement) {
  const list = panel.querySelector<HTMLElement>(".overflow-y-auto");
  if (!list) throw new Error("chat list not found");
  let height = 500;
  Object.defineProperties(list, {
    scrollHeight: { configurable: true, get: () => height },
    clientHeight: { configurable: true, get: () => 100 },
  });
  return { list, grow: (next: number) => { height = next; } };
}

beforeEach(() => {
  handlers.clear();
  vi.mocked(AssistantService.Settings).mockResolvedValue(settings);
  vi.mocked(AssistantService.History).mockResolvedValue([]);
  vi.mocked(AssistantService.Chats).mockResolvedValue([
    { ID: "c1", Title: "New chat", CreatedAt: "2026-12-14T10:00:00Z", Active: true },
  ]);
  vi.mocked(AssistantService.OpenChat).mockResolvedValue([]);
  vi.mocked(AssistantService.NewChat).mockResolvedValue({
    ID: "c2",
    Title: "New chat",
    CreatedAt: "2026-12-14T11:00:00Z",
    Active: true,
  });
  vi.mocked(AssistantService.Providers).mockResolvedValue([
    {
      ID: "anthropic",
      Label: "Anthropic",
      Models: ["claude-test"],
      NeedsBaseURL: false,
      KeyHint: "console.anthropic.com",
    },
  ]);
  vi.mocked(AssistantService.Ask).mockResolvedValue({
    Text: "Hello there",
    Provider: "anthropic",
    Model: "claude-test",
    Tools: null,
    Stopped: false,
    Suggestions: ["What is running now?"],
  });
  vi.mocked(AssistantService.ApproveCommand).mockResolvedValue(true);
  vi.mocked(AssistantService.RefuseCommand).mockResolvedValue(true);
});

describe("AssistantPanel", () => {
  it("shows the provider, the model and today's count", async () => {
    renderPanel();

    expect(await screen.findByText("anthropic · claude-test · 3 of 20 today")).toBeInTheDocument();
  });

  it("shows the saved chat when the panel opens", async () => {
    vi.mocked(AssistantService.History).mockResolvedValue([
      {
        Role: "user",
        Text: "how many projects?",
        Tools: null,
        Suggestions: null,
        Stopped: false,
      },
      {
        Role: "assistant",
        Text: "There are four.",
        Tools: ["locafy_list_projects"],
        Suggestions: ["Which one is linked?"],
        Stopped: false,
      },
    ]);

    renderPanel();

    expect(await screen.findByText("how many projects?")).toBeInTheDocument();
    expect(await screen.findByText("There are four.")).toBeInTheDocument();
    expect(screen.getByText("Actions: locafy_list_projects")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Which one is linked?" })).toBeInTheDocument();
  });

  it("scrolls to the newest message when the panel opens the first time", async () => {
    vi.mocked(AssistantService.History).mockResolvedValue([
      { Role: "user", Text: "how many projects?", Tools: null, Suggestions: null, Stopped: false },
      { Role: "assistant", Text: "There are four.", Tools: null, Suggestions: null, Stopped: false },
    ]);
    const { container } = renderPanel();
    const { list } = fakeChatHeight(container);
    list.scrollTop = 0;

    expect(await screen.findByText("There are four.")).toBeInTheDocument();
    await waitFor(() => expect(list.scrollTop).toBe(500));
  });

  it("scrolls to the bottom when a new message is sent", async () => {
    const { container } = renderPanel();
    await screen.findByText("anthropic · claude-test · 3 of 20 today");
    const { list } = fakeChatHeight(container);
    list.scrollTop = 0;

    fireEvent.change(screen.getByLabelText("Message the assistant"), {
      target: { value: "Say hello" },
    });
    fireEvent.click(screen.getByLabelText("Send"));

    expect(await screen.findByText("Say hello")).toBeInTheDocument();
    await waitFor(() => expect(list.scrollTop).toBe(500));
  });

  it("keeps following as the answer streams in after a send", async () => {
    type Answer = Awaited<ReturnType<typeof AssistantService.Ask>>;
    let finish: (answer: Answer) => void = () => {};
    vi.mocked(AssistantService.Ask).mockReturnValue(
      new Promise<Answer>((resolve) => {
        finish = resolve;
      }) as ReturnType<typeof AssistantService.Ask>,
    );
    const { container } = renderPanel();
    await screen.findByText("anthropic · claude-test · 3 of 20 today");
    const { list, grow } = fakeChatHeight(container);
    list.scrollTop = 0;

    fireEvent.change(screen.getByLabelText("Message the assistant"), {
      target: { value: "Tell a long story" },
    });
    fireEvent.click(screen.getByLabelText("Send"));
    await waitFor(() => expect(list.scrollTop).toBe(500));

    // The text grows past the visible area. Each step moves the bottom.
    grow(900);
    act(() => handlers.get("assistant:delta")?.({ data: { text: "First part. " } }));
    await waitFor(() => expect(list.scrollTop).toBe(900));

    grow(1400);
    act(() => handlers.get("assistant:delta")?.({ data: { text: "Second part." } }));
    await waitFor(() => expect(list.scrollTop).toBe(1400));

    act(() =>
      finish({
        Text: "First part. Second part.",
        Provider: "anthropic",
        Model: "claude-test",
        Tools: [],
        Stopped: false,
        Suggestions: [],
      }),
    );
    await waitFor(() => expect(list.scrollTop).toBe(1400));
  });

  it("stops following when the reader scrolls up", async () => {
    type Answer = Awaited<ReturnType<typeof AssistantService.Ask>>;
    let finish: (answer: Answer) => void = () => {};
    vi.mocked(AssistantService.Ask).mockReturnValue(
      new Promise<Answer>((resolve) => {
        finish = resolve;
      }) as ReturnType<typeof AssistantService.Ask>,
    );
    const { container } = renderPanel();
    await screen.findByText("anthropic · claude-test · 3 of 20 today");
    const { list, grow } = fakeChatHeight(container);

    fireEvent.change(screen.getByLabelText("Message the assistant"), {
      target: { value: "Tell a long story" },
    });
    fireEvent.click(screen.getByLabelText("Send"));
    await waitFor(() => expect(list.scrollTop).toBe(500));

    list.scrollTop = 0;
    fireEvent.scroll(list);

    grow(900);
    act(() => handlers.get("assistant:delta")?.({ data: { text: "More text" } }));
    await screen.findByText(/More text/);
    expect(list.scrollTop).toBe(0);

    act(() =>
      finish({
        Text: "More text",
        Provider: "anthropic",
        Model: "claude-test",
        Tools: [],
        Stopped: false,
        Suggestions: [],
      }),
    );
    await screen.findByText("More text");
  });

  it("opens an earlier chat from the saved list", async () => {
    vi.mocked(AssistantService.Chats).mockResolvedValue([
      { ID: "c2", Title: "New chat", CreatedAt: "2026-12-14T11:00:00Z", Active: true },
      { ID: "c1", Title: "an earlier question?", CreatedAt: "2026-12-14T10:00:00Z", Active: false },
    ]);
    vi.mocked(AssistantService.OpenChat).mockResolvedValue([
      {
        Role: "user",
        Text: "an earlier question?",
        Tools: null,
        Suggestions: null,
        Stopped: false,
      },
    ]);

    renderPanel();

    // Wait for the list of chats before choosing one.
    await screen.findByRole("option", { name: "an earlier question?" });
    fireEvent.change(screen.getByLabelText("Saved chats"), { target: { value: "c1" } });

    await waitFor(() => expect(AssistantService.OpenChat).toHaveBeenCalledWith("c1"));
    expect(await screen.findByText("an earlier question?", { selector: "p" })).toBeInTheDocument();
  });

  it("starts a new chat from the header", async () => {
    vi.mocked(AssistantService.History).mockResolvedValue([
      { Role: "user", Text: "an old question?", Tools: null, Suggestions: null, Stopped: false },
    ]);

    renderPanel();
    expect(await screen.findByText("an old question?")).toBeInTheDocument();

    fireEvent.click(screen.getByLabelText("Start a new chat"));

    await waitFor(() => expect(AssistantService.NewChat).toHaveBeenCalled());
    expect(screen.queryByText("an old question?")).not.toBeInTheDocument();
  });

  it("shows today's count when no limit is set", async () => {
    vi.mocked(AssistantService.Settings).mockResolvedValue({ ...settings, DailyLimit: 0 });

    renderPanel();

    expect(await screen.findByText("anthropic · claude-test · 3 today")).toBeInTheDocument();
  });

  it("grows the answer as the stream arrives and settles on the final text", async () => {
    let finish: (answer: {
      Text: string;
      Provider: string;
      Model: string;
      Tools: string[] | null;
      Stopped: boolean;
      Suggestions: string[] | null;
    }) => void = () => {};
    vi.mocked(AssistantService.Ask).mockReturnValue(
      new Promise((resolve) => {
        finish = resolve;
      }) as ReturnType<typeof AssistantService.Ask>,
    );

    renderPanel();
    await screen.findByText("anthropic · claude-test · 3 of 20 today");

    fireEvent.change(screen.getByLabelText("Message the assistant"), {
      target: { value: "Say hello" },
    });
    fireEvent.click(screen.getByLabelText("Send"));

    expect(await screen.findByText("Say hello")).toBeInTheDocument();

    act(() => {
      handlers.get("assistant:delta")?.({ data: { text: "Hel" } });
      handlers.get("assistant:delta")?.({ data: { text: "lo" } });
    });
    expect(await screen.findByText("Hello")).toBeInTheDocument();

    act(() =>
      finish({
        Text: "Hello there",
        Provider: "anthropic",
        Model: "claude-test",
        Tools: [],
        Stopped: false,
        Suggestions: [],
      }),
    );
    await waitFor(() => expect(screen.getByText("Hello there")).toBeInTheDocument());
  });

  it("stops a running answer and keeps the part that arrived", async () => {
    let finish: (answer: {
      Text: string;
      Provider: string;
      Model: string;
      Tools: string[] | null;
      Stopped: boolean;
      Suggestions: string[] | null;
    }) => void = () => {};
    vi.mocked(AssistantService.Ask).mockReturnValue(
      new Promise((resolve) => {
        finish = resolve;
      }) as ReturnType<typeof AssistantService.Ask>,
    );
    vi.mocked(AssistantService.Stop).mockResolvedValue(undefined);

    renderPanel();
    await screen.findByText("anthropic · claude-test · 3 of 20 today");

    fireEvent.change(screen.getByLabelText("Message the assistant"), {
      target: { value: "Tell me a long story" },
    });
    fireEvent.click(screen.getByLabelText("Send"));

    fireEvent.click(await screen.findByLabelText("Stop"));
    await waitFor(() => expect(AssistantService.Stop).toHaveBeenCalled());

    act(() =>
      finish({
        Text: "Half an",
        Provider: "anthropic",
        Model: "claude-test",
        Tools: [],
        Stopped: true,
        Suggestions: [],
      }),
    );
    await waitFor(() => expect(screen.getByText("Half an")).toBeInTheDocument());
    expect(screen.getByText("Stopped by you.")).toBeInTheDocument();
  });

  it("reports a refusal from the engine instead of an empty answer", async () => {
    vi.mocked(AssistantService.Ask).mockRejectedValue(
      new Error("the assistant has used its 20 requests for today"),
    );

    renderPanel();
    await screen.findByText("anthropic · claude-test · 3 of 20 today");

    fireEvent.change(screen.getByLabelText("Message the assistant"), {
      target: { value: "Hello?" },
    });
    fireEvent.click(screen.getByLabelText("Send"));

    expect(
      await screen.findByText("the assistant has used its 20 requests for today"),
    ).toBeInTheDocument();
  });

  it("says when the settings form holds something not yet saved", async () => {
    renderPanel();
    await screen.findByText("anthropic · claude-test · 3 of 20 today");

    fireEvent.click(screen.getByLabelText("Assistant settings"));
    fireEvent.change(await screen.findByLabelText("Model"), {
      target: { value: "claude-other" },
    });

    expect(screen.getByText("These choices are not saved yet.")).toBeInTheDocument();
    // The header keeps the stored choices until the form is saved.
    expect(screen.getByText("anthropic · claude-test · 3 of 20 today")).toBeInTheDocument();
  });

  it("does not keep a hidden base URL when the provider stops needing one", async () => {
    vi.mocked(AssistantService.Settings).mockResolvedValue({
      ...settings,
      Provider: "openai-compatible",
      Model: "stub",
      BaseURL: "http://127.0.0.1:9123/v1",
    });
    vi.mocked(AssistantService.Providers).mockResolvedValue([
      { ID: "anthropic", Label: "Anthropic", Models: [], NeedsBaseURL: false, KeyHint: "" },
      {
        ID: "openai-compatible",
        Label: "OpenAI-compatible",
        Models: [],
        NeedsBaseURL: true,
        KeyHint: "",
      },
    ]);
    vi.mocked(AssistantService.SaveSettings).mockResolvedValue({
      ...settings,
      Provider: "anthropic",
      Model: "claude-test",
      BaseURL: "",
    });

    renderPanel();
    await screen.findByText("openai-compatible · stub · 3 of 20 today");

    fireEvent.click(screen.getByLabelText("Assistant settings"));
    fireEvent.change(await screen.findByLabelText("Provider"), {
      target: { value: "anthropic" },
    });
    fireEvent.click(screen.getByText("Save settings"));

    await waitFor(() =>
      expect(AssistantService.SaveSettings).toHaveBeenCalledWith(
        expect.objectContaining({ Provider: "anthropic", BaseURL: "" }),
      ),
    );
  });

  it("shows a save error next to the settings button", async () => {
    vi.mocked(AssistantService.SaveSettings).mockRejectedValue(
      new Error("an OpenAI-compatible endpoint needs its base URL"),
    );

    renderPanel();
    await screen.findByText("anthropic · claude-test · 3 of 20 today");

    fireEvent.click(screen.getByLabelText("Assistant settings"));
    fireEvent.click(await screen.findByText("Save settings"));

    expect(
      await screen.findByText("an OpenAI-compatible endpoint needs its base URL"),
    ).toBeInTheDocument();
  });

  it("saves a key without ever showing the stored one", async () => {
    vi.mocked(AssistantService.SaveKey).mockResolvedValue(undefined);
    renderPanel();
    await screen.findByText("anthropic · claude-test · 3 of 20 today");

    fireEvent.click(screen.getByLabelText("Assistant settings"));
    const field = await screen.findByLabelText(/anthropic key/);
    expect(field).toHaveAttribute("type", "password");

    fireEvent.change(field, { target: { value: "sk-ant-new" } });
    fireEvent.click(screen.getByText("Save"));

    await waitFor(() =>
      expect(AssistantService.SaveKey).toHaveBeenCalledWith("anthropic", "sk-ant-new"),
    );
    expect(
      await screen.findByText("The key is stored in this machine's protected store."),
    ).toBeInTheDocument();
  });

  it("starts a chat from a follow-up the answer offers", async () => {
    renderPanel();
    await screen.findByText("anthropic · claude-test · 3 of 20 today");

    fireEvent.change(screen.getByLabelText("Message the assistant"), {
      target: { value: "Say hello" },
    });
    fireEvent.click(screen.getByLabelText("Send"));

    fireEvent.click(await screen.findByRole("button", { name: "What is running now?" }));

    await waitFor(() =>
      expect(AssistantService.Ask).toHaveBeenLastCalledWith("What is running now?"),
    );
    // The suggestion is now the sent message, as well as the button of the
    // answer that arrived after it.
    await waitFor(() =>
      expect(screen.getAllByText("What is running now?").length).toBeGreaterThan(1),
    );
  });

  it("offers to send a failed message again", async () => {
    vi.mocked(AssistantService.Ask).mockRejectedValueOnce(
      new Error("the provider answered 402: no credit"),
    );

    renderPanel();
    await screen.findByText("anthropic · claude-test · 3 of 20 today");

    fireEvent.change(screen.getByLabelText("Message the assistant"), {
      target: { value: "Say hello" },
    });
    fireEvent.click(screen.getByLabelText("Send"));

    fireEvent.click(await screen.findByRole("button", { name: "Try again" }));

    await waitFor(() => expect(AssistantService.Ask).toHaveBeenCalledTimes(2));
    expect(AssistantService.Ask).toHaveBeenLastCalledWith("Say hello");
  });

  it("shows the exact terminal command and runs it only after approval", async () => {
    renderPanel();
    await screen.findByText("anthropic · claude-test · 3 of 20 today");

    act(() =>
      handlers.get("assistant:approval")?.({
        data: { id: "a1", command: "echo hi && rm -rf build", directory: "C:\\Projects\\Demo" },
      }),
    );

    expect(await screen.findByText("echo hi && rm -rf build")).toBeInTheDocument();
    expect(screen.getByText(/In folder:/)).toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: "Run command" }));

    await waitFor(() => expect(AssistantService.ApproveCommand).toHaveBeenCalledWith("a1"));
    expect(AssistantService.RefuseCommand).not.toHaveBeenCalled();
    await waitFor(() => expect(screen.queryByText("echo hi && rm -rf build")).not.toBeInTheDocument());
  });

  it("refuses a terminal command when the owner refuses", async () => {
    renderPanel();
    await screen.findByText("anthropic · claude-test · 3 of 20 today");

    act(() =>
      handlers.get("assistant:approval")?.({
        data: { id: "a2", command: "netstat -ano", directory: "C:\\Projects\\Demo" },
      }),
    );

    expect(await screen.findByText("netstat -ano")).toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: "Refuse" }));

    await waitFor(() => expect(AssistantService.RefuseCommand).toHaveBeenCalledWith("a2"));
    expect(AssistantService.ApproveCommand).not.toHaveBeenCalled();
    await waitFor(() => expect(screen.queryByText("netstat -ano")).not.toBeInTheDocument());
  });
});
