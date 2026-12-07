import type { ReactNode } from "react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { beforeEach, describe, expect, it, vi } from "vitest";

import * as DownloadsService from "../../bindings/locafy.dev/desktop/internal/downloads/service";
import type { Installable, Job, Update } from "../../bindings/locafy.dev/desktop/internal/downloads/models";
import { DownloadsScreen } from "./downloads";

vi.mock("@wailsio/runtime", () => ({
  Events: {
    On: vi.fn(() => () => undefined),
  },
}));

vi.mock("../../bindings/locafy.dev/desktop/internal/downloads/service", () => ({
  List: vi.fn(),
  Installables: vi.fn(),
  Updates: vi.fn(),
  CheckLatest: vi.fn(),
  InstallVersion: vi.fn(),
  Install: vi.fn(),
  Retry: vi.fn(),
  Cancel: vi.fn(),
  Remove: vi.fn(),
  Uninstall: vi.fn(),
}));

const installable: Installable = {
  kind: "node",
  label: "Node.js 22.14.0",
  version: "22.14.0",
  spec: {
    kind: "node",
    version: "22.14.0",
    url: "https://nodejs.org/dist/v22.14.0/node-v22.14.0-win-x64.zip",
    format: "zip",
    mustContain: "node.exe",
    strip: 1,
    checksumUrl: "https://nodejs.org/dist/v22.14.0/SHASUMS256.txt",
  },
};

const job = (overrides: Partial<Job> = {}): Job => ({
  id: "j1",
  kindId: "node",
  label: "Node.js 22.14.0",
  state: "succeeded",
  progress: 0,
  total: 0,
  error: "",
  targetDir: "C:\\Users\\me\\AppData\\Roaming\\Locafy\\runtimes\\node\\22.14.0",
  createdAt: "2026-11-19T10:00:00Z",
  updatedAt: "2026-11-19T10:01:00Z",
  ...overrides,
});

// The update check is what the catalogue card trusts; nothing installed is its
// default in these tests.
const update = (overrides: Partial<Update> = {}): Update => ({
  kind: "node",
  label: "Node.js 22.14.0",
  latest: "22.14.0",
  source: "catalogue",
  url: "https://nodejs.org/dist/v22.14.0/node-v22.14.0-win-x64.zip",
  installed: "",
  versions: [],
  jobId: "",
  targetDir: "",
  state: "missing",
  ...overrides,
});

function renderWithQuery(ui: ReactNode) {
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false, gcTime: 0 }, mutations: { retry: false } },
  });
  return render(<QueryClientProvider client={client}>{ui}</QueryClientProvider>);
}

beforeEach(() => {
  vi.mocked(DownloadsService.List).mockReset();
  vi.mocked(DownloadsService.List).mockResolvedValue([]);
  vi.mocked(DownloadsService.Installables).mockReset();
  vi.mocked(DownloadsService.Installables).mockResolvedValue([installable]);
  vi.mocked(DownloadsService.InstallVersion).mockReset();
  vi.mocked(DownloadsService.InstallVersion).mockResolvedValue(job());
  vi.mocked(DownloadsService.CheckLatest).mockReset();
  vi.mocked(DownloadsService.CheckLatest).mockResolvedValue({
    checked: 5,
    failed: [],
    checkedAt: "2026-11-30T11:00:00Z",
  });
  vi.mocked(DownloadsService.Retry).mockReset();
  vi.mocked(DownloadsService.Retry).mockResolvedValue(job());
  vi.mocked(DownloadsService.Cancel).mockReset();
  vi.mocked(DownloadsService.Cancel).mockResolvedValue(undefined);
  vi.mocked(DownloadsService.Remove).mockReset();
  vi.mocked(DownloadsService.Remove).mockResolvedValue(undefined);
  vi.mocked(DownloadsService.Uninstall).mockReset();
  vi.mocked(DownloadsService.Uninstall).mockResolvedValue(job().targetDir);
  vi.mocked(DownloadsService.Updates).mockReset();
  vi.mocked(DownloadsService.Updates).mockResolvedValue([update()]);

});

