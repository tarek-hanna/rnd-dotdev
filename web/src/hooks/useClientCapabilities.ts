import { useEffect, useState } from "react";

const MOBILE_UA_PATTERN = /Android|webOS|iPhone|iPad|iPod|BlackBerry|IEMobile|Opera Mini|Mobile/i;

function detectLoopbackHost(): boolean {
  if (typeof window === "undefined") {
    return true;
  }
  const host = window.location.hostname.toLowerCase();
  return host === "127.0.0.1" || host === "localhost" || host === "[::1]" || host === "::1";
}

function detectCoarsePointer(): boolean {
  if (typeof window === "undefined" || typeof window.matchMedia !== "function") {
    return false;
  }
  return window.matchMedia("(pointer: coarse)").matches;
}

function detectMobileUserAgent(): boolean {
  if (typeof navigator === "undefined") {
    return false;
  }
  return MOBILE_UA_PATTERN.test(navigator.userAgent);
}

export interface ClientCapabilities {
  isMobile: boolean;
  isLoopback: boolean;
  canLaunchHostEditors: boolean;
  canOpenLocalhostPorts: boolean;
}

export function useClientCapabilities(hostSupportsEditors: boolean): ClientCapabilities {
  const [coarsePointer, setCoarsePointer] = useState<boolean>(detectCoarsePointer);

  useEffect(() => {
    if (typeof window.matchMedia !== "function") {
      return;
    }

    const mediaQuery = window.matchMedia("(pointer: coarse)");
    const handleChange = (event: MediaQueryListEvent) => {
      setCoarsePointer(event.matches);
    };

    mediaQuery.addEventListener("change", handleChange);
    return () => {
      mediaQuery.removeEventListener("change", handleChange);
    };
  }, []);

  const isMobile = coarsePointer || detectMobileUserAgent();
  const isLoopback = detectLoopbackHost();

  return {
    isMobile,
    isLoopback,
    canLaunchHostEditors: hostSupportsEditors && !isMobile && isLoopback,
    canOpenLocalhostPorts: !isMobile && isLoopback,
  };
}
