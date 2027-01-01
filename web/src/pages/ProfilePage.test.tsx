import "@testing-library/jest-dom/vitest";
import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { ActiveSession, ProfileResponse } from "../api/types";
import { AuthProvider } from "../context/AuthContext";
import { RouterProvider } from "../context/RouterContext";
import { ToastProvider } from "../context/ToastContext";
import { ProfilePage } from "./ProfilePage";

function resolveRequestUrl(input: RequestInfo | URL): string {
  if (typeof input === "string") {
    return input;
  }
  if (input instanceof URL) {
    return input.toString();
  }
  return input.url;
}

function jsonResponse(body: unknown, status = 200): Response {
  return new Response(JSON.stringify(body), {
    status,
    headers: { "Content-Type": "application/json" },
  });
}

const MAC_SESSION: ActiveSession = {
  id: "sess-mac-1",
  device: "MacBook Pro (Chrome)",
  via: "local",
  createdAt: "2027-01-01T08:00:00Z",
  lastSeenAt: "2027-01-01T11:30:00Z",
  expiresAt: "2027-01-08T08:00:00Z",
  current: false,
};

const IPHONE_SESSION: ActiveSession = {
  id: "sess-iphone-2",
  device: "iPhone 16 Pro (Safari)",
  via: "remote",
  tailscaleUser: "alice@example.ts.net",
  createdAt: "2027-01-01T09:15:00Z",
  lastSeenAt: "2027-01-01T12:00:00Z",
  expiresAt: "2027-01-08T09:15:00Z",
  current: true,
};

function makeProfile(sessions: ActiveSession[] = [MAC_SESSION, IPHONE_SESSION]): ProfileResponse {
  return {
    username: "Alice Dev",
    email: "alice@example.com",
    alias: "dotdev-signing",
    pubKey: "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAITestKey alice@example.com",
    hasSigningKey: true,
    session: {
      id: IPHONE_SESSION.id,
      device: IPHONE_SESSION.device,
      via: "remote",
      expiresAt: IPHONE_SESSION.expiresAt,
      tailscaleUser: IPHONE_SESSION.tailscaleUser,
    },
    sessions,
  };
}

function renderProfilePage() {
  return render(
    <RouterProvider>
      <AuthProvider>
        <ToastProvider>
          <ProfilePage />
        </ToastProvider>
      </AuthProvider>
    </RouterProvider>,
  );
}

