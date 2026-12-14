import type { ReactNode } from "react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { MemoryRouter } from "react-router-dom";
import { beforeEach, describe, expect, it, vi } from "vitest";

import * as DialogsService from "../../bindings/locafy.dev/desktop/internal/dialogs/service";
import * as ApplicationsService from "../../bindings/locafy.dev/desktop/internal/applications/service";
import * as ProjectsService from "../../bindings/locafy.dev/desktop/internal/projects/service";
import type { Project } from "../../bindings/locafy.dev/desktop/internal/projects/models";
import { Actor } from "../../bindings/locafy.dev/desktop/internal/activity/models";
import type { Application } from "../../bindings/locafy.dev/desktop/internal/applications/models";
import { notificationsKey } from "@/components/top-bar-status";
import { ProjectsScreen } from "./projects";

vi.mock("../../bindings/locafy.dev/desktop/internal/dialogs/service", () => ({
  ChooseFolder: vi.fn(),
}));

vi.mock("@wailsio/runtime", () => ({
  Events: {
    On: vi.fn(() => () => undefined),
  },
}));

vi.mock("../../bindings/locafy.dev/desktop/internal/applications/service", () => ({
  Lifecycles: vi.fn(),
  Detect: vi.fn(),
  Create: vi.fn(),
  List: vi.fn(),
}));

vi.mock("../../bindings/locafy.dev/desktop/internal/projects/service", () => ({
  List: vi.fn(),
  Create: vi.fn(),
  Link: vi.fn(),
  Rename: vi.fn(),
  ChangeRoot: vi.fn(),
  Remove: vi.fn(),
  RemoveWithFiles: vi.fn(),
  WorkspaceDir: vi.fn(),
  SetWorkspaceDir: vi.fn(),
  ScanFolder: vi.fn(),
  LinkMany: vi.fn(),
}));

const project = (overrides: Partial<Project> = {}): Project => ({
  ID: "p1",
  Name: "Etugora",
  RootPath: "C:\\Users\\dev\\AppData\\Roaming\\Locafy\\projects\\etugora",
  Description: "",
  Kind: "managed",
  Status: "active",
  LifecycleState: "stopped",
  CreatedAt: "2026-11-14T09:00:00Z",
  UpdatedAt: "2026-11-14T09:00:00Z",
  ...overrides,
});

function renderWithQuery(ui: ReactNode) {
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false, gcTime: 0 }, mutations: { retry: false } },
  });

  return render(
    <QueryClientProvider client={client}>
      <MemoryRouter>{ui}</MemoryRouter>
    </QueryClientProvider>,
  );
}

beforeEach(() => {
  for (const fn of Object.values(ProjectsService)) {
    vi.mocked(fn).mockReset();
  }
  vi.mocked(DialogsService.ChooseFolder).mockReset();
  vi.mocked(ApplicationsService.Lifecycles).mockReset();
  vi.mocked(ApplicationsService.Lifecycles).mockResolvedValue({});
  vi.mocked(ApplicationsService.Detect).mockReset();
  vi.mocked(ApplicationsService.Detect).mockResolvedValue([]);
  vi.mocked(ApplicationsService.Create).mockReset();
  vi.mocked(ApplicationsService.List).mockReset();
  vi.mocked(ApplicationsService.List).mockResolvedValue([]);
  vi.mocked(ProjectsService.WorkspaceDir).mockResolvedValue(
    "C:\\Users\\dev\\AppData\\Roaming\\Locafy\\projects",
  );
  vi.mocked(ProjectsService.List).mockResolvedValue([]);
});

