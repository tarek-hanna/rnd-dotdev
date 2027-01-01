import "@testing-library/jest-dom/vitest";
import { fireEvent, render, screen } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";
import type { WorkspaceSummary } from "../api/types";
import { ToastProvider } from "../context/ToastContext";
import { LaunchAgentModal, type LaunchAgentModalProps } from "./LaunchAgentModal";

function makeWorkspace(name: string, status = "running"): WorkspaceSummary {
  return {
    name,
    status,
    sandbox: `dotdev-${name}`,
    image: "dotdev/openshell-agent:latest",
    path: `/Users/dev/${name}`,
    projectsVolume: `vol-proj-${name}`,
    configVolume: `vol-cfg-${name}`,
    ports: [],
    remotes: [],
  };
}

function renderModal(props: Partial<LaunchAgentModalProps> = {}) {
  const fullProps: LaunchAgentModalProps = {
    open: true,
    onClose: vi.fn(),
    workspaces: [makeWorkspace("api-service"), makeWorkspace("web-app")],
    onCreated: vi.fn(),
    ...props,
  };
  const utils = render(
    <ToastProvider>
      <LaunchAgentModal {...fullProps} />
    </ToastProvider>,
  );
  return {
    ...utils,
    rerenderModal(nextProps: Partial<LaunchAgentModalProps>) {
      const merged = { ...fullProps, ...nextProps };
      utils.rerender(
        <ToastProvider>
          <LaunchAgentModal {...merged} />
        </ToastProvider>,
      );
    },
  };
}

describe("LaunchAgentModal", () => {
  it("preserves in-progress draft when workspaces refresh while open and resets on close+reopen", () => {
    const initialWorkspaces = [makeWorkspace("api-service"), makeWorkspace("web-app")];
    const { rerenderModal } = renderModal({ open: true, workspaces: initialWorkspaces });

    const workspaceSelect = screen.getByLabelText("Workspace") as HTMLSelectElement;
    const titleInput = screen.getByLabelText(/title/i) as HTMLInputElement;
    const workdirInput = screen.getByLabelText("Working Directory") as HTMLInputElement;
    const promptInput = screen.getByLabelText(/initial prompt/i) as HTMLTextAreaElement;
    const autoApproveCheckbox = screen.getByRole("checkbox") as HTMLInputElement;
    const agyButton = screen.getByRole("button", { name: /agy/i });

    expect(workdirInput.value).toBe("/workspace/projects");
    expect(workdirInput.placeholder).toBe("/workspace/projects");

    fireEvent.change(workspaceSelect, { target: { value: "web-app" } });
    expect(workdirInput.value).toBe("/workspace/projects");
    fireEvent.click(agyButton);
    fireEvent.change(titleInput, { target: { value: "Fix flaky integration test" } });
    fireEvent.change(workdirInput, { target: { value: "/workspace/projects/web-app/subpkg" } });
    fireEvent.change(promptInput, { target: { value: "Investigate timeout in auth suite" } });
    fireEvent.click(autoApproveCheckbox);

    // Simulate background fleet refresh delivering a brand-new workspaces array reference.
    const refreshedWorkspaces = [
      makeWorkspace("api-service", "running"),
      makeWorkspace("web-app", "running"),
      makeWorkspace("worker-svc", "stopped"),
    ];
    rerenderModal({ open: true, workspaces: refreshedWorkspaces });

    expect(workspaceSelect.value).toBe("web-app");
    expect(agyButton).toHaveAttribute("aria-pressed", "true");
    expect(titleInput.value).toBe("Fix flaky integration test");
    expect(workdirInput.value).toBe("/workspace/projects/web-app/subpkg");
    expect(promptInput.value).toBe("Investigate timeout in auth suite");
    expect(autoApproveCheckbox.checked).toBe(true);

    // Closing and reopening should reset the form cleanly.
    rerenderModal({ open: false, workspaces: refreshedWorkspaces });
    rerenderModal({ open: true, workspaces: refreshedWorkspaces });

    const reopenedWorkspace = screen.getByLabelText("Workspace") as HTMLSelectElement;
    const reopenedTitle = screen.getByLabelText(/title/i) as HTMLInputElement;
    const reopenedWorkdir = screen.getByLabelText("Working Directory") as HTMLInputElement;
    const reopenedPrompt = screen.getByLabelText(/initial prompt/i) as HTMLTextAreaElement;
    const reopenedCheckbox = screen.getByRole("checkbox") as HTMLInputElement;
    const reopenedOpenCode = screen.getByRole("button", { name: /opencode/i });

    expect(reopenedWorkspace.value).toBe("api-service");
    expect(reopenedOpenCode).toHaveAttribute("aria-pressed", "true");
    expect(reopenedTitle.value).toBe("");
    expect(reopenedWorkdir.value).toBe("/workspace/projects");
    expect(reopenedPrompt.value).toBe("");
    expect(reopenedCheckbox.checked).toBe(false);
  });

  it("fills empty workspace when workspaces load later without overwriting user draft", () => {
    const { rerenderModal } = renderModal({ open: true, workspaces: [] });

    const titleInput = screen.getByLabelText(/title/i) as HTMLInputElement;
    const promptInput = screen.getByLabelText(/initial prompt/i) as HTMLTextAreaElement;

    fireEvent.change(titleInput, { target: { value: "Draft before load" } });
    fireEvent.change(promptInput, { target: { value: "Keep this prompt intact" } });

    rerenderModal({ open: true, workspaces: [makeWorkspace("api-service")] });

    expect((screen.getByLabelText("Workspace") as HTMLSelectElement).value).toBe("api-service");
    expect((screen.getByLabelText("Working Directory") as HTMLInputElement).value).toBe(
      "/workspace/projects",
    );
    expect(titleInput.value).toBe("Draft before load");
    expect(promptInput.value).toBe("Keep this prompt intact");
  });
});
