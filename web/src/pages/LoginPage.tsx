import { AlertCircle, KeyRound, Loader2, ShieldCheck, Terminal } from "lucide-react";
import { type FormEvent, useCallback, useEffect, useRef, useState } from "react";
import { ApiError, api } from "../api/client";
import { useAuth } from "../context/AuthContext";
import { useRouter } from "../context/RouterContext";

function extractFragmentCode(hash: string): string | null {
  const cleaned = hash.startsWith("#") ? hash.slice(1) : hash;
  if (!cleaned) {
    return null;
  }
  const params = new URLSearchParams(cleaned);
  const code = params.get("code")?.trim();
  return code && code.length > 0 ? code : null;
}

export function LoginPage() {
  const { auth, refreshAuth } = useAuth();
  const { navigate } = useRouter();

  const [code, setCode] = useState<string>("");
  const [submitting, setSubmitting] = useState<boolean>(false);
  const [autoPairing, setAutoPairing] = useState<boolean>(false);
  const [error, setError] = useState<string>("");
  const [rateLimited, setRateLimited] = useState<boolean>(false);
  const attemptedAutoRef = useRef<boolean>(false);

  const submitCode = useCallback(
    async (rawCode: string, isAuto: boolean) => {
      const trimmed = rawCode.trim();
      if (!trimmed) {
        setError("Enter the pairing code displayed in your terminal.");
        return;
      }

      setSubmitting(true);
      setAutoPairing(isAuto);
      setError("");
      setRateLimited(false);

      try {
        await api.pair(trimmed);
        await refreshAuth();
        navigate("/", { replace: true });
      } catch (err) {
        if (err instanceof ApiError && err.status === 429) {
          setRateLimited(true);
          setError(
            err.message ||
              "Too many failed pairing attempts. Wait a minute before trying again.",
          );
        } else if (err instanceof ApiError) {
          setError(err.message || "Invalid or expired pairing code.");
        } else {
          setError("Unable to reach the dotdev host. Check your connection and try again.");
        }
      } finally {
        setSubmitting(false);
        setAutoPairing(false);
      }
    },
    [navigate, refreshAuth],
  );

  useEffect(() => {
    if (auth?.authenticated) {
      navigate("/", { replace: true });
    }
  }, [auth?.authenticated, navigate]);

  useEffect(() => {
    if (attemptedAutoRef.current) {
      return;
    }

    const fragmentCode = extractFragmentCode(window.location.hash);
    if (!fragmentCode) {
      return;
    }

    attemptedAutoRef.current = true;
    // Strip the single-use pairing token from the URL fragment immediately.
    window.history.replaceState(
      null,
      "",
      `${window.location.pathname}${window.location.search}`,
    );

    void submitCode(fragmentCode, true);
  }, [submitCode]);

  const handleSubmit = (event: FormEvent<HTMLFormElement>) => {
    event.preventDefault();
    void submitCode(code, false);
  };

  return (
    <div className="flex min-h-screen flex-col items-center justify-center bg-zinc-50 px-4 py-10 text-zinc-900 dark:bg-zinc-950 dark:text-zinc-100">
      <div className="w-full max-w-md">
        <div className="mb-6 flex flex-col items-center text-center">
          <div className="flex h-12 w-12 items-center justify-center rounded-2xl bg-sky-500/15 text-sky-600 ring-1 ring-sky-500/30 dark:text-sky-400">
            <Terminal className="h-6 w-6" />
          </div>
          <h1 className="mt-4 text-2xl font-semibold tracking-tight">dotdev Mission Control</h1>
          <p className="mt-1.5 text-sm text-zinc-600 dark:text-zinc-400">
            Pair this browser with your running <code className="font-mono">dotdev web</code>{" "}
            session.
          </p>
        </div>

        <div className="rounded-2xl border border-zinc-200 bg-white p-6 shadow-xl dark:border-zinc-800 dark:bg-zinc-900/90">
          {autoPairing ? (
            <div className="flex flex-col items-center py-8 text-center">
              <Loader2 className="h-7 w-7 animate-spin text-sky-500" />
              <p className="mt-3 text-sm font-medium">Completing QR pairing…</p>
              <p className="mt-1 text-xs text-zinc-500 dark:text-zinc-400">
                Exchanging single-use token for a signed session cookie.
              </p>
            </div>
          ) : (
            <form onSubmit={handleSubmit} className="space-y-4">
              <div>
                <label
                  htmlFor="pairing-code"
                  className="block text-xs font-medium tracking-wider text-zinc-600 uppercase dark:text-zinc-400"
                >
                  Pairing Code
                </label>
                <div className="relative mt-2">
                  <KeyRound className="pointer-events-none absolute top-1/2 left-3.5 h-4 w-4 -translate-y-1/2 text-zinc-400" />
                  <input
                    id="pairing-code"
                    name="code"
                    type="text"
                    autoComplete="one-time-code"
                    autoCapitalize="characters"
                    spellCheck={false}
                    placeholder="XXXX-XXXX"
                    value={code}
                    onChange={(event) => setCode(event.target.value)}
                    disabled={submitting}
                    className="w-full rounded-xl border border-zinc-300 bg-zinc-50 py-3 pr-4 pl-10 font-mono text-base tracking-[0.16em] text-zinc-900 placeholder:tracking-normal placeholder:text-zinc-400 focus:border-sky-500 focus:ring-2 focus:ring-sky-500/25 focus:outline-none disabled:opacity-50 dark:border-zinc-700 dark:bg-zinc-950 dark:text-zinc-100"
                  />
                </div>
                <p className="mt-2 text-xs text-zinc-500 dark:text-zinc-400">
                  Enter the 8-character short code printed by <code>dotdev web</code> or scan the
                  terminal QR code.
                </p>
              </div>

              {error ? (
                <div
                  role="alert"
                  className={`flex items-start gap-2.5 rounded-xl border px-3.5 py-3 text-sm ${
                    rateLimited
                      ? "border-amber-500/40 bg-amber-500/10 text-amber-800 dark:text-amber-200"
                      : "border-rose-500/40 bg-rose-500/10 text-rose-700 dark:text-rose-200"
                  }`}
                >
                  <AlertCircle className="mt-0.5 h-4 w-4 shrink-0" />
                  <span>{error}</span>
                </div>
              ) : null}

              <button
                type="submit"
                disabled={submitting || code.trim().length === 0}
                className="flex w-full items-center justify-center gap-2 rounded-xl bg-sky-600 px-4 py-3 text-sm font-semibold text-white transition hover:bg-sky-500 disabled:cursor-not-allowed disabled:opacity-50"
              >
                {submitting ? (
                  <>
                    <Loader2 className="h-4 w-4 animate-spin" />
                    Pairing…
                  </>
                ) : (
                  <>
                    <ShieldCheck className="h-4 w-4" />
                    Pair Device
                  </>
                )}
              </button>
            </form>
          )}
        </div>

        <p className="mt-5 text-center text-xs text-zinc-500 dark:text-zinc-500">
          Sessions are signed in memory and expire automatically when <code>dotdev web</code>{" "}
          exits.
        </p>
      </div>
    </div>
  );
}
