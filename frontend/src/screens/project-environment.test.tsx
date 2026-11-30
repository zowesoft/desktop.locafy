import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { render, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { beforeEach, describe, expect, it, vi } from "vitest";

import * as ApplicationsService from "../../bindings/locafy.dev/desktop/internal/applications/service";
import * as EnvironmentService from "../../bindings/locafy.dev/desktop/internal/environment/service";
import type { Variable } from "../../bindings/locafy.dev/desktop/internal/environment/models";
import type { Application } from "../../bindings/locafy.dev/desktop/internal/applications/models";
import type { Project } from "../../bindings/locafy.dev/desktop/internal/projects/models";
import { ProjectEnvironmentTab } from "./project-tabs";

vi.mock("react-router-dom", async (importOriginal) => ({
  ...(await importOriginal<typeof import("react-router-dom")>()),
  useOutletContext: () => ({ ID: "p1", Name: "shop" }) as Project,
}));

vi.mock("../../bindings/locafy.dev/desktop/internal/environment/service", () => ({
  List: vi.fn(),
  Set: vi.fn(),
  Remove: vi.fn(),
  Preview: vi.fn(),
}));

vi.mock("../../bindings/locafy.dev/desktop/internal/applications/service", () => ({
  List: vi.fn(),
}));

const variable = (overrides: Partial<Variable> = {}): Variable => ({
  id: "v1",
  projectID: "p1",
  applicationID: "",
  key: "DB_HOST",
  value: "127.0.0.1",
  scope: "project",
  createdAt: "2026-11-30T10:00:00Z",
  updatedAt: "2026-11-30T10:00:00Z",
  ...overrides,
});

const application = (overrides: Partial<Application> = {}): Application =>
  ({
    ID: "a1",
    ProjectID: "p1",
    Name: "api",
    Directory: "api",
    StartCommand: "npm run dev",
    Status: "stopped",
    DependsOn: [],
    ...overrides,
  }) as Application;

function renderTab() {
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false, gcTime: 0 }, mutations: { retry: false } },
  });
  render(
    <QueryClientProvider client={client}>
      <ProjectEnvironmentTab />
    </QueryClientProvider>,
  );
}

beforeEach(() => {
  vi.mocked(EnvironmentService.List).mockReset();
  vi.mocked(EnvironmentService.Set).mockReset();
  vi.mocked(EnvironmentService.Remove).mockReset();
  vi.mocked(EnvironmentService.Preview).mockReset();
  vi.mocked(ApplicationsService.List).mockReset();

  vi.mocked(ApplicationsService.List).mockResolvedValue([application()]);
  vi.mocked(EnvironmentService.Preview).mockResolvedValue([]);
  vi.mocked(EnvironmentService.List).mockResolvedValue([
    variable(),
    variable({ id: "v2", key: "APP_ENV", value: "local", scope: "project" }),
    variable({ id: "v3", key: "DB_HOST", value: "db.internal", scope: "application", applicationID: "a1" }),
  ]);
});

describe("ProjectEnvironmentTab", () => {
  it("lists the project's variables and their scope", async () => {
    renderTab();

    expect(await screen.findByText("APP_ENV")).toBeInTheDocument();
    const table = screen.getByRole("table");
    expect(within(table).getByText("127.0.0.1")).toBeInTheDocument();
    expect(within(table).queryByText("db.internal")).toBeNull();
    expect(within(table).getAllByText("Project").length).toBeGreaterThan(0);
  });

  it("saves a new project variable without an application", async () => {
    const user = userEvent.setup();
    vi.mocked(EnvironmentService.Set).mockResolvedValue(variable({ id: "v9", key: "MAIL_HOST" }));
    renderTab();

    await user.click(await screen.findByRole("button", { name: /Add variable/ }));
    await user.type(screen.getByLabelText("Name"), "MAIL_HOST");
    await user.type(screen.getByLabelText("Value"), "127.0.0.1");
    await user.click(screen.getByRole("button", { name: "Add variable" }));

    expect(EnvironmentService.Set).toHaveBeenCalledWith(
      expect.objectContaining({
        id: "",
        projectID: "p1",
        applicationID: "",
        key: "MAIL_HOST",
        value: "127.0.0.1",
      }),
    );
  });

  it("shows an application's effective values and what it overrides", async () => {
    const user = userEvent.setup();
    vi.mocked(EnvironmentService.Preview).mockResolvedValue([
      { key: "DB_HOST", value: "db.internal", scope: "application", source: "stored", overridden: "project" },
      { key: "APP_ENV", value: "local", scope: "project", source: "stored", overridden: "" },
    ]);
    renderTab();

    await user.click(await screen.findByRole("button", { name: "application" }));

    expect(await screen.findByText("What api sees")).toBeInTheDocument();
    expect(await screen.findByText("overrides project")).toBeInTheDocument();
  });

  it("shows an application's .env values as read-only rows", async () => {
    const user = userEvent.setup();
    vi.mocked(EnvironmentService.Preview).mockResolvedValue([
      { key: "API_URL", value: "http://localhost:3000", scope: "file", source: "file", overridden: "" },
      { key: "APP_ENV", value: "local", scope: "application", source: "stored", overridden: "" },
    ]);
    renderTab();

    await user.click(await screen.findByRole("button", { name: "application" }));

    expect(await screen.findByText("from .env")).toBeInTheDocument();
    expect(within(screen.getByRole("table")).getByText("API_URL")).toBeInTheDocument();
    // Only the stored row can be edited or removed; the file's value cannot.
    expect(screen.getAllByTitle("Delete variable")).toHaveLength(1);
    expect(screen.getAllByTitle("Edit variable")).toHaveLength(1);
  });
});
