import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { AuthProvider } from "../context/AuthContext";
import { RouterProvider } from "../context/RouterContext";
import { LoginPage } from "./LoginPage";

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

function renderLoginPage() {
  return render(
    <RouterProvider>
      <AuthProvider>
        <LoginPage />
      </AuthProvider>
    </RouterProvider>,
  );
}

describe("LoginPage", () => {
  beforeEach(() => {
    window.history.replaceState(null, "", "/login");
  });

  afterEach(() => {
    vi.restoreAllMocks();
    window.history.replaceState(null, "", "/");
  });

  it("reads #code fragment on mount, strips URL hash, and auto-submits pairing", async () => {
    window.history.replaceState(null, "", "/login#code=QR_TOKEN_12345");

    let paired = false;
    const fetchMock = vi.spyOn(globalThis, "fetch").mockImplementation(async (input, init) => {
      const url = resolveRequestUrl(input);
      if (url === "/api/auth/me") {
        return jsonResponse({
          authenticated: paired,
          readOnly: false,
          hostCapabilities: { editors: true },
        });
      }
      if (url === "/api/auth/pair") {
        const headers = init?.headers as Record<string, string>;
        expect(headers["X-Dotdev-CSRF"]).toBe("1");
        expect(init?.body).toBe(JSON.stringify({ code: "QR_TOKEN_12345" }));
        paired = true;
        return jsonResponse({
          authenticated: true,
          via: "local",
          expiresAt: "2027-01-01T22:00:00Z",
        });
      }
      return jsonResponse({ error: "not found" }, 404);
    });

    renderLoginPage();

    await waitFor(() => {
      expect(fetchMock).toHaveBeenCalledWith(
        "/api/auth/pair",
        expect.objectContaining({
          method: "POST",
        }),
      );
    });

    expect(window.location.hash).toBe("");
    await waitFor(() => {
      expect(window.location.pathname).toBe("/");
    });
  });

  it("submits manual short code and displays rate-limit feedback on HTTP 429", async () => {
    vi.spyOn(globalThis, "fetch").mockImplementation(async (input) => {
      const url = resolveRequestUrl(input);
      if (url === "/api/auth/me") {
        return jsonResponse({
          authenticated: false,
          readOnly: false,
          hostCapabilities: { editors: true },
        });
      }
      if (url === "/api/auth/pair") {
        return jsonResponse({ error: "Too many failed pairing attempts" }, 429);
      }
      return jsonResponse({ error: "not found" }, 404);
    });

    renderLoginPage();

    const input = screen.getByLabelText(/pairing code/i);
    fireEvent.change(input, { target: { value: "ABCD-EFGH" } });
    fireEvent.click(screen.getByRole("button", { name: /pair device/i }));

    const alert = await screen.findByRole("alert");
    expect(alert).toHaveTextContent(/too many failed pairing attempts/i);
  });
});
