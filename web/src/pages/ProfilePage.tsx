import {
  AlertTriangle,
  Check,
  Copy,
  GitBranch,
  KeyRound,
  Loader2,
  LogOut,
  QrCode,
  Save,
  ShieldAlert,
  ShieldCheck,
  X,
} from "lucide-react";
import { type FormEvent, useCallback, useEffect, useState } from "react";
import { api } from "../api/client";
import type { ProfileResponse } from "../api/types";
import { ConfirmDialog } from "../components/ConfirmDialog";
import { PairDeviceModal } from "../components/PairDeviceModal";
import { useAuth } from "../context/AuthContext";
import { useRouter } from "../context/RouterContext";
import { useToast } from "../context/ToastContext";

function formatExpiry(iso?: string): string {
  if (!iso) {
    return "—";
  }
  const parsed = Date.parse(iso);
  if (Number.isNaN(parsed)) {
    return iso;
  }
  return new Date(parsed).toLocaleString();
}

export function ProfilePage() {
  const { auth, logout, clearAuth } = useAuth();
  const { navigate } = useRouter();
  const { pushToast } = useToast();

  const [profile, setProfile] = useState<ProfileResponse | null>(null);
  const [loading, setLoading] = useState<boolean>(true);
  const [error, setError] = useState<string>("");

  const [username, setUsername] = useState<string>("");
  const [email, setEmail] = useState<string>("");
  const [savingGit, setSavingGit] = useState<boolean>(false);
  const [gitWarnings, setGitWarnings] = useState<string[]>([]);

  const [copiedKey, setCopiedKey] = useState<boolean>(false);
  const [pairOpen, setPairOpen] = useState<boolean>(false);
  const [confirmRevoke, setConfirmRevoke] = useState<boolean>(false);
  const [revoking, setRevoking] = useState<boolean>(false);

  const readOnly = Boolean(auth?.readOnly);

  const loadProfile = useCallback(async () => {
    setError("");
    try {
      const data = await api.getProfile();
      setProfile(data);
      setUsername(data.username);
      setEmail(data.email);
    } catch (err) {
      setError(err instanceof Error ? err.message : "Failed to load profile");
    } finally {
      setLoading(false);
    }
  }, []);

  useEffect(() => {
    void loadProfile();
  }, [loadProfile]);

  const handleSaveGit = async (event: FormEvent<HTMLFormElement>) => {
    event.preventDefault();
    setSavingGit(true);
    try {
      const updated = await api.updateGitProfile({
        username: username.trim(),
        email: email.trim(),
      });
      setProfile((current) =>
        current
          ? { ...current, username: updated.username, email: updated.email }
          : current,
      );
      const warnings = Array.from(
        new Set((updated.warnings ?? []).map((item) => item.trim()).filter((item) => item.length > 0)),
      );
      setGitWarnings(warnings);
      if (warnings.length > 0) {
        pushToast(
          `Git identity saved with ${warnings.length} sync warning${warnings.length === 1 ? "" : "s"}`,
          "warning",
        );
      } else {
        pushToast("Git identity saved and synced to running workspaces", "success");
      }
    } catch (err) {
      pushToast(err instanceof Error ? err.message : "Failed to update Git identity", "error");
    } finally {
      setSavingGit(false);
    }
  };

  const handleCopyPubKey = async () => {
    if (!profile?.pubKey) {
      return;
    }
    try {
      await navigator.clipboard.writeText(profile.pubKey);
      setCopiedKey(true);
      pushToast("SSH public key copied", "success");
      window.setTimeout(() => setCopiedKey(false), 2000);
    } catch {
      pushToast("Unable to copy SSH public key", "error");
    }
  };

  const handleRevokeAll = async () => {
    setRevoking(true);
    try {
      await api.revokeAllSessions();
      clearAuth();
      setConfirmRevoke(false);
      pushToast("All paired devices have been revoked", "info");
      navigate("/login", { replace: true });
    } catch (err) {
      pushToast(err instanceof Error ? err.message : "Failed to revoke sessions", "error");
    } finally {
      setRevoking(false);
    }
  };

  if (loading) {
    return (
      <div className="flex flex-col items-center justify-center py-20">
        <Loader2 className="h-6 w-6 animate-spin text-sky-500" />
        <p className="mt-3 text-sm text-zinc-500">Loading profile…</p>
      </div>
    );
  }

  if (error || !profile) {
    return (
      <div className="rounded-2xl border border-rose-500/30 bg-rose-500/10 p-5 text-sm text-rose-700 dark:text-rose-200">
        {error || "Unable to load profile."}
      </div>
    );
  }

  return (
    <div className="space-y-6">
      <div>
        <h1 className="text-2xl font-semibold tracking-tight">Profile & Sessions</h1>
        <p className="mt-1 text-sm text-zinc-600 dark:text-zinc-400">
          Manage your global Git identity, SSH signing public key, and paired browser sessions.
        </p>
      </div>

      <div className="grid grid-cols-1 gap-5 lg:grid-cols-2">
        {/* Git Identity Card */}
        <section className="rounded-2xl border border-zinc-200 bg-white p-5 dark:border-zinc-800 dark:bg-zinc-900/75">
          <div className="flex items-center gap-2">
            <GitBranch className="h-4 w-4 text-sky-500" />
            <h2 className="text-base font-semibold">Global Git Identity</h2>
          </div>
          <p className="mt-1 text-xs text-zinc-500 dark:text-zinc-400">
            Applied to new sandboxes and synced live to running workspaces.
          </p>

          <form onSubmit={handleSaveGit} className="mt-4 space-y-4">
            <div>
              <label
                htmlFor="git-username"
                className="block text-xs font-medium text-zinc-700 dark:text-zinc-300"
              >
                Git Name / Username
              </label>
              <input
                id="git-username"
                type="text"
                value={username}
                onChange={(event) => setUsername(event.target.value)}
                disabled={readOnly || savingGit}
                placeholder="Jane Doe"
                className="mt-1.5 w-full rounded-xl border border-zinc-300 bg-zinc-50 px-3.5 py-2.5 text-sm text-zinc-900 focus:border-sky-500 focus:outline-none disabled:opacity-60 dark:border-zinc-700 dark:bg-zinc-950 dark:text-zinc-100"
              />
            </div>

            <div>
              <label
                htmlFor="git-email"
                className="block text-xs font-medium text-zinc-700 dark:text-zinc-300"
              >
                Git Email
              </label>
              <input
                id="git-email"
                type="email"
                value={email}
                onChange={(event) => setEmail(event.target.value)}
                disabled={readOnly || savingGit}
                placeholder="jane@example.com"
                className="mt-1.5 w-full rounded-xl border border-zinc-300 bg-zinc-50 px-3.5 py-2.5 text-sm text-zinc-900 focus:border-sky-500 focus:outline-none disabled:opacity-60 dark:border-zinc-700 dark:bg-zinc-950 dark:text-zinc-100"
              />
            </div>

            {gitWarnings.length > 0 ? (
              <div
                role="alert"
                className="flex items-start justify-between gap-2.5 rounded-xl border border-amber-500/40 bg-amber-500/10 p-3 text-xs text-amber-800 dark:text-amber-200"
              >
                <div className="flex items-start gap-2">
                  <AlertTriangle className="mt-0.5 h-4 w-4 shrink-0 text-amber-500" />
                  <div className="space-y-1">
                    <p className="font-medium">
                      Saved locally, but syncing to one or more sandboxes reported warnings:
                    </p>
                    <ul className="list-disc space-y-0.5 pl-4 font-mono">
                      {gitWarnings.map((warning) => (
                        <li key={warning}>{warning}</li>
                      ))}
                    </ul>
                  </div>
                </div>
                <button
                  type="button"
                  onClick={() => setGitWarnings([])}
                  aria-label="Dismiss warnings"
                  className="rounded p-0.5 text-amber-700/70 hover:bg-amber-500/20 hover:text-amber-900 dark:text-amber-300/70 dark:hover:text-amber-100"
                >
                  <X className="h-3.5 w-3.5" />
                </button>
              </div>
            ) : null}

            {!readOnly ? (
              <button
                type="submit"
                disabled={savingGit}
                className="inline-flex items-center gap-1.5 rounded-xl bg-sky-600 px-4 py-2 text-xs font-semibold text-white transition hover:bg-sky-500 disabled:opacity-50"
              >
                {savingGit ? (
                  <Loader2 className="h-3.5 w-3.5 animate-spin" />
                ) : (
                  <Save className="h-3.5 w-3.5" />
                )}
                Save Git Identity
              </button>
            ) : null}
          </form>
        </section>

        {/* SSH Signing Public Key Card */}
        <section className="rounded-2xl border border-zinc-200 bg-white p-5 dark:border-zinc-800 dark:bg-zinc-900/75">
          <div className="flex items-center justify-between gap-2">
            <div className="flex items-center gap-2">
              <KeyRound className="h-4 w-4 text-sky-500" />
              <h2 className="text-base font-semibold">SSH Signing Public Key</h2>
            </div>
            {profile.alias ? (
              <span className="rounded-md bg-zinc-100 px-2 py-0.5 font-mono text-xs text-zinc-600 dark:bg-zinc-800 dark:text-zinc-300">
                {profile.alias}
              </span>
            ) : null}
          </div>
          <p className="mt-1 text-xs text-zinc-500 dark:text-zinc-400">
            Safe to register on GitHub or GitLab. Private keys remain strictly on the host.
          </p>

          {profile.hasSigningKey && profile.pubKey ? (
            <div className="mt-4 space-y-3">
              <pre className="overflow-x-auto rounded-xl border border-zinc-200 bg-zinc-50 p-3 font-mono text-xs break-all whitespace-pre-wrap text-zinc-800 dark:border-zinc-800 dark:bg-zinc-950 dark:text-zinc-200">
                {profile.pubKey}
              </pre>
              <button
                type="button"
                onClick={() => void handleCopyPubKey()}
                className="inline-flex items-center gap-1.5 rounded-xl border border-zinc-300 bg-white px-3.5 py-2 text-xs font-medium text-zinc-700 hover:bg-zinc-50 dark:border-zinc-700 dark:bg-zinc-800 dark:text-zinc-200 dark:hover:bg-zinc-700"
              >
                {copiedKey ? (
                  <>
                    <Check className="h-3.5 w-3.5 text-emerald-500" />
                    Copied Public Key
                  </>
                ) : (
                  <>
                    <Copy className="h-3.5 w-3.5" />
                    Copy Public Key
                  </>
                )}
              </button>
            </div>
          ) : (
            <div className="mt-4 rounded-xl border border-dashed border-zinc-300 bg-zinc-50 p-4 text-xs text-zinc-500 dark:border-zinc-800 dark:bg-zinc-950/60 dark:text-zinc-400">
              No signing key configured yet. Run{" "}
              <code className="font-mono">dotdev signing init</code> on your host to generate one.
            </div>
          )}
        </section>
      </div>

      {/* Session Security Card */}
      <section className="rounded-2xl border border-zinc-200 bg-white p-5 dark:border-zinc-800 dark:bg-zinc-900/75">
        <div className="flex items-center gap-2">
          <ShieldCheck className="h-4 w-4 text-emerald-500" />
          <h2 className="text-base font-semibold">Current Browser Session</h2>
        </div>

        <dl className="mt-4 grid grid-cols-1 gap-3 text-xs sm:grid-cols-3">
          <div className="rounded-xl bg-zinc-50 p-3 dark:bg-zinc-950/60">
            <dt className="text-zinc-500 dark:text-zinc-400">Connected Via</dt>
            <dd className="mt-1 font-mono font-semibold capitalize text-zinc-900 dark:text-zinc-100">
              {profile.session.via || "local"}
            </dd>
          </div>
          <div className="rounded-xl bg-zinc-50 p-3 dark:bg-zinc-950/60">
            <dt className="text-zinc-500 dark:text-zinc-400">Session Expires</dt>
            <dd className="mt-1 font-mono font-semibold text-zinc-900 dark:text-zinc-100">
              {formatExpiry(profile.session.expiresAt)}
            </dd>
          </div>
          <div className="rounded-xl bg-zinc-50 p-3 dark:bg-zinc-950/60">
            <dt className="text-zinc-500 dark:text-zinc-400">Tailscale Identity</dt>
            <dd className="mt-1 font-mono font-semibold text-zinc-900 dark:text-zinc-100">
              {profile.session.tailscaleUser || "Local loopback"}
            </dd>
          </div>
        </dl>

        <div className="mt-5 flex flex-wrap items-center gap-2.5 border-t border-zinc-100 pt-4 dark:border-zinc-800">
          {!readOnly ? (
            <button
              type="button"
              onClick={() => setPairOpen(true)}
              className="inline-flex items-center gap-1.5 rounded-xl bg-sky-600 px-4 py-2 text-xs font-semibold text-white transition hover:bg-sky-500"
            >
              <QrCode className="h-3.5 w-3.5" />
              Pair New Device
            </button>
          ) : null}

          <button
            type="button"
            onClick={() => void logout()}
            className="inline-flex items-center gap-1.5 rounded-xl border border-zinc-300 bg-white px-4 py-2 text-xs font-medium text-zinc-700 transition hover:bg-zinc-50 dark:border-zinc-700 dark:bg-zinc-800 dark:text-zinc-200 dark:hover:bg-zinc-700"
          >
            <LogOut className="h-3.5 w-3.5" />
            Sign Out
          </button>

          {!readOnly ? (
            <button
              type="button"
              onClick={() => setConfirmRevoke(true)}
              className="inline-flex items-center gap-1.5 rounded-xl border border-rose-500/30 bg-rose-500/10 px-4 py-2 text-xs font-medium text-rose-600 transition hover:bg-rose-500/20 dark:text-rose-300"
            >
              <ShieldAlert className="h-3.5 w-3.5" />
              Revoke All Devices
            </button>
          ) : null}
        </div>

        {readOnly ? (
          <p className="mt-3 text-xs text-amber-700 dark:text-amber-300">
            Pairing new devices and revoking sessions are disabled while <code>--read-only</code>{" "}
            mode is active.
          </p>
        ) : null}
      </section>

      {!readOnly ? (
        <>
          <PairDeviceModal open={pairOpen} onClose={() => setPairOpen(false)} />

          <ConfirmDialog
            open={confirmRevoke}
            title="Revoke all paired devices?"
            description="This immediately rotates the in-memory signing key and signs out every browser, including this one. You will need a fresh pairing code from the terminal to sign back in."
            confirmLabel="Revoke All Sessions"
            tone="danger"
            busy={revoking}
            onConfirm={() => void handleRevokeAll()}
            onCancel={() => setConfirmRevoke(false)}
          />
        </>
      ) : null}
    </div>
  );
}
