import "@testing-library/jest-dom/vitest";
import { render, screen } from "@testing-library/react";
import { describe, expect, it } from "vitest";
import { AgentBadge, AgentStatusBadge } from "./AgentBadge";

describe("AgentBadge", () => {
  it("renders opencode with emerald badge styles", () => {
    render(<AgentBadge agent="opencode" />);
    const badge = screen.getByText("OpenCode").parentElement;
    expect(badge).not.toBeNull();
    expect(badge?.className).toContain("emerald");
    expect(badge).toHaveAttribute("data-agent", "opencode");
  });

  it("renders agy with sky badge styles", () => {
    render(<AgentBadge agent="agy" />);
    const badge = screen.getByText("Agy").parentElement;
    expect(badge).not.toBeNull();
    expect(badge?.className).toContain("sky");
    expect(badge).toHaveAttribute("data-agent", "agy");
  });

  it("renders copilot with violet badge styles", () => {
    render(<AgentBadge agent="copilot" />);
    const badge = screen.getByText("Copilot").parentElement;
    expect(badge).not.toBeNull();
    expect(badge?.className).toContain("violet");
    expect(badge).toHaveAttribute("data-agent", "copilot");
  });
});

describe("AgentStatusBadge", () => {
  it("renders working status with sky styles", () => {
    render(<AgentStatusBadge status="working" />);
    const badge = screen.getByText("Working").parentElement;
    expect(badge).not.toBeNull();
    expect(badge?.className).toContain("sky");
  });

  it("renders waiting_approval and waiting_input with amber styles", () => {
    const { rerender } = render(<AgentStatusBadge status="waiting_approval" />);
    expect(screen.getByText("Needs Approval").parentElement?.className).toContain("amber");

    rerender(<AgentStatusBadge status="waiting_input" />);
    expect(screen.getByText("Needs Input").parentElement?.className).toContain("amber");
  });

  it("renders idle, failed, and archived with semantic styles", () => {
    const { rerender } = render(<AgentStatusBadge status="idle" />);
    expect(screen.getByText("Idle").parentElement?.className).toContain("emerald");

    rerender(<AgentStatusBadge status="failed" />);
    expect(screen.getByText("Failed").parentElement?.className).toContain("rose");

    rerender(<AgentStatusBadge status="archived" />);
    expect(screen.getByText("Archived").parentElement?.className).toContain("zinc");
  });
});
