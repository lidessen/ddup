import { derived, mapSignal, signal } from "meowjsx/signal";
import {
  appearance,
  DURATION_PRESETS,
  INTERFACE_FONTS,
  interfaceFont,
  keepAwakeDefaults,
  setInterfaceFont,
  setKeepAwakeDefaults,
  setThemeMode,
  THEME_MODES,
  themeMode,
} from "../settings-store";
import {
  addSafetyProtectedPath,
  config,
  configActionError,
  loadConfig,
  removeSafetyProtectedPath,
  resetSafetyDraft,
  safetyDraft,
  safetyDraftDirty,
  safetyResult,
  safetySaving,
  saveSafetyDraft,
  setSafetyDraft,
} from "../registry-store";
import { resetAwakeControlsToDefaults } from "../telemetry-store";
import type { SaveConfigResultDTO } from "../types";
import { Icon } from "./icons";
import { ariaBool } from "./shared";

export const protectedPathInput = signal("");

const safetySaveDisabled = derived(() => !safetyDraftDirty.value || safetySaving.value);

function submitProtectedPath(): void {
  if (addSafetyProtectedPath(protectedPathInput.value)) protectedPathInput.value = "";
}

function SafetyResultBanner({ result }: { result: SaveConfigResultDTO }) {
  if (result.valid) {
    return (
      <div class="result-banner" data-valid="true" role="status" data-testid="safety-result">
        <Icon name="check" />
        <span>{result.saved ? `Safety policy saved to ${result.path} (${result.format}).` : "Safety policy is valid."}</span>
      </div>
    );
  }
  return (
    <div class="result-banner" data-valid="false" role="alert" data-testid="safety-result">
      <Icon name="alert" />
      <div>
        <strong>Safety policy could not be saved</strong>
        <ul class="result-errors">
          {result.errors.map(message => (
            <li class="mono">{message}</li>
          ))}
        </ul>
      </div>
    </div>
  );
}

function AppearanceSection() {
  return (
    <section class="panel settings-section" aria-label="Appearance">
      <header class="panel-head">
        <h2>
          <Icon name="sun" />
          Appearance
        </h2>
        <span class="muted">
          {mapSignal(appearance, mode => (mode === "night" ? "Night · dark glass" : "Day · pearl glass"))}
        </span>
      </header>
      <div class="settings-field">
        <div class="settings-field-copy">
          <span class="settings-label">Theme mode</span>
          <span class="muted">Follow macOS automatically, or pin Day or Night.</span>
        </div>
        <div class="segmented" role="group" aria-label="Theme mode">
          {THEME_MODES.map(mode => (
            <button
              type="button"
              class="seg-btn"
              data-mode={mode.value}
              aria-pressed={mapSignal(themeMode, current => ariaBool(current === mode.value))}
              onClick={() => setThemeMode(mode.value)}
            >
              {mode.label}
            </button>
          ))}
        </div>
      </div>
      <div class="settings-field">
        <div class="settings-field-copy">
          <span class="settings-label">Font</span>
          <span class="muted">Interface typeface. Metrics stay tabular monospace.</span>
        </div>
        <div class="segmented" role="group" aria-label="Interface font">
          {INTERFACE_FONTS.map(font => (
            <button
              type="button"
              class="seg-btn"
              data-font={font.toLowerCase()}
              aria-pressed={mapSignal(interfaceFont, current => ariaBool(current === font))}
              onClick={() => setInterfaceFont(font)}
            >
              {font}
            </button>
          ))}
        </div>
      </div>
    </section>
  );
}

