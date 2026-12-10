import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { render, screen } from "@testing-library/react";
import { beforeEach, describe, expect, it, vi } from "vitest";

import * as ApplicationsService from "../../bindings/locafy.dev/desktop/internal/applications/service";
import * as ServicesService from "../../bindings/locafy.dev/desktop/internal/services/service";
import { ProjectProcesses } from "./project-processes";

vi.mock("../../bindings/locafy.dev/desktop/internal/applications/service", () => ({
  Processes: vi.fn(),
}));

vi.mock("../../bindings/locafy.dev/desktop/internal/services/service", () => ({
  Processes: vi.fn(),
}));

const application = {
  ID: "a1",
  Name: "Web server",
  Kind: "application",
  Status: "running",
  PID: 4242,
  Port: 3000,
  StartedAt: new Date(Date.now() - 90_000).toISOString(),
  Health: "healthy",
  CPUPercent: 3.5,
  MemoryBytes: 2 * 1024 ** 2,
  Measured: true,
};

const service = {
  ID: "s1",
  Name: "Mailpit",
  Kind: "service",
  Status: "running",
  PID: 5151,
  Port: 1025,
  StartedAt: new Date(Date.now() - 3_600_000).toISOString(),
  Health: "healthy",
  CPUPercent: 0,
  MemoryBytes: 0,
  Measured: false,
};

function renderProcesses() {
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false, gcTime: 0 } },
  });
  render(
    <QueryClientProvider client={client}>
      <ProjectProcesses projectID="p1" />
    </QueryClientProvider>,
  );
}

beforeEach(() => {
  vi.mocked(ApplicationsService.Processes).mockResolvedValue([]);
  vi.mocked(ServicesService.Processes).mockResolvedValue([]);
});

describe("ProjectProcesses", () => {
  it("lists an application and a service together with their identifiers", async () => {
    vi.mocked(ApplicationsService.Processes).mockResolvedValue([application]);
    vi.mocked(ServicesService.Processes).mockResolvedValue([service]);

    renderProcesses();

    expect(await screen.findByText("Web server")).toBeInTheDocument();
    expect(screen.getByText("Mailpit")).toBeInTheDocument();
    expect(screen.getByText("Application")).toBeInTheDocument();
    expect(screen.getByText("Service")).toBeInTheDocument();
    expect(screen.getByText("4242")).toBeInTheDocument();
    expect(screen.getByText("5151")).toBeInTheDocument();
    expect(screen.getByText("3000")).toBeInTheDocument();
    expect(screen.getByText("1025")).toBeInTheDocument();
    expect(screen.getByText("3.5%")).toBeInTheDocument();
    expect(screen.getByText("2 MB")).toBeInTheDocument();
    expect(screen.getAllByText("running")).toHaveLength(2);
  });

  it("leaves a service's usage blank rather than showing a measured zero", async () => {
    vi.mocked(ServicesService.Processes).mockResolvedValue([service]);

    renderProcesses();

    await screen.findByText("Mailpit");
    // PID and port carry values; CPU, memory and the start time fill the rest
    // of the row's numbers, so the dashes are counted rather than guessed.
    const dashes = screen.getAllByText("—");
    expect(dashes.length).toBeGreaterThanOrEqual(2);
    expect(screen.queryByText("0.0%")).not.toBeInTheDocument();
  });

  it("says that no process is running when the project runs nothing", async () => {
    renderProcesses();

    expect(await screen.findByText("No process is running")).toBeInTheDocument();
  });
});
