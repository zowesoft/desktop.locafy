import { render, screen } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import { AssistantMarkdown } from "./assistant-markdown";

describe("AssistantMarkdown", () => {
  it("renders a table as a table, not as raw pipes", () => {
    render(
      <AssistantMarkdown
        text={"There are **4 projects**:\n\n| Name | Kind |\n|---|---|\n| CLI Check | managed |\n"}
      />,
    );

    expect(screen.getByRole("table")).toBeInTheDocument();
    expect(screen.getByRole("columnheader", { name: "Name" })).toBeInTheDocument();
    expect(screen.getByRole("cell", { name: "CLI Check" })).toBeInTheDocument();
    expect(screen.getByText("4 projects")).toHaveClass("font-semibold");
    expect(screen.queryByText(/\|---\|/)).not.toBeInTheDocument();
    expect(screen.queryByText(/\*\*4 projects\*\*/)).not.toBeInTheDocument();
  });

  it("renders bullet and numbered lists as lists", () => {
    render(<AssistantMarkdown text={"Notes:\n- one\n- two\n\n1. first\n2. second\n"} />);

    expect(screen.getAllByRole("list")).toHaveLength(2);
    expect(screen.getAllByRole("listitem").map((item) => item.textContent)).toEqual([
      "one",
      "two",
      "first",
      "second",
    ]);
  });

  it("renders a fenced block as code and keeps its text", () => {
    render(<AssistantMarkdown text={"```bash\nlocafy status\n```"} />);

    expect(screen.getByText("locafy status").tagName).toBe("CODE");
    expect(screen.queryByText(/```/)).not.toBeInTheDocument();
  });

  it("renders inline code, italics and safe links", () => {
    render(
      <AssistantMarkdown text={"Use `locafy status` and see *the docs* at [here](https://locafy.dev)."} />,
    );

    expect(screen.getByText("locafy status").tagName).toBe("CODE");
    expect(screen.getByText("the docs").tagName).toBe("EM");
    expect(screen.getByRole("link", { name: "here" })).toHaveAttribute(
      "href",
      "https://locafy.dev",
    );
  });

  it("does not make a link from a script address", () => {
    render(<AssistantMarkdown text={"[click](javascript:alert(1))"} />);

    expect(screen.queryByRole("link")).not.toBeInTheDocument();
    expect(screen.getByText("click")).toBeInTheDocument();
  });
});
