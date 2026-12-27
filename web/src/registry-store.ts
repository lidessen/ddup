// Registry browser and single-file config editor state.

import { derived, signal } from "meowjsx/signal";
import * as bridgeApi from "./bridge";
import {
  cloneSafety,
  configSafetyEquals,
  EMPTY_REGISTRY_FILTERS,
  encodeSafetyConfig,
  errorMessage,
  filterRegistryEntries,
  type RegistryFilterState,
} from "./format";
import type { ConfigViewDTO, RegistryViewDTO, SafetyConfigDTO, SaveConfigResultDTO } from "./types";

export type RegistryTab = "rules" | "config";

export const registry = signal<RegistryViewDTO | null>(null);
export const registryLoading = signal(false);
export const registryError = signal("");
export const registryTab = signal<RegistryTab>("rules");
export const registryFilters = signal<RegistryFilterState>({ ...EMPTY_REGISTRY_FILTERS });

export const config = signal<ConfigViewDTO | null>(null);
export const configLoading = signal(false);
export const configError = signal("");
export const configDraft = signal("");
export const configFormat = signal<"yaml" | "toml">("yaml");
export const configDirty = signal(false);
export const configEdited = signal(false);
export const configResult = signal<SaveConfigResultDTO | null>(null);
export const configSaving = signal(false);
export const configValidating = signal(false);
export const configActionError = signal("");

export const safetyDraft = signal<SafetyConfigDTO>({
  trashFirst: true,
  extraProtectedPaths: [],
  allowDestructive: false,
  maxConcurrency: 4,
});
export const safetySaving = signal(false);
export const safetyResult = signal<SaveConfigResultDTO | null>(null);

export const filteredRegistry = derived(() =>
  filterRegistryEntries(registry.value?.entries ?? [], registryFilters.value),
);

export const safetyDraftDirty = derived(() => {
  const current = config.value;
  if (!current) return false;
  return !configSafetyEquals(safetyDraft.value, current.safety);
});

let registryRequest: Promise<RegistryViewDTO | null> | null = null;
let configRequest: Promise<ConfigViewDTO | null> | null = null;

export async function loadRegistry(): Promise<RegistryViewDTO | null> {
  registryLoading.value = true;
  registryError.value = "";
  try {
    const view = await bridgeApi.getRegistry();
    registry.value = view;
    return view;
  } catch (error) {
    registryError.value = errorMessage(error, "Could not load the registry");
    return null;
  } finally {
    registryLoading.value = false;
  }
}

export function ensureRegistryLoaded(): Promise<RegistryViewDTO | null> {
  if (registry.value) return Promise.resolve(registry.value);
  if (registryRequest) return registryRequest;
  registryRequest = loadRegistry().finally(() => {
    registryRequest = null;
  });
  return registryRequest;
}

function normalizeFormat(format: string | undefined): "yaml" | "toml" {
  return (format || "").toLowerCase() === "toml" ? "toml" : "yaml";
}

function syncConfigDirty(): void {
  const current = config.value;
  if (!current) {
    configDirty.value = configDraft.value !== "";
    return;
  }
  configDirty.value = configDraft.value !== current.raw || configFormat.value !== normalizeFormat(current.format);
}

function adoptConfig(view: ConfigViewDTO, result?: SaveConfigResultDTO): void {
  config.value = view;
  configFormat.value = normalizeFormat(view.format);
  configDraft.value = view.raw;
  configDirty.value = false;
  configEdited.value = false;
  safetyDraft.value = cloneSafety(view.safety);
  configActionError.value = "";
  if (result) configResult.value = result;
}

export async function loadConfig(): Promise<ConfigViewDTO | null> {
  configLoading.value = true;
  configError.value = "";
  try {
    const view = await bridgeApi.getConfig();
    adoptConfig(view);
    configResult.value = null;
    safetyResult.value = null;
    return view;
  } catch (error) {
    configError.value = errorMessage(error, "Could not load configuration");
    return null;
  } finally {
    configLoading.value = false;
  }
}

export function ensureConfigLoaded(): Promise<ConfigViewDTO | null> {
  if (config.value) return Promise.resolve(config.value);
  if (configRequest) return configRequest;
  configRequest = loadConfig().finally(() => {
    configRequest = null;
  });
  return configRequest;
}

export function setRegistryTab(tab: RegistryTab): void {
  registryTab.value = tab;
}

export function patchRegistryFilter(patch: Partial<RegistryFilterState>): void {
  registryFilters.value = { ...registryFilters.value, ...patch };
}

