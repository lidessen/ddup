import { derived, mapSignal } from "meowjsx/signal";
import { PRIMITIVE_TYPES } from "../format";
import {
  config,
  configActionError,
  configDirty,
  configDraft,
  configError,
  configFormat,
  configLoading,
  configResult,
  configSaving,
  configValidating,
  filteredRegistry,
  loadConfig,
  loadRegistry,
  patchRegistryFilter,
  registry,
  registryError,
  registryFilters,
  registryLoading,
  registryTab,
  resetRegistryFilters,
  saveConfig,
  setConfigDraft,
  setConfigFormat,
  setRegistryTab,
  validateConfig,
} from "../registry-store";
import type { ConfigViewDTO, RegistryEntryDTO, RegistryViewDTO, SaveConfigResultDTO } from "../types";
import { Icon } from "./icons";
import { RiskBadge, ToneBadge, ariaBool } from "./shared";

const configBusy = derived(() => configSaving.value || configValidating.value);
const configConflict = derived(() => Boolean(config.value?.conflict));
const configSaveDisabled = derived(() => configBusy.value || configConflict.value);
const filtersActive = derived(() => {
  const filters = registryFilters.value;
  return (
    filters.kind !== "all" ||
    filters.category !== "all" ||
    filters.primitive !== "all" ||
    filters.risk !== "all" ||
    filters.search.trim() !== ""
  );
});

function RegistryCounts({ view }: { view: RegistryViewDTO }) {
  const counts = view.counts;
  return (
    <dl class="registry-counts" aria-label="Registry counts">
      <div>
        <dt>Total</dt>
        <dd class="mono">{counts.total}</dd>
      </div>
      <div>
        <dt>Enabled</dt>
        <dd class="mono">{counts.enabled}</dd>
      </div>
      <div>
        <dt>Disabled</dt>
        <dd class="mono">{counts.disabled}</dd>
      </div>
      <div>
        <dt>Cleanup</dt>
        <dd class="mono">{counts.cleanup}</dd>
      </div>
      <div>
        <dt>Upgrade</dt>
        <dd class="mono">{counts.upgrade}</dd>
      </div>
      <div>
        <dt>Built-in</dt>
        <dd class="mono">{counts.builtin}</dd>
      </div>
      <div>
        <dt>Custom</dt>
        <dd class="mono">{counts.custom}</dd>
      </div>
      <div>
        <dt>Needs FDA</dt>
        <dd class="mono">{counts.requiresFda}</dd>
      </div>
    </dl>
  );
}

function DetectPreconditions({ entry }: { entry: RegistryEntryDTO }) {
  const groups: [string, string[]][] = [
    ["Binaries", entry.detect.binaries],
    ["Paths", entry.detect.paths],
    ["Bundles", entry.detect.bundles],
    ["Env", entry.detect.env],
  ];
  return (
    <div class="detect-grid" aria-label={`Detect preconditions for ${entry.id}`}>
      {groups.map(([label, values]) => (
        <div class="detect-group" data-detect={label.toLowerCase()}>
          <span class="detect-label muted">{label}</span>
          {values.length > 0 ? (
            <span class="detect-values">
              {values.map(value => (
                <code class="detect-value mono">{value}</code>
              ))}
            </span>
          ) : (
            <span class="muted">—</span>
          )}
        </div>
      ))}
    </div>
  );
}