describe("ProjectsScreen", () => {
  it("invites a first project and names the workspace", async () => {
    renderWithQuery(<ProjectsScreen />);

    expect(await screen.findByText("No projects yet")).toBeInTheDocument();
    expect(
      await screen.findByText("C:\\Users\\dev\\AppData\\Roaming\\Locafy\\projects"),
    ).toBeInTheDocument();
    expect(screen.getByText(/folder and files stay where they are/i)).toBeInTheDocument();
  });

  it("lists managed and linked projects with their folders", async () => {
    vi.mocked(ProjectsService.List).mockResolvedValue([
      project(),
      project({ ID: "p2", Name: "checkout", Kind: "linked", RootPath: "D:\\work\\checkout" }),
    ]);

    renderWithQuery(<ProjectsScreen />);

    expect(await screen.findByText("Etugora")).toBeInTheDocument();
    expect(screen.getByText("Managed")).toBeInTheDocument();
    expect(screen.getByText("Linked")).toBeInTheDocument();
    expect(screen.getByText("D:\\work\\checkout")).toBeInTheDocument();
    expect(screen.getByText("2 projects")).toBeInTheDocument();
  });

  it("opens a project's workspace from its card", async () => {
    vi.mocked(ProjectsService.List).mockResolvedValue([project()]);

    renderWithQuery(<ProjectsScreen />);

    expect(await screen.findByRole("link", { name: "Etugora" })).toHaveAttribute(
      "href",
      "/projects/p1",
    );
    expect(screen.getByRole("link", { name: "Open Etugora" })).toHaveAttribute(
      "href",
      "/projects/p1",
    );
  });

  it("states each project's lifecycle in words", async () => {
    vi.mocked(ProjectsService.List).mockResolvedValue([
      project(),
      project({ ID: "p2", Name: "checkout", LifecycleState: "running" }),
    ]);

    renderWithQuery(<ProjectsScreen />);

    const cards = await screen.findAllByRole("listitem");
    expect(within(cards[0]).getByText("Stopped")).toBeInTheDocument();
    expect(within(cards[1]).getByText("Running")).toBeInTheDocument();
  });

  it("prefers the state derived from the applications over the stored word", async () => {
    vi.mocked(ProjectsService.List).mockResolvedValue([project()]);
    vi.mocked(ApplicationsService.Lifecycles).mockResolvedValue({ p1: "partial" });

    renderWithQuery(<ProjectsScreen />);

    const cards = await screen.findAllByRole("listitem");
    expect(within(cards[0]).getByText("Partially running")).toBeInTheDocument();
    expect(within(cards[0]).queryByText("Stopped")).not.toBeInTheDocument();
  });

  it("summarizes the portfolio in a row of stats", async () => {
    vi.mocked(ProjectsService.List).mockResolvedValue([
      project(),
      project({ ID: "p2", Name: "checkout", LifecycleState: "running" }),
      project({ ID: "p3", Name: "billing", LifecycleState: "error" }),
    ]);

    renderWithQuery(<ProjectsScreen />);

    expect(await screen.findByRole("group", { name: "Total Projects: 3" })).toBeInTheDocument();
    expect(screen.getByRole("group", { name: "Running: 1" })).toBeInTheDocument();
    expect(screen.getByRole("group", { name: "Stopped: 1" })).toBeInTheDocument();
    expect(screen.getByRole("group", { name: "With Issues: 1" })).toBeInTheDocument();
  });

  it("offers a quick start tile beside the last project", async () => {
    const user = userEvent.setup();
    vi.mocked(ProjectsService.List).mockResolvedValue([project()]);

    renderWithQuery(<ProjectsScreen />);

    expect(await screen.findByText("Quick Start")).toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "New Project" }));
    expect(await screen.findByLabelText("Project name")).toBeInTheDocument();
  });

  it("filters projects by name or folder", async () => {
    const user = userEvent.setup();
    vi.mocked(ProjectsService.List).mockResolvedValue([
      project(),
      project({ ID: "p2", Name: "checkout", Kind: "linked", RootPath: "D:\\work\\shop" }),
    ]);

    renderWithQuery(<ProjectsScreen />);

    const filter = await screen.findByRole("searchbox", { name: "Filter projects" });
    await user.type(filter, "shop");

    expect(screen.getByText("checkout")).toBeInTheDocument();
    expect(screen.queryByText("Etugora")).toBeNull();
    expect(screen.getByText("1 of 2 projects")).toBeInTheDocument();

    await user.clear(filter);
    await user.type(filter, "nothing");

    expect(screen.getByText(/No project matches/)).toBeInTheDocument();
  });

  it("offers no filter before a project exists", async () => {
    renderWithQuery(<ProjectsScreen />);

    await screen.findByText("No projects yet");
    expect(screen.queryByRole("searchbox", { name: "Filter projects" })).toBeNull();
  });

  it("creates a managed project from a name", async () => {
    const user = userEvent.setup();
    vi.mocked(ProjectsService.Create).mockResolvedValue(project());

    renderWithQuery(<ProjectsScreen />);

    await user.click(screen.getByRole("button", { name: "New project" }));
    await user.type(await screen.findByLabelText("Project name"), "Etugora");
    await user.click(screen.getByRole("button", { name: "Create project" }));

    expect(ProjectsService.Create).toHaveBeenCalledWith("Etugora");
  });

  it("refreshes the notifications bell after a project action", async () => {
    const user = userEvent.setup();
    const client = new QueryClient({
      defaultOptions: { queries: { retry: false, gcTime: 0 }, mutations: { retry: false } },
    });
    const invalidate = vi.spyOn(client, "invalidateQueries");
    vi.mocked(ProjectsService.Create).mockResolvedValue(project());

    render(
      <QueryClientProvider client={client}>
        <MemoryRouter>
          <ProjectsScreen />
        </MemoryRouter>
      </QueryClientProvider>,
    );

    await user.click(screen.getByRole("button", { name: "New project" }));
    await user.type(await screen.findByLabelText("Project name"), "Etugora");
    await user.click(screen.getByRole("button", { name: "Create project" }));

    await waitFor(() => expect(invalidate).toHaveBeenCalledWith({ queryKey: notificationsKey }));
  });

  it("links an existing folder by path", async () => {
    const user = userEvent.setup();
    vi.mocked(ProjectsService.Link).mockResolvedValue(
      project({ Kind: "linked", RootPath: "D:\\work\\checkout" }),
    );

    renderWithQuery(<ProjectsScreen />);

    await user.click(screen.getByRole("button", { name: "Link folder" }));
    await user.type(await screen.findByLabelText("Folder path"), "D:\\work\\checkout");
    await user.click(screen.getByRole("button", { name: "Link folder" }));

    expect(ProjectsService.Link).toHaveBeenCalledWith("D:\\work\\checkout");
  });

  it("fills the folder from the native picker", async () => {
    const user = userEvent.setup();
    vi.mocked(DialogsService.ChooseFolder).mockResolvedValue("D:\\work\\picked");
    vi.mocked(ProjectsService.Link).mockResolvedValue(
      project({ Kind: "linked", RootPath: "D:\\work\\picked" }),
    );

    renderWithQuery(<ProjectsScreen />);

    await user.click(screen.getByRole("button", { name: "Link folder" }));
    await user.click(await screen.findByRole("button", { name: /Browse/ }));

    expect(await screen.findByLabelText("Folder path")).toHaveValue("D:\\work\\picked");
    expect(DialogsService.ChooseFolder).toHaveBeenCalledWith("Link an existing folder");

    await user.click(screen.getByRole("button", { name: "Link folder" }));

    expect(ProjectsService.Link).toHaveBeenCalledWith("D:\\work\\picked");
  });

  it("keeps what was typed when the picker is cancelled", async () => {
    const user = userEvent.setup();
    vi.mocked(DialogsService.ChooseFolder).mockResolvedValue("");

    renderWithQuery(<ProjectsScreen />);

    await user.click(screen.getByRole("button", { name: "Link folder" }));
    await user.type(await screen.findByLabelText("Folder path"), "D:\\work\\typed");
    await user.click(screen.getByRole("button", { name: /Browse/ }));

    expect(DialogsService.ChooseFolder).toHaveBeenCalled();
    expect(screen.getByLabelText("Folder path")).toHaveValue("D:\\work\\typed");
    expect(screen.queryByRole("alert")).toBeNull();
  });

  it("reports a picker that fails", async () => {
    const user = userEvent.setup();
    vi.mocked(DialogsService.ChooseFolder).mockRejectedValue(new Error("no window to attach to"));

    renderWithQuery(<ProjectsScreen />);

    await user.click(screen.getByRole("button", { name: "Link folder" }));
    await user.click(await screen.findByRole("button", { name: /Browse/ }));

    expect(await screen.findByRole("alert")).toHaveTextContent("no window to attach to");
  });

  it("offers the picker when changing a linked project's folder", async () => {
    const user = userEvent.setup();
    vi.mocked(ProjectsService.List).mockResolvedValue([
      project({ ID: "p2", Name: "checkout", Kind: "linked", RootPath: "D:\\work\\checkout" }),
    ]);
    vi.mocked(DialogsService.ChooseFolder).mockResolvedValue("D:\\work\\moved");

    renderWithQuery(<ProjectsScreen />);

    await user.click(await screen.findByRole("button", { name: "More for checkout" }));
    await user.click(await screen.findByRole("menuitem", { name: "Change folder" }));
    await user.click(await screen.findByRole("button", { name: /Browse/ }));

    expect(await screen.findByLabelText("Folder path")).toHaveValue("D:\\work\\moved");
    expect(DialogsService.ChooseFolder).toHaveBeenCalledWith("Change project folder");
  });

  it("offers no picker when only naming a new project", async () => {
    const user = userEvent.setup();

    renderWithQuery(<ProjectsScreen />);

    await user.click(screen.getByRole("button", { name: "New project" }));
    await screen.findByLabelText("Project name");

    expect(screen.queryByRole("button", { name: /Browse/ })).toBeNull();
  });

  it("asks before deleting and keeps the folder unless it is chosen", async () => {
    const user = userEvent.setup();
    vi.mocked(ProjectsService.List).mockResolvedValue([project()]);
    vi.mocked(ProjectsService.Remove).mockResolvedValue(undefined);

    renderWithQuery(<ProjectsScreen />);

    await user.click(await screen.findByRole("button", { name: "More for Etugora" }));
    await user.click(await screen.findByRole("menuitem", { name: "Delete" }));

    expect(await screen.findByText("Delete Etugora?")).toBeInTheDocument();
    expect(screen.getByText(/domains it holds are released/i)).toBeInTheDocument();
    // A managed project may also lose the folder it owns.
    expect(screen.getByLabelText("Also delete the folder")).not.toBeChecked();

    await user.click(screen.getByRole("button", { name: "Delete" }));

    await waitFor(() => expect(ProjectsService.Remove).toHaveBeenCalledWith("p1"));
    expect(ProjectsService.RemoveWithFiles).not.toHaveBeenCalled();
  });

  it("deletes a managed project's folder only when the operator asks", async () => {
    const user = userEvent.setup();
    vi.mocked(ProjectsService.List).mockResolvedValue([project()]);
    vi.mocked(ProjectsService.RemoveWithFiles).mockResolvedValue(undefined);

    renderWithQuery(<ProjectsScreen />);

    await user.click(await screen.findByRole("button", { name: "More for Etugora" }));
    await user.click(await screen.findByRole("menuitem", { name: "Delete" }));
    await user.click(await screen.findByLabelText("Also delete the folder"));

    expect(screen.getByText(/cannot be undone/i)).toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "Delete project and folder" }));

    await waitFor(() =>
      expect(ProjectsService.RemoveWithFiles).toHaveBeenCalledWith(Actor.ActorUser, "p1"),
    );
  });

  it("offers no folder option for a linked project", async () => {
    const user = userEvent.setup();
    vi.mocked(ProjectsService.List).mockResolvedValue([
      project({ ID: "p2", Name: "checkout", Kind: "linked", RootPath: "D:\\work\\checkout" }),
    ]);

    renderWithQuery(<ProjectsScreen />);

    await user.click(await screen.findByRole("button", { name: "More for checkout" }));
    await user.click(await screen.findByRole("menuitem", { name: "Delete" }));

    expect(await screen.findByText("Delete checkout?")).toBeInTheDocument();
    expect(screen.queryByLabelText("Also delete the folder")).toBeNull();
    expect(screen.getByText(/folder always stays/i)).toBeInTheDocument();
  });

  it("renames without touching the folder", async () => {
    const user = userEvent.setup();
    vi.mocked(ProjectsService.List).mockResolvedValue([project()]);
    vi.mocked(ProjectsService.Rename).mockResolvedValue(project({ Name: "Platform" }));

    renderWithQuery(<ProjectsScreen />);

    await user.click(await screen.findByRole("button", { name: "More for Etugora" }));
    await user.click(await screen.findByRole("menuitem", { name: "Rename" }));
    const field = await screen.findByLabelText("Project name");
    await user.clear(field);
    await user.type(field, "Platform");
    await user.click(screen.getByRole("button", { name: "Save" }));

    expect(ProjectsService.Rename).toHaveBeenCalledWith("p1", "Platform");
  });

  it("offers a folder change for linked projects only", async () => {
    const user = userEvent.setup();
    vi.mocked(ProjectsService.List).mockResolvedValue([
      project(),
      project({ ID: "p2", Name: "checkout", Kind: "linked", RootPath: "D:\\work\\checkout" }),
    ]);

    renderWithQuery(<ProjectsScreen />);

    await user.click(await screen.findByRole("button", { name: "More for checkout" }));
    expect(await screen.findByRole("menuitem", { name: "Change folder" })).toBeInTheDocument();
    await user.keyboard("{Escape}");

    await user.click(await screen.findByRole("button", { name: "More for Etugora" }));
    expect(screen.queryByRole("menuitem", { name: "Change folder" })).not.toBeInTheDocument();
  });

  it("reports a rejected action inside the dialog", async () => {
    const user = userEvent.setup();
    vi.mocked(ProjectsService.Create).mockRejectedValue(
      new Error("another project already uses this directory"),
    );

    renderWithQuery(<ProjectsScreen />);

    await user.click(screen.getByRole("button", { name: "New project" }));
    await user.type(await screen.findByLabelText("Project name"), "Etugora");
    await user.click(screen.getByRole("button", { name: "Create project" }));

    expect(await screen.findByRole("alert")).toHaveTextContent(
      "another project already uses this directory",
    );
  });

  it("imports a batch of folders and hides the ones without a marker", async () => {
    const user = userEvent.setup();
    vi.mocked(ProjectsService.ScanFolder).mockResolvedValue({
      Root: { Path: "C:\\laragon\\www", Name: "www", Marker: "" },
      Children: [
        { Path: "C:\\laragon\\www\\etugora", Name: "etugora", Marker: "composer.json" },
        { Path: "C:\\laragon\\www\\checkout", Name: "checkout", Marker: "package.json" },
        { Path: "C:\\laragon\\www\\uploads", Name: "uploads", Marker: "" },
      ],
    });
    vi.mocked(ProjectsService.LinkMany).mockResolvedValue([
      { Path: "C:\\laragon\\www\\etugora", Error: "" },
      { Path: "C:\\laragon\\www\\checkout", Error: "" },
    ]);

    renderWithQuery(<ProjectsScreen />);

    await user.click(screen.getByRole("button", { name: "Import folder" }));
    await user.type(await screen.findByLabelText("Folder path"), "C:\\laragon\\www");
    await user.click(screen.getByRole("button", { name: "Scan" }));

    expect(await screen.findByText("3 folders found")).toBeInTheDocument();
    expect(
      screen.getByRole("radio", { name: "Import folders inside as separate projects" }),
    ).toBeChecked();
    expect(screen.getByRole("checkbox", { name: "etugora" })).toBeInTheDocument();
    expect(screen.queryByRole("checkbox", { name: "uploads" })).not.toBeInTheDocument();

    await user.click(screen.getByRole("checkbox", { name: "Show folders without a marker" }));
    expect(screen.getByRole("checkbox", { name: "uploads" })).toBeInTheDocument();

    await user.click(screen.getByRole("checkbox", { name: "checkout" }));
    expect(screen.getByRole("button", { name: "Import 1 project" })).toBeInTheDocument();
    await user.click(screen.getByRole("checkbox", { name: "checkout" }));
    expect(screen.getByRole("button", { name: "Import 2 projects" })).toBeInTheDocument();

    await user.click(screen.getByRole("button", { name: "Import 2 projects" }));

    expect(ProjectsService.LinkMany).toHaveBeenCalledWith([
      "C:\\laragon\\www\\etugora",
      "C:\\laragon\\www\\checkout",
    ]);
    expect(screen.queryByText("Import projects from a folder")).not.toBeInTheDocument();
    await waitFor(() => expect(ProjectsService.List).toHaveBeenCalledTimes(2));
  });

  it("imports the selected folder as one project with its applications", async () => {
    const user = userEvent.setup();
    vi.mocked(ProjectsService.ScanFolder).mockResolvedValue({
      Root: { Path: "C:\\Projects\\Etugora", Name: "Etugora", Marker: "package.json" },
      Children: [
        {
          Path: "C:\\Projects\\Etugora\\admin.etugora.frontend",
          Name: "admin.etugora.frontend",
          Marker: "package.json",
        },
        {
          Path: "C:\\Projects\\Etugora\\user.etugora.frontend",
          Name: "user.etugora.frontend",
          Marker: "package.json",
        },
      ],
    });
    vi.mocked(ProjectsService.Link).mockResolvedValue(
      project({ ID: "p9", Name: "Etugora", RootPath: "C:\\Projects\\Etugora" }),
    );
    vi.mocked(ApplicationsService.Detect).mockResolvedValue([
      {
        Name: "etugora-workspace-root",
        Directory: ".",
        Language: "JavaScript",
        Framework: "",
        Marker: "package.json",
        StartCommand: "",
      },
      {
        Name: "admin.etugora.frontend",
        Directory: "admin.etugora.frontend",
        Language: "TypeScript",
        Framework: "Next.js",
        Marker: "package.json",
        StartCommand: "npm run dev",
      },
      {
        Name: "user.etugora.frontend",
        Directory: "user.etugora.frontend",
        Language: "TypeScript",
        Framework: "Next.js",
        Marker: "package.json",
        StartCommand: "npm run dev",
      },
    ]);
    vi.mocked(ApplicationsService.List).mockResolvedValue([]);
    vi.mocked(ApplicationsService.Create).mockResolvedValue({} as Application);

    renderWithQuery(<ProjectsScreen />);

    await user.click(screen.getByRole("button", { name: "Import folder" }));
    await user.type(await screen.findByLabelText("Folder path"), "C:\\Projects\\Etugora");
    await user.click(screen.getByRole("button", { name: "Scan" }));

    // The root carries a project marker, so it is offered as one project first.
    expect(
      await screen.findByRole("radio", { name: "Import Etugora as one project" }),
    ).toBeChecked();
    expect(screen.queryByRole("checkbox", { name: "admin.etugora.frontend" })).not.toBeInTheDocument();

    await user.click(screen.getByRole("button", { name: "Import Etugora" }));

    expect(await screen.findByText("Applications in Etugora")).toBeInTheDocument();
    expect(ProjectsService.Link).toHaveBeenCalledWith("C:\\Projects\\Etugora");
    expect(ApplicationsService.Detect).toHaveBeenCalledWith("p9");

    // The workspace root itself is not an application of its own here.
    expect(screen.getByRole("checkbox", { name: "etugora-workspace-root" })).not.toBeChecked();
    expect(screen.getByRole("checkbox", { name: "admin.etugora.frontend" })).toBeChecked();
    expect(screen.getByRole("checkbox", { name: "user.etugora.frontend" })).toBeChecked();

    await user.click(screen.getByRole("checkbox", { name: "user.etugora.frontend" }));
    await user.click(await screen.findByRole("button", { name: "Add 1 application" }));

    expect(ApplicationsService.Create).toHaveBeenCalledTimes(1);
    const [, input] = vi.mocked(ApplicationsService.Create).mock.calls[0];
    expect(input.Directory).toBe("admin.etugora.frontend");
    expect(input.Source).toBe("detected");
    expect(screen.queryByText("Applications in Etugora")).not.toBeInTheDocument();
  });

  it("adds only what is missing when the folder is already a project", async () => {
    const user = userEvent.setup();
    vi.mocked(ProjectsService.ScanFolder).mockResolvedValue({
      Root: { Path: "C:\\Projects\\Etugora", Name: "Etugora", Marker: "package.json" },
      Children: [],
    });
    vi.mocked(ProjectsService.Link).mockRejectedValue(
      new Error("another project already uses this directory"),
    );
    vi.mocked(ProjectsService.List).mockResolvedValue([
      project({ ID: "p9", Name: "Etugora", RootPath: "C:\\projects\\etugora" }),
    ]);
    vi.mocked(ApplicationsService.Detect).mockResolvedValue([
      {
        Name: "admin.etugora.frontend",
        Directory: "admin.etugora.frontend",
        Language: "TypeScript",
        Framework: "Next.js",
        Marker: "package.json",
        StartCommand: "npm run dev",
      },
    ]);
    vi.mocked(ApplicationsService.List).mockResolvedValue([
      { Directory: "admin.etugora.frontend" } as Application,
    ]);

    renderWithQuery(<ProjectsScreen />);

    await user.click(screen.getByRole("button", { name: "Import folder" }));
    await user.type(await screen.findByLabelText("Folder path"), "C:\\Projects\\Etugora");
    await user.click(screen.getByRole("button", { name: "Scan" }));
    await user.click(await screen.findByRole("button", { name: "Import Etugora" }));

    expect(await screen.findByText("Applications in Etugora")).toBeInTheDocument();
    // The already recorded application is not offered again.
    expect(ApplicationsService.Detect).toHaveBeenCalledWith("p9");
    expect(screen.queryByRole("checkbox", { name: "admin.etugora.frontend" })).not.toBeInTheDocument();
    expect(
      await screen.findByText("Every application Locafy found here is already registered."),
    ).toBeInTheDocument();
    expect(ApplicationsService.Create).not.toHaveBeenCalled();

    await user.click(screen.getByRole("button", { name: "Done" }));
    expect(screen.queryByText("Applications in Etugora")).not.toBeInTheDocument();
  });

  it("fills the parent folder from the native picker", async () => {
    const user = userEvent.setup();
    vi.mocked(DialogsService.ChooseFolder).mockResolvedValue("C:\\laragon\\www");

    renderWithQuery(<ProjectsScreen />);

    await user.click(screen.getByRole("button", { name: "Import folder" }));
    await user.click(await screen.findByRole("button", { name: /Browse/ }));

    expect(await screen.findByLabelText("Folder path")).toHaveValue("C:\\laragon\\www");
    expect(DialogsService.ChooseFolder).toHaveBeenCalledWith("Scan folders inside this parent");
  });

  it("keeps folders that failed to import listed with the reason", async () => {
    const user = userEvent.setup();
    vi.mocked(ProjectsService.ScanFolder).mockResolvedValue({
      Root: { Path: "C:\\laragon\\www", Name: "www", Marker: "" },
      Children: [
        { Path: "C:\\laragon\\www\\etugora", Name: "etugora", Marker: "composer.json" },
        { Path: "C:\\laragon\\www\\broken", Name: "broken", Marker: "package.json" },
      ],
    });
    vi.mocked(ProjectsService.LinkMany).mockResolvedValue([
      { Path: "C:\\laragon\\www\\etugora", Error: "" },
      { Path: "C:\\laragon\\www\\broken", Error: "another project already uses this directory" },
    ]);

    renderWithQuery(<ProjectsScreen />);

    await user.click(screen.getByRole("button", { name: "Import folder" }));
    await user.type(await screen.findByLabelText("Folder path"), "C:\\laragon\\www");
    await user.click(screen.getByRole("button", { name: "Scan" }));
    await user.click(await screen.findByRole("button", { name: "Import 2 projects" }));

    expect(await screen.findByRole("alert")).toHaveTextContent(
      "broken: another project already uses this directory",
    );
    expect(screen.getByText("Import projects from a folder")).toBeInTheDocument();
    expect(screen.getByRole("checkbox", { name: "broken" })).toBeInTheDocument();
    expect(screen.queryByRole("checkbox", { name: "etugora" })).not.toBeInTheDocument();
  });

  it("reports a rejected scan inside the dialog", async () => {
    const user = userEvent.setup();
    vi.mocked(ProjectsService.ScanFolder).mockRejectedValue(
      new Error("the selected directory does not exist"),
    );

    renderWithQuery(<ProjectsScreen />);

    await user.click(screen.getByRole("button", { name: "Import folder" }));
    await user.type(await screen.findByLabelText("Folder path"), "C:\\gone");
    await user.click(screen.getByRole("button", { name: "Scan" }));

    expect(await screen.findByRole("alert")).toHaveTextContent(
      "the selected directory does not exist",
    );
  });
});