export function resetRegistryFilters(): void {
  registryFilters.value = { ...EMPTY_REGISTRY_FILTERS };
}

export function setConfigDraft(text: string): void {
  configDraft.value = text;
  configEdited.value = true;
  configResult.value = null;
  syncConfigDirty();
}

export function setConfigFormat(format: "yaml" | "toml"): void {
  if (configFormat.value === format) return;
  configFormat.value = format;
  if (!configEdited.value) {
    // A pristine draft is re-rendered in the newly selected format.
    const safety = config.value?.safety ?? safetyDraft.value;
    configDraft.value = encodeSafetyConfig(safety, format);
  }
  configResult.value = null;
  syncConfigDirty();
}

export async function validateConfig(): Promise<SaveConfigResultDTO | null> {
  if (configValidating.value || configSaving.value) return null;
  configValidating.value = true;
  configActionError.value = "";
  try {
    const result = await bridgeApi.validateAndSaveConfig({
      rawContent: configDraft.value,
      format: configFormat.value,
      validateOnly: true,
    });
    configResult.value = result;
    return result;
  } catch (error) {
    configActionError.value = errorMessage(error, "Configuration validation failed");
    return null;
  } finally {
    configValidating.value = false;
  }
}

export async function saveConfig(): Promise<SaveConfigResultDTO | null> {
  if (configSaving.value || configValidating.value) return null;
  configSaving.value = true;
  configActionError.value = "";
  try {
    const result = await bridgeApi.validateAndSaveConfig({
      rawContent: configDraft.value,
      format: configFormat.value,
    });
    if (result.saved) {
      adoptConfig(result.config, result);
      void loadRegistry();
    } else {
      configResult.value = result;
    }
    return result;
  } catch (error) {
    configActionError.value = errorMessage(error, "Could not save configuration");
    return null;
  } finally {
    configSaving.value = false;
  }
}

export function setSafetyDraft(patch: Partial<SafetyConfigDTO>): void {
  const current = safetyDraft.value;
  safetyDraft.value = {
    trashFirst: patch.trashFirst ?? current.trashFirst,
    allowDestructive: patch.allowDestructive ?? current.allowDestructive,
    maxConcurrency: patch.maxConcurrency ?? current.maxConcurrency,
    extraProtectedPaths: patch.extraProtectedPaths ? [...patch.extraProtectedPaths] : [...current.extraProtectedPaths],
  };
  safetyResult.value = null;
}

export function addSafetyProtectedPath(raw: string): boolean {
  const path = raw.trim();
  if (!path) return false;
  if (safetyDraft.value.extraProtectedPaths.includes(path)) return false;
  setSafetyDraft({ extraProtectedPaths: [...safetyDraft.value.extraProtectedPaths, path] });
  return true;
}

export function removeSafetyProtectedPath(index: number): void {
  const next = safetyDraft.value.extraProtectedPaths.filter((_, i) => i !== index);
  setSafetyDraft({ extraProtectedPaths: next });
}

export function resetSafetyDraft(): void {
  if (config.value) {
    safetyDraft.value = cloneSafety(config.value.safety);
    safetyResult.value = null;
  }
}

export async function saveSafetyDraft(): Promise<SaveConfigResultDTO | null> {
  if (safetySaving.value) return null;
  safetySaving.value = true;
  configActionError.value = "";
  safetyResult.value = null;
  try {
    const result = await bridgeApi.validateAndSaveConfig({ safety: cloneSafety(safetyDraft.value) });
    safetyResult.value = result;
    if (result.saved) {
      adoptConfig(result.config);
      void loadRegistry();
    }
    return result;
  } catch (error) {
    configActionError.value = errorMessage(error, "Could not save safety policy");
    return null;
  } finally {
    safetySaving.value = false;
  }
}

/** Resets all registry/config state (used by tests). */
export function resetRegistryState(): void {
  registry.value = null;
  registryLoading.value = false;
  registryError.value = "";
  registryTab.value = "rules";
  registryFilters.value = { ...EMPTY_REGISTRY_FILTERS };
  config.value = null;
  configLoading.value = false;
  configError.value = "";
  configDraft.value = "";
  configFormat.value = "yaml";
  configDirty.value = false;
  configEdited.value = false;
  configResult.value = null;
  configSaving.value = false;
  configValidating.value = false;
  configActionError.value = "";
  safetyDraft.value = { trashFirst: true, extraProtectedPaths: [], allowDestructive: false, maxConcurrency: 4 };
  safetySaving.value = false;
  safetyResult.value = null;
  registryRequest = null;
  configRequest = null;
}
