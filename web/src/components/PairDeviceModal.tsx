import { Check, Clock, Copy, Loader2, QrCode, RefreshCw, X } from "lucide-react";
import { useCallback, useEffect, useMemo, useState } from "react";
import { api } from "../api/client";
import type { PairCodeResponse } from "../api/types";
import { useToast } from "../context/ToastContext";

interface PairDeviceModalProps {
  open: boolean;
  onClose: () => void;
}

function buildSafeSvgDataUrl(svg: string): string | null {
  const trimmed = svg.trim();
  if (!trimmed.startsWith("<svg") || !trimmed.endsWith("</svg>")) {
    return null;
  }
  return `data:image/svg+xml;charset=utf-8,${encodeURIComponent(trimmed)}`;
}

function formatCountdown(seconds: number): string {
  const clamped = Math.max(0, Math.floor(seconds));
  const mins = Math.floor(clamped / 60);
  const secs = clamped % 60;
  return `${String(mins).padStart(2, "0")}:${String(secs).padStart(2, "0")}`;
}

export function PairDeviceModal({ open, onClose }: PairDeviceModalProps) {
  const { pushToast } = useToast();
  const [data, setData] = useState<PairCodeResponse | null>(null);
  const [loading, setLoading] = useState<boolean>(false);
  const [error, setError] = useState<string>("");
  const [remainingSeconds, setRemainingSeconds] = useState<number>(0);
  const [copiedCode, setCopiedCode] = useState<boolean>(false);

  const generateCode = useCallback(async () => {
    setLoading(true);
    setError("");
    try {
      const response = await api.createPairCode();
      setData(response);
      const expiresMs = Date.parse(response.expiresAt);
      if (!Number.isNaN(expiresMs)) {
        setRemainingSeconds(Math.max(0, Math.ceil((expiresMs - Date.now()) / 1000)));
      } else {
        setRemainingSeconds(300);
      }
    } catch (err) {
      setError(err instanceof Error ? err.message : "Failed to generate pairing code");
    } finally {
      setLoading(false);
    }
  }, []);

  useEffect(() => {
    if (!open) {
      return;
    }
    void generateCode();
  }, [open, generateCode]);

  useEffect(() => {
    if (!open || !data) {
      return;
    }
    const expiresMs = Date.parse(data.expiresAt);
    if (Number.isNaN(expiresMs)) {
      return;
    }

    const intervalId = window.setInterval(() => {
      setRemainingSeconds(Math.max(0, Math.ceil((expiresMs - Date.now()) / 1000)));
    }, 1000);

    return () => {
      window.clearInterval(intervalId);
    };
  }, [open, data]);

  useEffect(() => {
    if (!open) {
      return;
    }
    const handleKeyDown = (event: KeyboardEvent) => {
      if (event.key === "Escape") {
        onClose();
      }
    };
    window.addEventListener("keydown", handleKeyDown);
    return () => {
      window.removeEventListener("keydown", handleKeyDown);
    };
  }, [open, onClose]);

  const svgDataUrl = useMemo(() => (data ? buildSafeSvgDataUrl(data.svg) : null), [data]);

  if (!open) {
    return null;
  }

  const expired = data !== null && remainingSeconds <= 0;

  const handleCopyCode = async () => {
    if (!data) {
      return;
    }
    try {
      await navigator.clipboard.writeText(data.code);
      setCopiedCode(true);
      pushToast("Pairing code copied", "success");
      window.setTimeout(() => setCopiedCode(false), 2000);
    } catch {
      pushToast("Could not copy pairing code", "error");
    }
  };

  const handleCopyUrl = async () => {
    if (!data) {
      return;
    }
    try {
      await navigator.clipboard.writeText(data.url);
      pushToast("Pairing URL copied", "success");
    } catch {
      pushToast("Could not copy pairing URL", "error");
    }
  };

  return (
    <div className="fixed inset-0 z-50 flex items-center justify-center p-4">
      <button
        type="button"
        aria-label="Close pair device dialog"
        onClick={onClose}
        className="fixed inset-0 bg-black/65 backdrop-blur-xs"
      />
      <div
        role="dialog"
        aria-modal="true"
        aria-labelledby="pair-device-title"
        className="relative z-10 w-full max-w-md rounded-2xl border border-zinc-200 bg-white p-5 shadow-2xl dark:border-zinc-800 dark:bg-zinc-900"
      >
        <div className="flex items-start justify-between gap-3">
          <div className="flex items-center gap-2.5">
            <div className="flex h-9 w-9 items-center justify-center rounded-xl bg-sky-500/15 text-sky-500">
              <QrCode className="h-5 w-5" />
            </div>
            <div>
              <h2
                id="pair-device-title"
                className="text-base font-semibold text-zinc-900 dark:text-zinc-100"
              >
                Pair Another Device
              </h2>
              <p className="text-xs text-zinc-500 dark:text-zinc-400">
                Scan the QR code or enter the single-use code below.
              </p>
            </div>
          </div>
          <button
            type="button"
            onClick={onClose}
            aria-label="Close modal"
            className="rounded-lg p-1 text-zinc-400 hover:bg-zinc-100 hover:text-zinc-700 dark:hover:bg-zinc-800 dark:hover:text-zinc-200"
          >
            <X className="h-4 w-4" />
          </button>
        </div>

        <div className="mt-5">
          {loading ? (
            <div className="flex flex-col items-center justify-center py-12 text-zinc-500">
              <Loader2 className="h-6 w-6 animate-spin text-sky-500" />
              <p className="mt-2 text-sm">Generating pairing code…</p>
            </div>
          ) : error ? (
            <div className="rounded-xl border border-rose-500/30 bg-rose-500/10 p-4 text-center">
              <p className="text-sm text-rose-600 dark:text-rose-300">{error}</p>
              <button
                type="button"
                onClick={() => void generateCode()}
                className="mt-3 inline-flex items-center gap-1.5 rounded-lg bg-rose-600 px-3 py-1.5 text-xs font-medium text-white hover:bg-rose-500"
              >
                <RefreshCw className="h-3.5 w-3.5" />
                Retry
              </button>
            </div>
          ) : data ? (
            <div className="space-y-4">
              <div className="relative flex justify-center">
                <div
                  className={`rounded-2xl border border-zinc-200 bg-white p-4 shadow-xs dark:border-zinc-700 ${
                    expired ? "opacity-30 grayscale" : ""
                  }`}
                >
                  {svgDataUrl ? (
                    <img
                      src={svgDataUrl}
                      alt="Pairing QR code"
                      className="h-48 w-48 select-none"
                    />
                  ) : (
                    <div className="flex h-48 w-48 items-center justify-center text-xs text-zinc-500">
                      QR unavailable
                    </div>
                  )}
                </div>
                {expired ? (
                  <div className="absolute inset-0 flex flex-col items-center justify-center gap-2">
                    <span className="rounded-full bg-zinc-900/90 px-3 py-1 text-xs font-semibold text-amber-300">
                      Code expired
                    </span>
                    <button
                      type="button"
                      onClick={() => void generateCode()}
                      className="inline-flex items-center gap-1.5 rounded-lg bg-sky-600 px-3 py-1.5 text-xs font-medium text-white hover:bg-sky-500"
                    >
                      <RefreshCw className="h-3.5 w-3.5" />
                      Generate New Code
                    </button>
                  </div>
                ) : null}
              </div>

              <div className="rounded-xl border border-zinc-200 bg-zinc-50 p-3.5 dark:border-zinc-800 dark:bg-zinc-950/70">
                <div className="flex items-center justify-between text-xs text-zinc-500 dark:text-zinc-400">
                  <span>Manual Short Code</span>
                  <span
                    className={`inline-flex items-center gap-1 font-mono ${
                      remainingSeconds <= 30
                        ? "text-amber-500"
                        : "text-zinc-500 dark:text-zinc-400"
                    }`}
                  >
                    <Clock className="h-3.5 w-3.5" />
                    {expired ? "Expired" : `Expires in ${formatCountdown(remainingSeconds)}`}
                  </span>
                </div>

                <div className="mt-2 flex items-center justify-between gap-2">
                  <code className="text-xl font-bold tracking-[0.2em] text-zinc-900 dark:text-zinc-100">
                    {data.code}
                  </code>
                  <button
                    type="button"
                    disabled={expired}
                    onClick={() => void handleCopyCode()}
                    className="inline-flex items-center gap-1.5 rounded-lg border border-zinc-300 bg-white px-2.5 py-1.5 text-xs font-medium text-zinc-700 hover:bg-zinc-100 disabled:opacity-50 dark:border-zinc-700 dark:bg-zinc-800 dark:text-zinc-200 dark:hover:bg-zinc-700"
                  >
                    {copiedCode ? (
                      <>
                        <Check className="h-3.5 w-3.5 text-emerald-500" />
                        Copied
                      </>
                    ) : (
                      <>
                        <Copy className="h-3.5 w-3.5" />
                        Copy
                      </>
                    )}
                  </button>
                </div>
              </div>

              <div className="flex items-center justify-between gap-2 pt-1">
                <button
                  type="button"
                  disabled={expired}
                  onClick={() => void handleCopyUrl()}
                  className="inline-flex items-center gap-1.5 rounded-lg border border-zinc-300 px-3 py-1.5 text-xs font-medium text-zinc-700 hover:bg-zinc-100 disabled:opacity-50 dark:border-zinc-700 dark:text-zinc-300 dark:hover:bg-zinc-800"
                >
                  <Copy className="h-3.5 w-3.5" />
                  Copy Pairing Link
                </button>
                <button
                  type="button"
                  onClick={() => void generateCode()}
                  className="inline-flex items-center gap-1.5 rounded-lg bg-zinc-900 px-3 py-1.5 text-xs font-medium text-white hover:bg-zinc-800 dark:bg-zinc-100 dark:text-zinc-900 dark:hover:bg-white"
                >
                  <RefreshCw className="h-3.5 w-3.5" />
                  Regenerate
                </button>
              </div>
            </div>
          ) : null}
        </div>
      </div>
    </div>
  );
}