function RegistryEntryCard({ entry }: { entry: RegistryEntryDTO }) {
  return (
    <li class="registry-entry" data-entry={entry.id} data-kind={entry.kind} data-risk={entry.risk} data-enabled={ariaBool(entry.enabled)}>
      <div class="registry-entry-head">
        <div class="registry-entry-title">
          <span class="entry-name">{entry.name}</span>
          <span class="entry-id mono muted">{entry.id}</span>
        </div>
        <div class="registry-entry-badges">
          <RiskBadge risk={entry.risk} />
          <ToneBadge tone="neutral">{entry.kind}</ToneBadge>
          <ToneBadge tone="neutral">{entry.category}</ToneBadge>
          <ToneBadge tone={entry.source === "builtin" ? "neutral" : "aqua"}>{entry.source === "builtin" ? "Builtin" : "Custom"}</ToneBadge>
          {entry.overridden ? (
            <span class="badge badge-status" data-tone="warn" data-testid="overridden-badge">
              Overridden
            </span>
          ) : null}
          <span class="badge badge-status" data-tone={entry.enabled ? "good" : "neutral"} data-testid="enabled-badge">
            {entry.enabled ? "Enabled" : "Disabled"}
          </span>
          {entry.requiresFda ? (
            <span class="badge badge-fda" title="Requires Full Disk Access">
              FDA
            </span>
          ) : null}
        </div>
      </div>
      <p class="registry-description">{entry.description}</p>
      <div class="registry-meta muted">
        <span>Primitive: <code class="mono">{entry.primitive.type}</code></span>
        {entry.primitive.summary ? <span>{entry.primitive.summary}</span> : null}
        {entry.platforms.length > 0 ? <span>Platforms: <span class="mono">{entry.platforms.join(", ")}</span></span> : null}
        {entry.tags.length > 0 ? (
          <span class="registry-tags">
            {entry.tags.map(tag => (
              <span class="badge badge-tag">{tag}</span>
            ))}
          </span>
        ) : null}
      </div>
      {entry.notes ? <p class="registry-notes muted">{entry.notes}</p> : null}
      <details class="registry-details" open>
        <summary>Detect preconditions &amp; primitive spec</summary>
        <DetectPreconditions entry={entry} />
        <div class="primitive-head">
          <span class="muted">Primitive</span>
          <code class="mono">{entry.primitive.type}</code>
          <span class="muted">{entry.primitive.summary}</span>
        </div>
        <pre class="primitive-spec mono" data-testid="primitive-spec">{JSON.stringify(entry.primitive.spec, null, 2)}</pre>
      </details>
    </li>
  );
}

function RulesBrowser() {
  return (
    <div class="registry-rules">
      <div class="toolbar registry-filters" role="group" aria-label="Registry filters">
        <label class="field-inline">
          <span>Kind</span>
          <select
            id="registry-filter-kind"
            aria-label="Filter by kind"
            value={mapSignal(registryFilters, filters => filters.kind)}
            onChange={(event: Event) => patchRegistryFilter({ kind: (event.target as HTMLSelectElement).value as "all" | "cleanup" | "upgrade" })}
          >
            <option value="all">All kinds</option>
            <option value="cleanup">Cleanup</option>
            <option value="upgrade">Upgrade</option>
          </select>
        </label>
        <label class="field-inline">
          <span>Category</span>
          <select
            id="registry-filter-category"
            aria-label="Filter by category"
            value={mapSignal(registryFilters, filters => filters.category)}
            onChange={(event: Event) => patchRegistryFilter({ category: (event.target as HTMLSelectElement).value })}
          >
            <option value="all">All categories</option>
            {mapSignal(registry, view =>
              (view?.categories ?? []).map(category => (
                <option value={category}>{category}</option>
              )),
            )}
          </select>
        </label>
        <label class="field-inline">
          <span>Primitive</span>
          <select
            id="registry-filter-primitive"
            aria-label="Filter by primitive"
            value={mapSignal(registryFilters, filters => filters.primitive)}
            onChange={(event: Event) => patchRegistryFilter({ primitive: (event.target as HTMLSelectElement).value })}
          >
            <option value="all">All primitives</option>
            {PRIMITIVE_TYPES.map(type => (
              <option value={type}>{type}</option>
            ))}
          </select>
        </label>
        <label class="field-inline">
          <span>Risk</span>
          <select
            id="registry-filter-risk"
            aria-label="Filter by risk"
            value={mapSignal(registryFilters, filters => filters.risk)}
            onChange={(event: Event) => patchRegistryFilter({ risk: (event.target as HTMLSelectElement).value as "all" | "safe" | "caution" | "destructive" })}
          >
            <option value="all">All risks</option>
            <option value="safe">Safe</option>
            <option value="caution">Caution</option>
            <option value="destructive">Destructive</option>
          </select>
        </label>
        <div class="search-box">
          <Icon name="search" />
          <input
            type="search"
            id="registry-search"
            aria-label="Search registry entries"
            placeholder="Search id, name, tag, note…"
            value={mapSignal(registryFilters, filters => filters.search)}
            onInput={(event: Event) => patchRegistryFilter({ search: (event.target as HTMLInputElement).value })}
          />
        </div>
        <button
          type="button"
          class="btn btn-quiet"
          onClick={() => resetRegistryFilters()}
          disabled={mapSignal(filtersActive, active => !active)}
        >
          Clear filters
        </button>
      </div>
      {mapSignal(registryError, error => (error ? <p class="error-copy" role="alert">{error}</p> : null))}
      {mapSignal(registryLoading, loading =>
        loading && !registry.value ? <p class="muted" role="status">Loading registry…</p> : null,
      )}
      {mapSignal(filteredRegistry, entries => (
        <div class="registry-results">
          <p class="selection-summary muted">
            <span class="mono">{entries.length}</span> of <span class="mono">{registry.value?.entries.length ?? 0}</span>{" "}
            {registry.value?.entries.length === 1 ? "rule" : "rules"}
          </p>
          {entries.length === 0 ? (
            <section class="panel empty-panel" role="status">
              <div class="empty-title">No rules match the current filters</div>
              <button type="button" class="btn btn-quiet" onClick={() => resetRegistryFilters()}>
                Clear filters
              </button>
            </section>
          ) : (
            <ul class="registry-list">
              {entries.map(entry => (
                <RegistryEntryCard entry={entry} />
              ))}
            </ul>
          )}
        </div>
      ))}
    </div>
  );
}

