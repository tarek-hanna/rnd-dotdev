import { render, screen } from "@testing-library/react";
import { describe, expect, it } from "vitest";
import { StatusBadge } from "./StatusBadge";

describe("StatusBadge", () => {
  it("renders running status with emerald badge styles", () => {
    render(<StatusBadge status="running" />);
    const badge = screen.getByText("running").parentElement;
    expect(badge).not.toBeNull();
    expect(badge?.className).toContain("emerald");
  });

  it("renders stopped status with neutral zinc badge styles", () => {
    render(<StatusBadge status="stopped" />);
    const badge = screen.getByText("stopped").parentElement;
    expect(badge).not.toBeNull();
    expect(badge?.className).toContain("zinc");
  });

  it("renders rebuilding status with amber badge styles", () => {
    render(<StatusBadge status="rebuilding" />);
    const badge = screen.getByText("rebuilding").parentElement;
    expect(badge).not.toBeNull();
    expect(badge?.className).toContain("amber");
  });

  it("renders error status with rose badge styles", () => {
    render(<StatusBadge status="error" />);
    const badge = screen.getByText("error").parentElement;
    expect(badge).not.toBeNull();
    expect(badge?.className).toContain("rose");
  });
});
