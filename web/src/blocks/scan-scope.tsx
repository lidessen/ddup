import { mapSignal } from "meowjsx/signal";
import { formatBytes, formatPercent } from "../format";
import { registry, registryError, registryLoading } from "../registry-store";
import { snapshot } from "../telemetry-store";
import type { RegistryEntryDTO } from "../types";
import { Icon } from "./icons";
import { RiskBadge } from "./shared";

const categories: Record<string, [string, string]> = {
  "package-managers": ["Package managers", "layers"],
  "dev-caches": ["Build caches", "terminal"],
  "dev-tools": ["Developer tools", "tree"],
  "ios-devices": ["iOS devices", "disk"],
  "app-updates": ["Applications", "upgrade"],
  toolchains: ["Toolchains", "terminal"],
  xcode: ["Xcode", "folder"],
  logs: ["Logs", "clock"],
};

function StorageLine() {
  return mapSignal(snapshot, snap => {
    if (!snap) return null;
    const disk = snap.disk;
    if (disk.status === "unavailable") {
      return <p class="muted" title={disk.diagnostic}>Storage unavailable</p>;
    }
    return (
      <div class="storage-line">
        <Icon name="disk" />
        <strong>Storage</strong>
        <div class="meter" role="meter" aria-label="Disk usage" aria-valuemin="0" aria-valuemax="100"
          aria-valuenow={String(Math.round(disk.used_percent))} title={formatPercent(disk.used_percent) + " used"}>
          <span class="meter-fill" style={{ width: Math.max(0, Math.min(100, disk.used_percent)) + "%" }} />
        </div>
        <span><strong>{formatBytes(disk.available_bytes)} free</strong> of {formatBytes(disk.total_bytes)}</span>
      </div>
    );
  });
}

function ScopeGroup({ category, rules }: { category: string; rules: RegistryEntryDTO[] }) {
  const [label, icon] = categories[category] ?? [category.replaceAll("-", " ") || "Other", "folder"];
  return (
    <details class="scope-group">
      <summary>
        <Icon name="chevron-right" />
        <Icon name={icon} />
        <strong>{label}</strong>
        <span class="scope-examples">{rules.map(rule => rule.name).join(", ")}</span>
        <span>{rules.length} {rules.length === 1 ? "rule" : "rules"}</span>
      </summary>
      <ul>
        {rules.map(rule => (
          <li>
            <div><strong>{rule.name}</strong><p class="muted">{rule.description}</p></div>
            {rule.requiresFda ? <span class="muted">Full Disk Access</span> : null}
            <RiskBadge risk={rule.risk} />
          </li>
        ))}
      </ul>
    </details>
  );
}

/** Show the enabled checks before a read-only scan. Selection follows the scan. */
export function ScanScope({ kind }: { kind: "cleanup" | "upgrade" }) {
  return (
    <section class="scan-scope">
      {kind === "cleanup" ? <StorageLine /> : null}
      <h2>{kind === "cleanup" ? "Run a scan to find reclaimable space" : "Scan for available software updates"}</h2>
      {mapSignal(registryError, error => error ? <p class="error-copy" role="alert">{error}</p> : null)}
      {mapSignal(registry, data => {
        if (!data) return mapSignal(registryLoading, loading => loading ? <p class="muted">Loading rules…</p> : null);
        const groups = new Map<string, RegistryEntryDTO[]>();
        for (const rule of data.entries) {
          if (rule.kind !== kind || !rule.enabled) continue;
          const entries = groups.get(rule.category) ?? [];
          entries.push(rule);
          groups.set(rule.category, entries);
        }
        if (!groups.size) return <p class="muted">No enabled rules. <a href="#registry">View registry</a></p>;
        return Array.from(groups, ([category, rules]) => <ScopeGroup category={category} rules={rules} />);
      })}
      <p class="scope-hint"><Icon name="shield" /> Scanning is read-only. Choose what to {kind === "cleanup" ? "clean" : "upgrade"} afterwards.</p>
    </section>
  );
}
