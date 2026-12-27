import { mapSignal } from "meowjsx/signal";
import { awakeBackendLabel, formatClockTime, parseTimestamp } from "../format";
import { DURATION_PRESETS } from "../settings-store";
import {
  awake,
  awakeActive,
  awakeBusy,
  awakeControlsDisabled,
  awakeDuration,
  awakeError,
  awakePreventDisplay,
  awakeRemainingText,
  awakeSupported,
  quickToggleAwake,
  setAwakeControlDuration,
  setAwakePreventDisplay,
  toggleKeepAwake,
} from "../telemetry-store";
import { Icon } from "./icons";
import { ariaBool } from "./shared";

/** Header quick Keep Awake pill / switch. Uses the persisted defaults. */
export function KeepAwakeQuickPill() {
  return (
    <button
      type="button"
      id="ddup-awake-pill"
      class="awake-pill"
      data-app-region="no-drag"
      role="switch"
      aria-label="Keep Awake"
      aria-checked={mapSignal(awakeActive, ariaBool)}
      aria-busy={mapSignal(awakeBusy, ariaBool)}
      data-active={mapSignal(awakeActive, value => ariaBool(value))}
      disabled={mapSignal(awakeControlsDisabled, value => value)}
      title={mapSignal(awakeRemainingText, text => `Keep Awake · ${text}`)}
      onClick={() => void quickToggleAwake()}
    >
      <Icon name="coffee" />
      <span class="awake-pill-label">Keep Awake</span>
      <span class="awake-pill-state mono">{mapSignal(awakeRemainingText, text => text)}</span>
      <span class="switch-track" aria-hidden="true">
        <span class="switch-thumb" />
      </span>
    </button>
  );
}

/** Overview Keep Awake control card: toggle, display sleep, duration presets,
 * live countdown, and platform/backend honesty. */
export function KeepAwakeCard() {
  return (
    <section
      class="panel awake-card"
      aria-label="Keep Awake"
      data-active={mapSignal(awakeActive, value => ariaBool(value))}
    >
      <header class="panel-head">
        <h2>
          <Icon name="coffee" />
          Keep Awake
        </h2>
        <button
          type="button"
          id="ddup-awake-toggle"
          class="awake-toggle"
          role="switch"
          aria-label="Keep Awake"
          aria-checked={mapSignal(awakeActive, ariaBool)}
          disabled={mapSignal(awakeControlsDisabled, value => value)}
          onClick={() => void toggleKeepAwake()}
        >
          <span class="switch-track" aria-hidden="true">
            <span class="switch-thumb" />
          </span>
          <span class="awake-state">{mapSignal(awakeActive, active => (active ? "On" : "Off"))}</span>
        </button>
      </header>
      <div class="awake-body">
        <div class="awake-status-row">
          <span class="awake-status-label">Remaining</span>
          <span class="awake-remaining mono" id="ddup-awake-remaining">
            {mapSignal(awakeRemainingText, text => text)}
          </span>
        </div>
        <label class="check-row">
          <input
            type="checkbox"
            id="ddup-awake-prevent-display"
            checked={mapSignal(awakePreventDisplay, value => value)}
            disabled={mapSignal(awakeControlsDisabled, value => value)}
            onChange={(event: Event) => void setAwakePreventDisplay((event.target as HTMLInputElement).checked)}
          />
          <span>Prevent display sleep</span>
        </label>
        <div class="duration-presets" role="group" aria-label="Keep Awake duration">
          {DURATION_PRESETS.map(preset => (
            <button
              type="button"
              class="preset-btn"
              data-preset={String(preset.seconds)}
              aria-pressed={mapSignal(awakeDuration, seconds => ariaBool(seconds === preset.seconds))}
              disabled={mapSignal(awakeControlsDisabled, value => value)}
              onClick={() => void setAwakeControlDuration(preset.seconds)}
            >
              {preset.label}
            </button>
          ))}
        </div>
        <dl class="awake-facts">
          <div>
            <dt>Platform</dt>
            <dd class="mono">{mapSignal(awake, status => awakeBackendLabel(status))}</dd>
          </div>
          <div>
            <dt>Timer</dt>
            <dd class="mono">
              {mapSignal(awake, status => {
                if (!status?.active) return "—";
                if (parseTimestamp(status.expires_at)) return `Until ${formatClockTime(status.expires_at)}`;
                return "No expiry";
              })}
            </dd>
          </div>
        </dl>
        {mapSignal(awakeSupported, supported =>
          !supported ? (
            <p class="awake-warning" role="status">
              <Icon name="alert" />
              <span>{mapSignal(awake, status => status?.diagnostic || "Keep Awake is not supported on this platform.")}</span>
            </p>
          ) : null,
        )}
        {mapSignal(awakeError, error => (error ? <p class="error-copy" role="alert">{error}</p> : null))}
      </div>
    </section>
  );
}
