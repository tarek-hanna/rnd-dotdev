(() => {
  try {
    var stored = window.localStorage.getItem("dotdev-theme");
    var mode = stored === "light" || stored === "dark" || stored === "system" ? stored : "dark";
    var prefersDark =
      typeof window.matchMedia === "function" &&
      window.matchMedia("(prefers-color-scheme: dark)").matches;
    var isDark = mode === "dark" || (mode === "system" && prefersDark);
    document.documentElement.classList.toggle("dark", isDark);
    document.documentElement.style.colorScheme = isDark ? "dark" : "light";
  } catch {
    document.documentElement.classList.add("dark");
  }
})();
