import {
  AlertTriangle,
  Box,
  CheckCircle2,
  Globe,
  Loader2,
  Lock,
  Monitor,
  Moon,
  Plus,
  RefreshCw,
  Save,
  Shield,
  Stethoscope,
  Sun,
  Trash2,
  X,
  XCircle,
} from "lucide-react";
import { type FormEvent, useCallback, useEffect, useState } from "react";
import { api } from "../api/client";
import type { DoctorCheck, SettingsResponse, SystemInfoResponse } from "../api/types";
import { useAuth } from "../context/AuthContext";
import { useToast } from "../context/ToastContext";
import { type ThemeMode, useTheme } from "../hooks/useTheme";

const THEME_OPTIONS: { mode: ThemeMode; label: string; description: string; icon: typeof Moon }[] = [
  {
    mode: "dark",
    label: "Dark",
    description: "High-contrast Mission Control default",
    icon: Moon,
  },
  {
    mode: "light",
    label: "Light",
    description: "Crisp daylight surfaces",
    icon: Sun,
  },
  {
    mode: "system",
    label: "System",
    description: "Match OS appearance automatically",
    icon: Monitor,
  },
];

export function SettingsPage() {
  const { auth } = useAuth();
  const { pushToast } = useToast();
  const { theme, setTheme } = useTheme();

  const [settings, setSettings] = useState<SettingsResponse | null>(null);
  const [sysInfo, setSysInfo] = useState<SystemInfoResponse | null>(null);
  const [doctorChecks, setDoctorChecks] = useState<DoctorCheck[]>([]);
  const [doctorOk, setDoctorOk] = useState<boolean>(true);

  const [loading, setLoading] = useState<boolean>(true);
  const [error, setError] = useState<string>("");

  const [newHost, setNewHost] = useState<string>("");
  const [addingHost, setAddingHost] = useState<boolean>(false);
  const [removingHost, setRemovingHost] = useState<string | null>(null);

  const [imageInput, setImageInput] = useState<string>("");
  const [savingImage, setSavingImage] = useState<boolean>(false);
  const [togglingRegistries, setTogglingRegistries] = useState<boolean>(false);
  const [runningDoctor, setRunningDoctor] = useState<boolean>(false);
  const [syncWarnings, setSyncWarnings] = useState<string[]>([]);

  const readOnly = Boolean(auth?.readOnly || sysInfo?.readOnly);

  const reportMutationResult = (warnings: string[] | undefined, successMessage: string) => {
    const cleaned = Array.from(
      new Set((warnings ?? []).map((item) => item.trim()).filter((item) => item.length > 0)),
    );
    setSyncWarnings(cleaned);
    if (cleaned.length > 0) {
      pushToast(
        `${successMessage} (${cleaned.length} sync warning${cleaned.length === 1 ? "" : "s"})`,
        "warning",
      );
    } else {
      pushToast(successMessage, "success");
    }
  };

  const loadAll = useCallback(async () => {
    setError("");
    try {
      const [settingsRes, infoRes, doctorRes] = await Promise.all([
        api.getSettings(),
        api.getSystemInfo(),
        api.getSystemDoctor(),
      ]);
      setSettings(settingsRes);
      setImageInput(settingsRes.image);
      setSysInfo(infoRes);
      setDoctorChecks(doctorRes.checks ?? []);
      setDoctorOk(doctorRes.ok);
    } catch (err) {
      setError(err instanceof Error ? err.message : "Failed to load settings");
    } finally {
      setLoading(false);
    }
  }, []);

  useEffect(() => {
    void loadAll();
  }, [loadAll]);

  const handleAddHost = async (event: FormEvent<HTMLFormElement>) => {
    event.preventDefault();
    const host = newHost.trim();
    if (!host) {
      return;
    }
    setAddingHost(true);
    try {
      const updated = await api.addAllowHost(host);
      setSettings(updated);
      setNewHost("");
      reportMutationResult(updated.warnings, `Added ${host} and synced live policy`);
    } catch (err) {
      pushToast(err instanceof Error ? err.message : "Failed to add allowed host", "error");
    } finally {
      setAddingHost(false);
    }
  };

  const handleRemoveHost = async (host: string) => {
    setRemovingHost(host);
    try {
      const updated = await api.removeAllowHost(host);
      setSettings(updated);
      reportMutationResult(updated.warnings, `Removed ${host} and synced live policy`);
    } catch (err) {
      pushToast(err instanceof Error ? err.message : "Failed to remove host", "error");
    } finally {
      setRemovingHost(null);
    }
  };

  const handleToggleRegistries = async () => {
    if (!settings) {
      return;
    }
    setTogglingRegistries(true);
    try {
      const updated = await api.updateSettings({
        allowRegistries: !settings.allowRegistries,
      });
      setSettings(updated);
      reportMutationResult(
        updated.warnings,
        `Package registries ${updated.allowRegistries ? "enabled" : "disabled"}`,
      );
    } catch (err) {
      pushToast(
        err instanceof Error ? err.message : "Failed to update registry setting",
        "error",
      );
    } finally {
      setTogglingRegistries(false);
    }
  };

  const handleSaveImage = async (event: FormEvent<HTMLFormElement>) => {
    event.preventDefault();
    const nextImage = imageInput.trim();
    if (!nextImage) {
      return;
    }
    setSavingImage(true);
    try {
      const updated = await api.updateSettings({ image: nextImage });
      setSettings(updated);
      setImageInput(updated.image);
      reportMutationResult(updated.warnings, "Default sandbox image updated");
    } catch (err) {
      pushToast(err instanceof Error ? err.message : "Failed to update image", "error");
    } finally {
      setSavingImage(false);
    }
  };

  const handleRerunDoctor = async () => {
    setRunningDoctor(true);
    try {
      const result = await api.getSystemDoctor();
      setDoctorChecks(result.checks ?? []);
      setDoctorOk(result.ok);
      pushToast(
        result.ok ? "All doctor checks passed" : "Doctor reported issues",
        result.ok ? "success" : "error",
      );
    } catch (err) {
      pushToast(err instanceof Error ? err.message : "Doctor check failed", "error");
    } finally {
      setRunningDoctor(false);
    }
  };

  if (loading) {
    return (
      <div className="flex flex-col items-center justify-center py-20">
        <Loader2 className="h-6 w-6 animate-spin text-sky-500" />
        <p className="mt-3 text-sm text-zinc-500">Loading settings…</p>
      </div>
    );
  }

  if (error || !settings) {
    return (
      <div className="rounded-2xl border border-rose-500/30 bg-rose-500/10 p-5 text-sm text-rose-700 dark:text-rose-200">
        {error || "Unable to load settings."}
      </div>
    );
  }

  const defaultHosts = settings.allowHosts.filter((entry) => entry.isDefault);
  const customHosts = settings.allowHosts.filter((entry) => !entry.isDefault);

  return (
    <div className="space-y-6">
      <div>
        <h1 className="text-2xl font-semibold tracking-tight">Settings & Diagnostics</h1>
        <p className="mt-1 text-sm text-zinc-600 dark:text-zinc-400">
          Configure appearance, global OpenShell network policy, default image, and inspect host
          health.
        </p>
      </div>

      {syncWarnings.length > 0 ? (
        <div
          role="alert"
          className="flex items-start justify-between gap-3 rounded-2xl border border-amber-500/40 bg-amber-500/10 p-4 text-xs text-amber-800 dark:text-amber-200"
        >
          <div className="flex items-start gap-2.5">
            <AlertTriangle className="mt-0.5 h-4 w-4 shrink-0 text-amber-500" />
            <div className="space-y-1">
              <p className="font-semibold">
                Settings saved, but live sync reported warning{syncWarnings.length === 1 ? "" : "s"}
                :
              </p>
              <ul className="list-disc space-y-0.5 pl-4 font-mono">
                {syncWarnings.map((warning) => (
                  <li key={warning}>{warning}</li>
                ))}
              </ul>
            </div>
          </div>
          <button
            type="button"
            onClick={() => setSyncWarnings([])}
            aria-label="Dismiss warnings"
            className="rounded p-1 text-amber-700/70 hover:bg-amber-500/20 hover:text-amber-900 dark:text-amber-300/70 dark:hover:text-amber-100"
          >
            <X className="h-3.5 w-3.5" />
          </button>
        </div>
      ) : null}

      {/* Theme Appearance Card */}
      <section className="rounded-2xl border border-zinc-200 bg-white p-5 dark:border-zinc-800 dark:bg-zinc-900/75">
        <h2 className="text-base font-semibold">Appearance</h2>
        <p className="mt-1 text-xs text-zinc-500 dark:text-zinc-400">
          Stored locally in this browser. Defaults to Dark mode.
        </p>
        <div className="mt-4 grid grid-cols-1 gap-3 sm:grid-cols-3">
          {THEME_OPTIONS.map((option) => {
            const Icon = option.icon;
            const selected = theme === option.mode;
            return (
              <button
                key={option.mode}
                type="button"
                onClick={() => setTheme(option.mode)}
                aria-pressed={selected}
                className={`flex items-start gap-3 rounded-xl border p-3.5 text-left transition ${
                  selected
                    ? "border-sky-500 bg-sky-500/10 ring-1 ring-sky-500/30"
                    : "border-zinc-200 bg-zinc-50 hover:border-zinc-300 dark:border-zinc-800 dark:bg-zinc-950/60 dark:hover:border-zinc-700"
                }`}
              >
                <div
                  className={`mt-0.5 flex h-8 w-8 shrink-0 items-center justify-center rounded-lg ${
                    selected
                      ? "bg-sky-500/20 text-sky-600 dark:text-sky-400"
                      : "bg-zinc-200/70 text-zinc-600 dark:bg-zinc-800 dark:text-zinc-400"
                  }`}
                >
                  <Icon className="h-4 w-4" />
                </div>
                <div>
                  <div className="text-sm font-semibold">{option.label}</div>
                  <div className="mt-0.5 text-xs text-zinc-500 dark:text-zinc-400">
                    {option.description}
                  </div>
                </div>
              </button>
            );
          })}
        </div>
      </section>

      {/* Global Network Policy: allow_hosts */}
      <section className="rounded-2xl border border-zinc-200 bg-white p-5 dark:border-zinc-800 dark:bg-zinc-900/75">
        <div className="flex items-center gap-2">
          <Shield className="h-4 w-4 text-sky-500" />
          <h2 className="text-base font-semibold">Global Allowed Outbound Hosts</h2>
        </div>
        <p className="mt-1 text-xs text-zinc-500 dark:text-zinc-400">
          Changes regenerate and lint the OpenShell policy, then push live to running sandboxes.
        </p>

        {!readOnly ? (
          <form onSubmit={handleAddHost} className="mt-4 flex flex-col gap-2 sm:flex-row">
            <input
              type="text"
              aria-label="Add allowed host"
              placeholder="api.example.com"
              value={newHost}
              onChange={(event) => setNewHost(event.target.value)}
              disabled={addingHost}
              className="flex-1 rounded-xl border border-zinc-300 bg-zinc-50 px-3.5 py-2 font-mono text-xs text-zinc-900 placeholder:text-zinc-400 focus:border-sky-500 focus:outline-none dark:border-zinc-700 dark:bg-zinc-950 dark:text-zinc-100"
            />
            <button
              type="submit"
              disabled={addingHost || newHost.trim().length === 0}
              className="inline-flex items-center justify-center gap-1.5 rounded-xl bg-sky-600 px-4 py-2 text-xs font-semibold text-white hover:bg-sky-500 disabled:opacity-50"
            >
              {addingHost ? (
                <Loader2 className="h-3.5 w-3.5 animate-spin" />
              ) : (
                <Plus className="h-3.5 w-3.5" />
              )}
              Add Host
            </button>
          </form>
        ) : null}

        <div className="mt-5 space-y-4">
          <div>
            <h3 className="text-xs font-semibold tracking-wider text-zinc-500 uppercase dark:text-zinc-400">
              Custom Hosts ({customHosts.length})
            </h3>
            {customHosts.length === 0 ? (
              <p className="mt-2 text-xs text-zinc-500 dark:text-zinc-400">
                No custom global hosts added.
              </p>
            ) : (
              <div className="mt-2 flex flex-wrap gap-2">
                {customHosts.map((entry) => (
                  <span
                    key={entry.host}
                    className="inline-flex items-center gap-1.5 rounded-lg border border-sky-500/30 bg-sky-500/10 px-2.5 py-1 font-mono text-xs text-sky-700 dark:text-sky-300"
                  >
                    {entry.host}
                    {!readOnly ? (
                      <button
                        type="button"
                        disabled={removingHost === entry.host}
                        onClick={() => void handleRemoveHost(entry.host)}
                        aria-label={`Remove ${entry.host}`}
                        className="rounded p-0.5 text-sky-600/70 hover:bg-rose-500/15 hover:text-rose-500 disabled:opacity-50 dark:text-sky-300/70"
                      >
                        <Trash2 className="h-3 w-3" />
                      </button>
                    ) : null}
                  </span>
                ))}
              </div>
            )}
          </div>

          <div>
            <h3 className="text-xs font-semibold tracking-wider text-zinc-500 uppercase dark:text-zinc-400">
              Built-In Defaults ({defaultHosts.length})
            </h3>
            <div className="mt-2 flex flex-wrap gap-2">
              {defaultHosts.map((entry) => (
                <span
                  key={entry.host}
                  title="Built-in default host (locked)"
                  className="inline-flex items-center gap-1.5 rounded-lg border border-zinc-200 bg-zinc-100 px-2.5 py-1 font-mono text-xs text-zinc-600 dark:border-zinc-800 dark:bg-zinc-950/70 dark:text-zinc-400"
                >
                  <Lock className="h-3 w-3 opacity-60" />
                  {entry.host}
                </span>
              ))}
            </div>
          </div>
        </div>
      </section>

      {/* Registries & Base Image */}
      <section className="grid grid-cols-1 gap-5 lg:grid-cols-2">
        <div className="rounded-2xl border border-zinc-200 bg-white p-5 dark:border-zinc-800 dark:bg-zinc-900/75">
          <div className="flex items-start justify-between gap-4">
            <div>
              <div className="flex items-center gap-2">
                <Globe className="h-4 w-4 text-sky-500" />
                <h2 className="text-base font-semibold">Allow Package Registries</h2>
              </div>
              <p className="mt-1 text-xs text-zinc-500 dark:text-zinc-400">
                Allow outbound access to common package registries (npm, PyPI, crates.io, Go
                modules) globally.
              </p>
            </div>
            <button
              type="button"
              role="switch"
              aria-checked={settings.allowRegistries}
              aria-label="Toggle allow package registries"
              disabled={readOnly || togglingRegistries}
              onClick={() => void handleToggleRegistries()}
              className={`relative inline-flex h-6 w-11 shrink-0 items-center rounded-full transition disabled:opacity-50 ${
                settings.allowRegistries ? "bg-sky-600" : "bg-zinc-300 dark:bg-zinc-700"
              }`}
            >
              <span
                className={`inline-block h-4 w-4 transform rounded-full bg-white shadow transition ${
                  settings.allowRegistries ? "translate-x-6" : "translate-x-1"
                }`}
              />
            </button>
          </div>
        </div>

        <div className="rounded-2xl border border-zinc-200 bg-white p-5 dark:border-zinc-800 dark:bg-zinc-900/75">
          <div className="flex items-center gap-2">
            <Box className="h-4 w-4 text-sky-500" />
            <h2 className="text-base font-semibold">Default Sandbox Image</h2>
          </div>
          <p className="mt-1 text-xs text-zinc-500 dark:text-zinc-400">
            Base OCI image used when creating or rebuilding workspaces.
          </p>
          <form onSubmit={handleSaveImage} className="mt-3 flex flex-col gap-2 sm:flex-row">
            <input
              type="text"
              aria-label="Default sandbox image"
              value={imageInput}
              onChange={(event) => setImageInput(event.target.value)}
              disabled={readOnly || savingImage}
              className="flex-1 rounded-xl border border-zinc-300 bg-zinc-50 px-3.5 py-2 font-mono text-xs text-zinc-900 focus:border-sky-500 focus:outline-none disabled:opacity-60 dark:border-zinc-700 dark:bg-zinc-950 dark:text-zinc-100"
            />
            {!readOnly ? (
              <button
                type="submit"
                disabled={savingImage || imageInput.trim().length === 0}
                className="inline-flex items-center justify-center gap-1.5 rounded-xl bg-sky-600 px-4 py-2 text-xs font-semibold text-white hover:bg-sky-500 disabled:opacity-50"
              >
                {savingImage ? (
                  <Loader2 className="h-3.5 w-3.5 animate-spin" />
                ) : (
                  <Save className="h-3.5 w-3.5" />
                )}
                Save
              </button>
            ) : null}
          </form>
        </div>
      </section>

      {/* Doctor Diagnostics & Version Card */}
      <section className="rounded-2xl border border-zinc-200 bg-white p-5 dark:border-zinc-800 dark:bg-zinc-900/75">
        <div className="flex flex-wrap items-center justify-between gap-2">
          <div className="flex items-center gap-2">
            <Stethoscope
              className={`h-4 w-4 ${doctorOk ? "text-emerald-500" : "text-amber-500"}`}
            />
            <h2 className="text-base font-semibold">Host Diagnostics & Version</h2>
          </div>

          <button
            type="button"
            disabled={runningDoctor}
            onClick={() => void handleRerunDoctor()}
            className="inline-flex items-center gap-1.5 rounded-xl border border-zinc-300 bg-white px-3 py-1.5 text-xs font-medium text-zinc-700 hover:bg-zinc-50 disabled:opacity-50 dark:border-zinc-700 dark:bg-zinc-800 dark:text-zinc-200 dark:hover:bg-zinc-700"
          >
            <RefreshCw className={`h-3.5 w-3.5 ${runningDoctor ? "animate-spin" : ""}`} />
            Re-run Doctor
          </button>
        </div>

        {sysInfo ? (
          <dl className="mt-4 grid grid-cols-1 gap-3 text-xs sm:grid-cols-3">
            <div className="rounded-xl bg-zinc-50 p-3 dark:bg-zinc-950/60">
              <dt className="text-zinc-500 dark:text-zinc-400">Version</dt>
              <dd className="mt-0.5 font-mono font-semibold">{sysInfo.version || "dev"}</dd>
            </div>
            <div className="rounded-xl bg-zinc-50 p-3 dark:bg-zinc-950/60">
              <dt className="text-zinc-500 dark:text-zinc-400">Commit</dt>
              <dd className="mt-0.5 font-mono font-semibold">{sysInfo.commit || "unknown"}</dd>
            </div>
            <div className="rounded-xl bg-zinc-50 p-3 dark:bg-zinc-950/60">
              <dt className="text-zinc-500 dark:text-zinc-400">Build Date</dt>
              <dd className="mt-0.5 font-mono font-semibold">{sysInfo.buildDate || "unknown"}</dd>
            </div>
          </dl>
        ) : null}

        <div className="mt-4 divide-y divide-zinc-100 rounded-xl border border-zinc-200 dark:divide-zinc-800 dark:border-zinc-800">
          {doctorChecks.map((check) => (
            <div
              key={check.name}
              className="flex items-start justify-between gap-3 px-4 py-3 text-xs"
            >
              <div className="flex items-start gap-2.5">
                {check.ok ? (
                  <CheckCircle2 className="mt-0.5 h-4 w-4 shrink-0 text-emerald-500" />
                ) : (
                  <XCircle className="mt-0.5 h-4 w-4 shrink-0 text-rose-500" />
                )}
                <div>
                  <div className="font-medium text-zinc-900 dark:text-zinc-100">{check.name}</div>
                  {check.detail ? (
                    <div className="mt-0.5 font-mono text-zinc-500 dark:text-zinc-400">
                      {check.detail}
                    </div>
                  ) : null}
                </div>
              </div>
              <span
                className={`shrink-0 rounded-full px-2 py-0.5 font-mono text-[11px] font-medium ${
                  check.ok
                    ? "bg-emerald-500/10 text-emerald-600 dark:text-emerald-400"
                    : "bg-rose-500/10 text-rose-600 dark:text-rose-400"
                }`}
              >
                {check.ok ? "OK" : "FAIL"}
              </span>
            </div>
          ))}
        </div>
      </section>
    </div>
  );
}