function SafetyPolicySection() {
  return (
    <section class="panel settings-section" aria-label="Safety policy">
      <header class="panel-head">
        <h2>
          <Icon name="shield" />
          Safety Policy
        </h2>
        <div class="settings-head-actions">
          {mapSignal(safetyDraftDirty, dirty =>
            dirty ? (
              <span class="badge badge-status" data-tone="warn">
                Unsaved changes
              </span>
            ) : null,
          )}
          <button type="button" class="btn btn-quiet" onClick={() => void loadConfig()}>
            <Icon name="refresh" />
            Reload
          </button>
        </div>
      </header>
      <p class="settings-hint muted">
        Persisted to your single DDUP config file through ValidateAndSaveConfig.
        {mapSignal(config, view => (view ? ` (${view.path})` : ""))}
      </p>
      <div class="settings-field">
        <label class="check-row settings-check">
          <input
            type="checkbox"
            id="settings-trash-first"
            checked={mapSignal(safetyDraft, draft => draft.trashFirst)}
            onChange={(event: Event) => setSafetyDraft({ trashFirst: (event.target as HTMLInputElement).checked })}
          />
          <span>
            <span class="settings-label">Trash-first deletion</span>
            <span class="muted block">Move deleted items to the Trash instead of deleting permanently.</span>
          </span>
        </label>
      </div>
      <div class="settings-field">
        <label class="check-row settings-check">
          <input
            type="checkbox"
            id="settings-allow-destructive"
            checked={mapSignal(safetyDraft, draft => draft.allowDestructive)}
            onChange={(event: Event) => setSafetyDraft({ allowDestructive: (event.target as HTMLInputElement).checked })}
          />
          <span>
            <span class="settings-label">Allow destructive entries</span>
            <span class="muted block">Destructive rules still require explicit confirmation before execution.</span>
          </span>
        </label>
      </div>
      <div class="settings-field">
        <label class="settings-field-copy" for="settings-max-concurrency">
          <span class="settings-label">Max concurrency</span>
          <span class="muted">Upper bound on parallel scan/execute workers (at least 1).</span>
        </label>
        <input
          type="number"
          id="settings-max-concurrency"
          class="mono number-input"
          min="1"
          max="16"
          step="1"
          value={mapSignal(safetyDraft, draft => String(draft.maxConcurrency))}
          onChange={(event: Event) => {
            const parsed = Number.parseInt((event.target as HTMLInputElement).value, 10);
            setSafetyDraft({ maxConcurrency: Number.isFinite(parsed) ? parsed : 0 });
          }}
        />
      </div>
      <div class="settings-field settings-field-stack">
        <div class="settings-field-copy">
          <span class="settings-label">Extra protected paths</span>
          <span class="muted">Additive guardrails: paths DDUP must never touch.</span>
        </div>
        {mapSignal(safetyDraft, draft =>
          draft.extraProtectedPaths.length === 0 ? (
            <p class="muted">No extra protected paths configured.</p>
          ) : (
            <ul class="protected-path-list">
              {draft.extraProtectedPaths.map((path, index) => (
                <li class="protected-path" data-path={path}>
                  <code class="mono">{path}</code>
                  <button
                    type="button"
                    class="icon-btn"
                    aria-label={`Remove protected path ${path}`}
                    onClick={() => removeSafetyProtectedPath(index)}
                  >
                    <Icon name="close" />
                  </button>
                </li>
              ))}
            </ul>
          ),
        )}
        <div class="protected-path-add">
          <input
            type="text"
            id="settings-protected-path-input"
            aria-label="Add protected path"
            placeholder="~/Projects or /Volumes/Archive"
            value={mapSignal(protectedPathInput, value => value)}
            onInput={(event: Event) => {
              protectedPathInput.value = (event.target as HTMLInputElement).value;
            }}
          />
          <button type="button" class="btn btn-quiet" id="settings-add-protected-path" onClick={() => submitProtectedPath()}>
            <Icon name="plus" />
            Add
          </button>
        </div>
        <span class="muted settings-hint">Absolute path, ~/…, or $HOME/…</span>
      </div>
      <div class="settings-actions">
        <button
          type="button"
          class="btn btn-primary"
          id="settings-save-safety"
          disabled={mapSignal(safetySaveDisabled, disabled => disabled)}
          onClick={() => void saveSafetyDraft()}
        >
          <Icon name="check" />
          {mapSignal(safetySaving, saving => (saving ? "Saving…" : "Save Safety Policy"))}
        </button>
        <button
          type="button"
          class="btn btn-quiet"
          id="settings-reset-safety"
          disabled={mapSignal(safetyDraftDirty, dirty => !dirty)}
          onClick={() => resetSafetyDraft()}
        >
          Reset
        </button>
      </div>
      {mapSignal(configActionError, error => (error ? <p class="error-copy" role="alert">{error}</p> : null))}
      {mapSignal(safetyResult, result => (result ? <SafetyResultBanner result={result} /> : null))}
    </section>
  );
}

function KeepAwakeDefaultsSection() {
  return (
    <section class="panel settings-section" aria-label="Keep Awake defaults">
      <header class="panel-head">
        <h2>
          <Icon name="coffee" />
          Keep Awake Defaults
        </h2>
        <span class="muted">Used by the header switch and popover picker</span>
      </header>
      <div class="settings-field">
        <div class="settings-field-copy">
          <span class="settings-label">Default duration</span>
          <span class="muted">Timer applied when Keep Awake starts without an explicit pick.</span>
        </div>
        <div class="duration-presets" role="group" aria-label="Keep Awake default duration">
          {DURATION_PRESETS.map(preset => (
            <button
              type="button"
              class="preset-btn"
              data-default-preset={String(preset.seconds)}
              aria-pressed={mapSignal(keepAwakeDefaults, defaults => ariaBool(defaults.durationSeconds === preset.seconds))}
              onClick={() => {
                setKeepAwakeDefaults({ durationSeconds: preset.seconds });
                resetAwakeControlsToDefaults();
              }}
            >
              {preset.label}
            </button>
          ))}
        </div>
      </div>
      <div class="settings-field">
        <label class="check-row settings-check">
          <input
            type="checkbox"
            id="settings-awake-prevent-display"
            checked={mapSignal(keepAwakeDefaults, defaults => defaults.preventDisplay)}
            onChange={(event: Event) => {
              setKeepAwakeDefaults({ preventDisplay: (event.target as HTMLInputElement).checked });
              resetAwakeControlsToDefaults();
            }}
          />
          <span>
            <span class="settings-label">Prevent display sleep by default</span>
            <span class="muted block">Also keeps the screen awake while Keep Awake is active.</span>
          </span>
        </label>
      </div>
    </section>
  );
}

export function SettingsView() {
  return (
    <section class="view view-settings" aria-label="Settings">
      <header class="view-head">
        <div>
          <p class="eyebrow">Workbench</p>
          <h1 class="view-title-large">Settings</h1>
          <p class="view-sub">Appearance, tabular typography, safety guardrails, and Keep Awake defaults.</p>
        </div>
      </header>
      <div class="settings-grid">
        <AppearanceSection />
        <KeepAwakeDefaultsSection />
        <div class="settings-wide">
          <SafetyPolicySection />
        </div>
      </div>
    </section>
  );
}