function ConfigInfo({ view }: { view: ConfigViewDTO }) {
  return (
    <div class="config-meta muted">
      <span class="mono">{view.path}</span>
      <span class="badge badge-neutral">{view.format}</span>
      <span class="badge badge-neutral">v{view.version}</span>
      <span class="badge badge-neutral">{view.exists ? "Saved file" : "Not created yet"}</span>
      {view.overrideCount > 0 ? (
        <span class="badge badge-neutral">
          {view.overrideCount} override{view.overrideCount === 1 ? "" : "s"}
        </span>
      ) : null}
      {view.customEntries > 0 ? (
        <span class="badge badge-neutral">
          {view.customEntries} custom {view.customEntries === 1 ? "entry" : "entries"}
        </span>
      ) : null}
    </div>
  );
}

function ConfigResultBanner({ result }: { result: SaveConfigResultDTO }) {
  if (result.valid) {
    return (
      <div class="result-banner" data-valid="true" role="status" data-testid="config-result">
        <Icon name="check" />
        <span>{result.saved ? `Saved configuration to ${result.path} (${result.format}).` : "Configuration is valid."}</span>
      </div>
    );
  }
  return (
    <div class="result-banner" data-valid="false" role="alert" data-testid="config-result">
      <Icon name="alert" />
      <div>
        <strong>Configuration is invalid</strong>
        <ul class="result-errors">
          {result.errors.map(message => (
            <li class="mono">{message}</li>
          ))}
        </ul>
      </div>
    </div>
  );
}