describe("DownloadsScreen", () => {
  it("lists the catalogue and every job with its outcome", async () => {
    vi.mocked(DownloadsService.List).mockResolvedValue([
      job({ state: "running", progress: 5 * 1024 * 1024, total: 30 * 1024 * 1024 }),
      job({ id: "j2", state: "failed", error: "the server answered 502 Bad Gateway" }),
    ]);

    renderWithQuery(<DownloadsScreen />);

    expect((await screen.findAllByText("Node.js 22.14.0")).length).toBeGreaterThan(0);
    await waitFor(() => {
      expect(screen.getByText("Installing…")).toBeInTheDocument();
    });
    expect(screen.getByText(/MB/)).toBeInTheDocument();
    expect(screen.getByText("the server answered 502 Bad Gateway")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Retry" })).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Cancel" })).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Install 22.14.0" })).toBeInTheDocument();
  });

  it("starts an install for a version that is not installed", async () => {
    const user = userEvent.setup();
    vi.mocked(DownloadsService.List).mockResolvedValue([]);

    renderWithQuery(<DownloadsScreen />);

    await user.click(await screen.findByRole("button", { name: "Install 22.14.0" }));
    await waitFor(() => {
      expect(DownloadsService.InstallVersion).toHaveBeenCalledWith("node", "22.14.0");
    });
  });

  it("retries a failed job and removes a finished one", async () => {
    const user = userEvent.setup();
    vi.mocked(DownloadsService.List).mockResolvedValue([
      job({ id: "j2", state: "failed", error: "the server answered 502 Bad Gateway" }),
      job({ id: "j3" }),
    ]);

    renderWithQuery(<DownloadsScreen />);

    await user.click(await screen.findByRole("button", { name: "Retry" }));
    await waitFor(() => {
      expect(DownloadsService.Retry).toHaveBeenCalledWith("j2");
    });

    const removeButtons = await screen.findAllByRole("button", { name: "Remove" });
    await user.click(removeButtons[0]);
    await waitFor(() => {
      expect(DownloadsService.Remove).toHaveBeenCalledWith("j2");
    });
  });

  it("offers the version a vendor check found, and installs that one", async () => {
    const user = userEvent.setup();
    vi.mocked(DownloadsService.Updates).mockResolvedValue([
      update({
        label: "Node.js 24.11.0",
        latest: "24.11.0",
        url: "https://nodejs.org/dist/v24.11.0/node-v24.11.0-win-x64.zip",
        installed: "22.14.0",
        jobId: "j3",
        targetDir: job().targetDir,
        state: "update",
        source: "vendor",
      }),
    ]);

    renderWithQuery(<DownloadsScreen />);

    expect(await screen.findByText("Node.js 24.11.0")).toBeInTheDocument();
    expect(await screen.findByText("Update available")).toBeInTheDocument();
    // The card names the archive the offered version comes from, not the
    // catalogue's.
    expect(screen.getByText(/v24\.11\.0\/node-v24\.11\.0-win-x64\.zip/)).toBeInTheDocument();
    await user.click(await screen.findByRole("button", { name: "Update to 24.11.0" }));
    await waitFor(() => {
      expect(DownloadsService.InstallVersion).toHaveBeenCalledWith("node", "24.11.0");
    });
  });

  it("lists every catalogue version under one card per runtime", async () => {
    const older: Installable = {
      ...installable,
      version: "20.20.2",
      label: "Node.js 20.20.2",
      spec: {
        ...installable.spec,
        version: "20.20.2",
        url: "https://nodejs.org/dist/v20.20.2/node-v20.20.2-win-x64.zip",
      },
    };
    vi.mocked(DownloadsService.Installables).mockResolvedValue([installable, older]);
    vi.mocked(DownloadsService.Updates).mockResolvedValue([update({ versions: ["20.20.2"] })]);

    renderWithQuery(<DownloadsScreen />);

    // One card for the runtime, with both versions offered under it.
    expect(await screen.findByText("Node.js 22.14.0")).toBeInTheDocument();
    // One runtime heading for both versions, not one card per version.
    expect(screen.getAllByText("Node.js", { exact: true })).toHaveLength(1);
    expect(screen.getByRole("button", { name: "Install 22.14.0" })).toBeEnabled();
    expect(screen.getByText("20.20.2")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Installed" })).toBeDisabled();
  });

  it("says which vendors could not be reached", async () => {
    vi.mocked(DownloadsService.CheckLatest).mockResolvedValue({
      checked: 3,
      failed: ["go", "python"],
      checkedAt: "2026-11-30T11:00:00Z",
    });

    renderWithQuery(<DownloadsScreen />);

    expect(await screen.findByText(/Could not reach go, python/)).toBeInTheDocument();
    expect(await screen.findByRole("button", { name: "Install 22.14.0" })).toBeEnabled();
  });

  it("trusts the update check when a managed folder is gone", async () => {
    // The history still holds the succeeded job, but the folder it installed
    // was deleted outside Locafy: the card must offer the install again.
    vi.mocked(DownloadsService.List).mockResolvedValue([job({ id: "j3" })]);
    vi.mocked(DownloadsService.Updates).mockResolvedValue([update()]);

    renderWithQuery(<DownloadsScreen />);

    expect(await screen.findByText("Not installed")).toBeInTheDocument();
    expect(await screen.findByRole("button", { name: "Install 22.14.0" })).toBeEnabled();
  });

  it("treats a current copy from the update check as settled", async () => {
    vi.mocked(DownloadsService.List).mockResolvedValue([]);
    vi.mocked(DownloadsService.Updates).mockResolvedValue([
      update({ installed: "22.14.0", jobId: "j3", targetDir: job().targetDir, state: "current" }),
    ]);

    renderWithQuery(<DownloadsScreen />);

    expect((await screen.findAllByText("Installed")).length).toBeGreaterThan(0);
    expect(await screen.findByRole("button", { name: "Installed" })).toBeDisabled();
  });

  it("detects an outdated managed copy and offers the update", async () => {
    vi.mocked(DownloadsService.List).mockResolvedValue([job({ id: "j3" })]);
    vi.mocked(DownloadsService.Updates).mockResolvedValue([
      {
        kind: "node",
        label: "Node.js 22.14.0",
        latest: "22.14.0",
        source: "catalogue",
        url: "https://nodejs.org/dist/v22.14.0/node-v22.14.0-win-x64.zip",
        installed: "20.11.0",
        versions: ["20.11.0"],
        jobId: "j3",
        targetDir: job().targetDir,
        state: "update",
      },
    ]);

    renderWithQuery(<DownloadsScreen />);

    expect(await screen.findByText("Update available")).toBeInTheDocument();
    expect(await screen.findByRole("button", { name: "Update to 22.14.0" })).toBeInTheDocument();
    expect(screen.getByText(/Updating adds/)).toBeInTheDocument();
    expect(screen.getByText("20.11.0", { exact: false })).toBeInTheDocument();
  });

  it("uninstalls a managed runtime and says where the files went", async () => {
    const user = userEvent.setup();
    vi.mocked(DownloadsService.List).mockResolvedValue([job({ id: "j3" })]);

    renderWithQuery(<DownloadsScreen />);

    await user.click(await screen.findByRole("button", { name: "Uninstall" }));
    expect(await screen.findByText("Uninstall Node.js 22.14.0?")).toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "Delete folder" }));
    await waitFor(() => {
      expect(DownloadsService.Uninstall).toHaveBeenCalledWith("j3");
    });
    const banner = await screen.findByRole("status");
    expect(banner).toHaveTextContent("Deleted Node.js 22.14.0");
    expect(banner).toHaveTextContent("runtimes\\node\\22.14.0");
  });

  it("shows an empty state when nothing is installed yet", async () => {
    vi.mocked(DownloadsService.Installables).mockResolvedValue([]);

    renderWithQuery(<DownloadsScreen />);

    expect(await screen.findByText(/The catalogue has nothing for this machine yet/)).toBeInTheDocument();
    expect(screen.getByText(/Nothing has been installed yet/)).toBeInTheDocument();
  });

  it("folds a runtime card and the history away", async () => {
    const user = userEvent.setup();
    vi.mocked(DownloadsService.List).mockResolvedValue([job()]);

    renderWithQuery(<DownloadsScreen />);

    // A card folds its versions and archive away, keeping its name and state.
    const card = await screen.findByRole("button", { name: "Node.js" });
    expect(card).toHaveAttribute("aria-expanded", "true");
    expect(screen.getByRole("button", { name: "Install 22.14.0" })).toBeInTheDocument();
    await user.click(card);
    expect(card).toHaveAttribute("aria-expanded", "false");
    expect(screen.queryByRole("button", { name: "Install 22.14.0" })).not.toBeInTheDocument();
    expect(screen.getByText("Not installed")).toBeInTheDocument();

    // The history folds under its heading, so old rows stop pushing the
    // catalogue down.
    const history = await screen.findByRole("button", { name: "History" });
    expect(screen.getByRole("button", { name: "Uninstall" })).toBeInTheDocument();
    await user.click(history);
    expect(history).toHaveAttribute("aria-expanded", "false");
    expect(screen.queryByRole("button", { name: "Uninstall" })).not.toBeInTheDocument();
    expect(screen.getByText("History")).toBeInTheDocument();
  });
});