describe("ProfilePage Active Devices", () => {
  beforeEach(() => {
    window.history.replaceState(null, "", "/profile");
  });

  afterEach(() => {
    vi.restoreAllMocks();
    window.history.replaceState(null, "", "/");
  });

  it("renders multiple active devices including Mac local and iPhone remote with This device badge", async () => {
    vi.spyOn(globalThis, "fetch").mockImplementation(async (input) => {
      const url = resolveRequestUrl(input);
      if (url === "/api/auth/me") {
        return jsonResponse({
          authenticated: true,
          readOnly: false,
          via: "remote",
          tailscaleUser: "alice@example.ts.net",
          hostCapabilities: { editors: true },
        });
      }
      if (url === "/api/profile") {
        return jsonResponse(makeProfile());
      }
      return jsonResponse({ error: "not found" }, 404);
    });

    renderProfilePage();

    expect(await screen.findByText("Active Devices")).toBeInTheDocument();
    expect(screen.getByText("MacBook Pro (Chrome)")).toBeInTheDocument();
    expect(screen.getByText("iPhone 16 Pro (Safari)")).toBeInTheDocument();
    expect(screen.getByText("This device")).toBeInTheDocument();
    expect(screen.getByText("Local")).toBeInTheDocument();
    expect(screen.getByText("Tailscale")).toBeInTheDocument();
    expect(screen.getAllByText("alice@example.ts.net").length).toBeGreaterThanOrEqual(1);
    expect(screen.getAllByText(/Paired:/i)).toHaveLength(2);
    expect(screen.getAllByText(/Last active:/i)).toHaveLength(2);
    expect(screen.getAllByText(/Expires:/i)).toHaveLength(2);
  });

  it("revokes a non-current device via DELETE /api/auth/sessions/{id} and removes it from the list", async () => {
    const fetchMock = vi.spyOn(globalThis, "fetch").mockImplementation(async (input, init) => {
      const url = resolveRequestUrl(input);
      if (url === "/api/auth/me") {
        return jsonResponse({
          authenticated: true,
          readOnly: false,
          via: "remote",
          hostCapabilities: { editors: true },
        });
      }
      if (url === "/api/profile") {
        return jsonResponse(makeProfile());
      }
      if (url === `/api/auth/sessions/${encodeURIComponent(MAC_SESSION.id)}`) {
        expect(init?.method).toBe("DELETE");
        const headers = init?.headers as Record<string, string>;
        expect(headers["X-Dotdev-CSRF"]).toBe("1");
        return jsonResponse({ ok: true, status: "revoked", currentRevoked: false });
      }
      return jsonResponse({ error: "not found" }, 404);
    });

    renderProfilePage();

    const revokeMacBtn = await screen.findByRole("button", {
      name: `Revoke ${MAC_SESSION.device}`,
    });
    fireEvent.click(revokeMacBtn);

    expect(screen.getByText("Revoke device session?")).toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: "Revoke Session" }));

    await waitFor(() => {
      expect(fetchMock).toHaveBeenCalledWith(
        `/api/auth/sessions/${encodeURIComponent(MAC_SESSION.id)}`,
        expect.objectContaining({ method: "DELETE" }),
      );
    });

    await waitFor(() => {
      expect(screen.queryByText(MAC_SESSION.device)).not.toBeInTheDocument();
    });

    expect(screen.getByText(IPHONE_SESSION.device)).toBeInTheDocument();
    expect(screen.getByText(`Revoked session for ${MAC_SESSION.device}`)).toBeInTheDocument();
    expect(window.location.pathname).toBe("/profile");
  });

  it("navigates to /login when revoking the current device session", async () => {
    vi.spyOn(globalThis, "fetch").mockImplementation(async (input, init) => {
      const url = resolveRequestUrl(input);
      if (url === "/api/auth/me") {
        return jsonResponse({
          authenticated: true,
          readOnly: false,
          via: "remote",
          hostCapabilities: { editors: true },
        });
      }
      if (url === "/api/profile") {
        return jsonResponse(makeProfile());
      }
      if (url === `/api/auth/sessions/${encodeURIComponent(IPHONE_SESSION.id)}`) {
        expect(init?.method).toBe("DELETE");
        return jsonResponse({ ok: true, status: "revoked", currentRevoked: true });
      }
      return jsonResponse({ error: "not found" }, 404);
    });

    renderProfilePage();

    const revokeCurrentBtn = await screen.findByRole("button", {
      name: `Revoke ${IPHONE_SESSION.device}`,
    });
    fireEvent.click(revokeCurrentBtn);
    fireEvent.click(screen.getByRole("button", { name: "Revoke Session" }));

    await waitFor(() => {
      expect(window.location.pathname).toBe("/login");
    });
  });

  it("hides Revoke buttons when readOnly is true", async () => {
    vi.spyOn(globalThis, "fetch").mockImplementation(async (input) => {
      const url = resolveRequestUrl(input);
      if (url === "/api/auth/me") {
        return jsonResponse({
          authenticated: true,
          readOnly: true,
          via: "remote",
          hostCapabilities: { editors: false },
        });
      }
      if (url === "/api/profile") {
        return jsonResponse(makeProfile());
      }
      return jsonResponse({ error: "not found" }, 404);
    });

    renderProfilePage();

    expect(await screen.findByText(MAC_SESSION.device)).toBeInTheDocument();
    expect(screen.getByText(IPHONE_SESSION.device)).toBeInTheDocument();

    await waitFor(() => {
      expect(screen.queryByRole("button", { name: /revoke/i })).not.toBeInTheDocument();
    });
    expect(screen.queryByRole("button", { name: /pair new device/i })).not.toBeInTheDocument();
  });
});