function ConfigEditor() {
  return (
    <div class="config-editor-wrap">
      {mapSignal(configError, error => (error ? <p class="error-copy" role="alert">{error}</p> : null))}
      {mapSignal(configLoading, loading =>
        loading && !config.value ? <p class="muted" role="status">Loading configuration…</p> : null,
      )}
      {mapSignal(config, view =>
        view?.conflict ? (
          <div class="conflict-banner" role="alert" data-testid="config-conflict">
            <Icon name="alert" />
            <div>
              <strong>Configuration conflict</strong>
              <p>{view.error || "Multiple config files exist in the same directory. Keep only one config.yaml or config.toml."}</p>
            </div>
          </div>
        ) : null,
      )}
      <div class="config-toolbar">
        {mapSignal(config, view => (view ? <ConfigInfo view={view} /> : <span class="muted">Unsaved configuration</span>))}
        <div class="config-toolbar-actions">
          <label class="field-inline">
            <span>Format</span>
            <select
              id="config-format"
              aria-label="Configuration file format"
              value={mapSignal(configFormat, format => format)}
              onChange={(event: Event) => setConfigFormat((event.target as HTMLSelectElement).value === "toml" ? "toml" : "yaml")}
            >
              <option value="yaml">YAML · config.yaml</option>
              <option value="toml">TOML · config.toml</option>
            </select>
          </label>
          <button type="button" class="btn btn-quiet" onClick={() => void loadConfig()}>
            <Icon name="refresh" />
            Reload
          </button>
        </div>
      </div>
      <div class="config-status-row">
        {mapSignal(configDirty, dirty => (dirty ? <span class="badge badge-status" data-tone="warn">Unsaved changes</span> : <span class="badge badge-neutral">In sync</span>))}
        {mapSignal(config, view =>
          view && view.defaultContent ? (
            <button
              type="button"
              class="link-btn"
              onClick={() => setConfigDraft(view.defaultContent)}
              disabled={mapSignal(configBusy, busy => busy)}
            >
              Use default template
            </button>
          ) : null,
        )}
      </div>
      <textarea
        id="config-editor"
        class="config-editor mono"
        aria-label="Configuration content"
        spellcheck={false}
        rows={18}
        value={mapSignal(configDraft, draft => draft)}
        onInput={(event: Event) => setConfigDraft((event.target as HTMLTextAreaElement).value)}
      />
      <div class="config-actions">
        <button
          type="button"
          class="btn btn-quiet"
          id="config-validate"
          disabled={mapSignal(configBusy, busy => busy)}
          onClick={() => void validateConfig()}
        >
          <Icon name="shield" />
          {mapSignal(configValidating, validating => (validating ? "Validating…" : "Validate"))}
        </button>
        <button
          type="button"
          class="btn btn-primary"
          id="config-save"
          disabled={mapSignal(configSaveDisabled, disabled => disabled)}
          onClick={() => void saveConfig()}
        >
          <Icon name="check" />
          {mapSignal(configSaving, saving => (saving ? "Saving…" : "Save Config"))}
        </button>
      </div>
      {mapSignal(configActionError, error => (error ? <p class="error-copy" role="alert">{error}</p> : null))}
      {mapSignal(configResult, result => (result ? <ConfigResultBanner result={result} /> : null))}
    </div>
  );
}

export function RegistryView() {
  return (
    <section class="view view-registry" aria-label="Registry">
      <header class="view-head">
        <div>
          <p class="eyebrow">Workbench</p>
          <h1 class="view-title-large">Registry</h1>
          <p class="view-sub">Inspect declarative cleanup and upgrade rules, then edit the single DDUP config file.</p>
        </div>
        <div class="view-actions">
          <button
            type="button"
            class="btn btn-quiet"
            id="registry-refresh"
            disabled={mapSignal(registryLoading, loading => loading)}
            onClick={() => {
              void loadRegistry();
              void loadConfig();
            }}
          >
            <Icon name="refresh" />
            Refresh
          </button>
        </div>
      </header>
      <div class="segmented registry-tabs" role="tablist" aria-label="Registry sections">
        <button
          type="button"
          class="seg-btn"
          role="tab"
          id="registry-tab-rules"
          data-tab="rules"
          aria-selected={mapSignal(registryTab, tab => ariaBool(tab === "rules"))}
          onClick={() => setRegistryTab("rules")}
        >
          <Icon name="layers" />
          Rules Browser
        </button>
        <button
          type="button"
          class="seg-btn"
          role="tab"
          id="registry-tab-config"
          data-tab="config"
          aria-selected={mapSignal(registryTab, tab => ariaBool(tab === "config"))}
          onClick={() => setRegistryTab("config")}
        >
          <Icon name="sliders" />
          Config Editor
        </button>
      </div>
      {mapSignal(registryTab, tab => {
        if (tab === "config") return <ConfigEditor />;
        return (
          <>
            {mapSignal(registry, view => (view ? <RegistryCounts view={view} /> : null))}
            <RulesBrowser />
          </>
        );
      })}
      <div class="sr-only" aria-live="polite">
        {mapSignal(filteredRegistry, entries => `${entries.length} registry rules`)}
      </div>
    </section>
  );
}
