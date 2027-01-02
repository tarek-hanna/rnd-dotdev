import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";
import { MarkdownContent } from "./MarkdownContent";

describe("MarkdownContent", () => {
  afterEach(() => {
    vi.restoreAllMocks();
  });

  it("renders headings, inline formatting, lists, and GFM tables", () => {
    const markdown = [
      "# Main Heading",
      "",
      "## Section Heading",
      "",
      "Paragraph with **bold text**, *italic text*, ~~struck~~, and `inlineCode()`.",
      "",
      "- Bullet one",
      "- Bullet two",
      "",
      "1. First step",
      "2. Second step",
      "",
      "| Model | Status |",
      "| --- | --- |",
      "| claude-sonnet-4 | Ready |",
      "| gemini-2.5-pro | Active |",
    ].join("\n");

    const { container } = render(<MarkdownContent text={markdown} />);

    expect(screen.getByRole("heading", { level: 1, name: "Main Heading" })).toBeInTheDocument();
    expect(screen.getByRole("heading", { level: 2, name: "Section Heading" })).toBeInTheDocument();
    expect(container.querySelector("strong")).toHaveTextContent("bold text");
    expect(container.querySelector("em")).toHaveTextContent("italic text");
    expect(container.querySelector("del")).toHaveTextContent("struck");

    const inlineCode = screen.getByText("inlineCode()");
    expect(inlineCode.tagName).toBe("CODE");
    expect(inlineCode.className).toContain("font-mono");

    expect(screen.getByText("Bullet one")).toBeInTheDocument();
    expect(screen.getByText("First step")).toBeInTheDocument();

    const table = screen.getByRole("table");
    expect(table).toBeInTheDocument();
    expect(screen.getByRole("columnheader", { name: "Model" })).toBeInTheDocument();
    expect(screen.getByRole("columnheader", { name: "Status" })).toBeInTheDocument();
    expect(screen.getByRole("cell", { name: "claude-sonnet-4" })).toBeInTheDocument();
    expect(screen.getByRole("cell", { name: "Active" })).toBeInTheDocument();
  });

  it("renders fenced code blocks with language badge and copies code on click", async () => {
    const writeText = vi.fn().mockResolvedValue(undefined);
    Object.defineProperty(navigator, "clipboard", {
      value: { writeText },
      configurable: true,
    });

    const markdown = ["```ts", "const answer: number = 42;", "console.log(answer);", "```"].join(
      "\n",
    );

    render(<MarkdownContent text={markdown} />);

    expect(screen.getByText("ts")).toBeInTheDocument();
    expect(screen.getByText(/const answer: number = 42;/)).toBeInTheDocument();

    const copyButton = screen.getByRole("button", { name: "Copy code" });
    fireEvent.click(copyButton);

    await waitFor(() => {
      expect(writeText).toHaveBeenCalledWith("const answer: number = 42;\nconsole.log(answer);");
    });
    expect(await screen.findByText("Copied")).toBeInTheDocument();
  });

  it("renders safe links with target and rel and blocks raw HTML / javascript XSS", () => {
    const markdown = [
      "[Docs](https://example.com/docs)",
      "",
      "[Anchor](#section-1)",
      "",
      "[Bad Link](javascript:alert(1))",
      "",
      '<script>alert("xss")</script>',
      "",
      '<img src="x" onerror="alert(1)" />',
    ].join("\n");

    const { container } = render(<MarkdownContent text={markdown} />);

    const externalLink = screen.getByRole("link", { name: "Docs" });
    expect(externalLink).toHaveAttribute("href", "https://example.com/docs");
    expect(externalLink).toHaveAttribute("target", "_blank");
    expect(externalLink).toHaveAttribute("rel", "noopener noreferrer");

    const relativeLink = screen.getByRole("link", { name: "Anchor" });
    expect(relativeLink).toHaveAttribute("href", "#section-1");
    expect(relativeLink).not.toHaveAttribute("target");

    expect(screen.queryByRole("link", { name: "Bad Link" })).not.toBeInTheDocument();
    expect(screen.getByText("Bad Link")).toBeInTheDocument();

    expect(container.querySelector("script")).toBeNull();
    expect(container.querySelector("img")).toBeNull();
  });
});
