// Appearance, typography, and Keep Awake defaults. Preferences persist in
// localStorage (guarded so tests and non-DOM environments work unchanged).

import { derived, signal } from "meowjsx/signal";

export type ThemeMode = "system" | "light" | "dark";
export type Appearance = "day" | "night";
export type InterfaceFont = "System" | "Inter" | "Geist";
export type SystemScheme = "light" | "dark";

export interface KeepAwakeDefaults {
  durationSeconds: number;
  preventDisplay: boolean;
}

export interface DurationPreset {
  readonly seconds: number;
  readonly label: string;
}

export const DURATION_PRESETS: readonly DurationPreset[] = [
  { seconds: 0, label: "Indefinite" },
  { seconds: 1_800, label: "30m" },
  { seconds: 3_600, label: "1h" },
  { seconds: 7_200, label: "2h" },
  { seconds: 14_400, label: "4h" },
];

/** Compact presets for the popover quick picker. */
export const POPOVER_DURATION_PRESETS: readonly DurationPreset[] = [
  { seconds: 0, label: "∞" },
  { seconds: 1_800, label: "30m" },
  { seconds: 3_600, label: "1h" },
  { seconds: 7_200, label: "2h" },
];

export const THEME_STORAGE_KEY = "ddup.theme-mode";
export const FONT_STORAGE_KEY = "ddup.interface-font";
export const KEEP_AWAKE_DEFAULTS_KEY = "ddup.keep-awake-defaults";

export const INTERFACE_FONTS: readonly InterfaceFont[] = ["System", "Inter", "Geist"];
export const THEME_MODES: readonly { value: ThemeMode; label: string }[] = [
  { value: "system", label: "System" },
  { value: "light", label: "Light" },
  { value: "dark", label: "Dark" },
];

function readStorage(key: string): string | null {
  try {
    if (typeof localStorage === "undefined") return null;
    return localStorage.getItem(key);
  } catch {
    return null;
  }
}

function writeStorage(key: string, value: string): void {
  try {
    if (typeof localStorage === "undefined") return;
    localStorage.setItem(key, value);
  } catch {
    // Storage may be unavailable (private mode, quota); preferences stay in memory.
  }
}

export function isThemeMode(value: unknown): value is ThemeMode {
  return value === "system" || value === "light" || value === "dark";
}

export function isInterfaceFont(value: unknown): value is InterfaceFont {
  return value === "System" || value === "Inter" || value === "Geist";
}

export function resolveAppearance(mode: ThemeMode, system: SystemScheme): Appearance {
  if (mode === "dark") return "night";
  if (mode === "light") return "day";
  return system === "dark" ? "night" : "day";
}

function parseKeepAwakeDefaults(raw: string | null): KeepAwakeDefaults {
  const defaults: KeepAwakeDefaults = { durationSeconds: 0, preventDisplay: false };
  if (!raw) return defaults;
  try {
    const parsed = JSON.parse(raw) as { durationSeconds?: unknown; preventDisplay?: unknown };
    if (typeof parsed?.durationSeconds === "number" && Number.isFinite(parsed.durationSeconds) && parsed.durationSeconds >= 0) {
      defaults.durationSeconds = Math.floor(parsed.durationSeconds);
    }
    if (typeof parsed?.preventDisplay === "boolean") defaults.preventDisplay = parsed.preventDisplay;
  } catch {
    // Ignore malformed stored defaults and keep the safe defaults.
  }
  return defaults;
}

export const themeMode = signal<ThemeMode>("system");
export const systemScheme = signal<SystemScheme>("light");
export const appearance = derived<Appearance>(() => resolveAppearance(themeMode.value, systemScheme.value));
export const theme = derived<"light" | "dark">(() => (appearance.value === "night" ? "dark" : "light"));
export const interfaceFont = signal<InterfaceFont>("System");
export const keepAwakeDefaults = signal<KeepAwakeDefaults>({ durationSeconds: 0, preventDisplay: false });

/** Keeps the document root in sync with the resolved appearance so native
 * surfaces, CSS `:root` rules, and DOM consumers see the same Day/Night
 * state as `#ddup-pearl` immediately on every change. */
function applyDocumentAppearance(): void {
  if (typeof document === "undefined" || !document.documentElement) return;
  const mode = appearance.value;
  document.documentElement.style.colorScheme = mode === "night" ? "dark" : "light";
  document.documentElement.dataset.appearance = mode;
}

export function loadSettings(): void {
  const storedMode = readStorage(THEME_STORAGE_KEY);
  if (isThemeMode(storedMode)) themeMode.value = storedMode;
  const storedFont = readStorage(FONT_STORAGE_KEY);
  if (isInterfaceFont(storedFont)) interfaceFont.value = storedFont;
  keepAwakeDefaults.value = parseKeepAwakeDefaults(readStorage(KEEP_AWAKE_DEFAULTS_KEY));
  applyDocumentAppearance();
}

export function setThemeMode(mode: ThemeMode): void {
  if (!isThemeMode(mode)) return;
  themeMode.value = mode;
  writeStorage(THEME_STORAGE_KEY, mode);
  applyDocumentAppearance();
}

export function toggleAppearance(): void {
  setThemeMode(appearance.value === "night" ? "light" : "dark");
}

export function setSystemScheme(scheme: SystemScheme): void {
  systemScheme.value = scheme === "dark" ? "dark" : "light";
  applyDocumentAppearance();
}

export function setInterfaceFont(font: InterfaceFont): void {
  if (!isInterfaceFont(font)) return;
  interfaceFont.value = font;
  writeStorage(FONT_STORAGE_KEY, font);
}

export function setKeepAwakeDefaults(patch: Partial<KeepAwakeDefaults>): KeepAwakeDefaults {
  const current = keepAwakeDefaults.value;
  const next: KeepAwakeDefaults = {
    durationSeconds:
      typeof patch.durationSeconds === "number" && Number.isFinite(patch.durationSeconds) && patch.durationSeconds >= 0
        ? Math.floor(patch.durationSeconds)
        : current.durationSeconds,
    preventDisplay: typeof patch.preventDisplay === "boolean" ? patch.preventDisplay : current.preventDisplay,
  };
  keepAwakeDefaults.value = next;
  writeStorage(KEEP_AWAKE_DEFAULTS_KEY, JSON.stringify(next));
  return next;
}

/** Loads stored preferences and follows prefers-color-scheme automatically.
 * Returns a cleanup that detaches the media query listener. */
export function initSettings(): () => void {
  loadSettings();
  let cleanup = () => {};
  if (typeof window !== "undefined" && typeof window.matchMedia === "function") {
    const query = window.matchMedia("(prefers-color-scheme: dark)");
    setSystemScheme(query.matches ? "dark" : "light");
    const listener = (event: MediaQueryListEvent) => {
      setSystemScheme(event.matches ? "dark" : "light");
    };
    if (typeof query.addEventListener === "function") {
      query.addEventListener("change", listener);
      cleanup = () => query.removeEventListener("change", listener);
    } else if (typeof query.addListener === "function") {
      query.addListener(listener);
      cleanup = () => query.removeListener(listener);
    }
  } else {
    applyDocumentAppearance();
  }
  return cleanup;
}

/** Resets in-memory preferences (used by tests). Storage is left untouched. */
export function resetSettingsState(): void {
  themeMode.value = "system";
  systemScheme.value = "light";
  interfaceFont.value = "System";
  keepAwakeDefaults.value = { durationSeconds: 0, preventDisplay: false };
}
