import type { MainView } from "../navigation";

export function DdupMark() {
  return (
    <svg class="brand-mark" viewBox="0 0 24 24" role="img" aria-label="DDUP">
      <rect x="1.5" y="1.5" width="21" height="21" rx="6.2" fill="var(--aqua)" />
      <path
        d="M6.8 7.1h4.4a4.9 4.9 0 0 1 0 9.8H6.8V7.1Z"
        fill="none"
        stroke="var(--glow)"
        stroke-width="1.9"
        stroke-linejoin="round"
      />
      <path
        d="M12.6 7.1h1.6a4.9 4.9 0 0 1 0 9.8h-1.6"
        fill="none"
        stroke="var(--glow)"
        stroke-width="1.9"
        stroke-linecap="round"
        opacity=".68"
      />
      <path d="M9.2 12h2.1" stroke="var(--glow)" stroke-width="1.9" stroke-linecap="round" />
    </svg>
  );
}

/** Inline Lucide-derived icon sprite (ISC). */
export function Sprite() {
  return (
    <svg class="pearl-sprite" aria-hidden="true" focusable="false" width="0" height="0">
      <defs>
        <symbol id="ddup-ico-overview" viewBox="0 0 24 24" stroke-width="2">
          <path d="M4 15a8 8 0 0 1 16 0" />
          <path d="m12 15 3.6-3.6" />
          <path d="M4 19h16" />
          <circle cx="12" cy="15" r="1.4" />
        </symbol>
        <symbol id="ddup-ico-spark" viewBox="0 0 24 24" stroke-width="2">
          <path d="M11.4 4.2c.6 4.4 2.8 6.6 7.2 7.2-4.4.6-6.6 2.8-7.2 7.2-.6-4.4-2.8-6.6-7.2-7.2 4.4-.6 6.6-2.8 7.2-7.2Z" />
          <path d="M18.7 3.4c.2 1.2.7 1.7 1.9 1.9-1.2.2-1.7.7-1.9 1.9-.2-1.2-.7-1.7-1.9-1.9 1.2-.2 1.7-.7 1.9-1.9Z" stroke-width="1.2" />
        </symbol>
        <symbol id="ddup-ico-upgrade" viewBox="0 0 24 24" stroke-width="2">
          <circle cx="12" cy="12" r="9" />
          <path d="M12 16V8" />
          <path d="m8.5 11.5 3.5-3.5 3.5 3.5" />
        </symbol>
        <symbol id="ddup-ico-layers" viewBox="0 0 24 24" stroke-width="2">
          <path d="M12 3.8 3.8 8l8.2 4.2L20.2 8 12 3.8Z" />
          <path d="M3.8 12.2 12 16.4l8.2-4.2" />
          <path d="M3.8 16.2 12 20.4l8.2-4.2" />
        </symbol>
        <symbol id="ddup-ico-clock" viewBox="0 0 24 24" stroke-width="2">
          <circle cx="12" cy="12" r="9" />
          <path d="M12 7v5l3.2 2" />
        </symbol>
        <symbol id="ddup-ico-sliders" viewBox="0 0 24 24" stroke-width="2">
          <line x1="21" x2="14" y1="4" y2="4" />
          <line x1="10" x2="3" y1="4" y2="4" />
          <line x1="21" x2="12" y1="12" y2="12" />
          <line x1="8" x2="3" y1="12" y2="12" />
          <line x1="21" x2="16" y1="20" y2="20" />
          <line x1="12" x2="3" y1="20" y2="20" />
          <line x1="14" x2="14" y1="2" y2="6" />
          <line x1="8" x2="8" y1="10" y2="14" />
          <line x1="16" x2="16" y1="18" y2="22" />
        </symbol>
        <symbol id="ddup-ico-coffee" viewBox="0 0 24 24" stroke-width="2">
          <path d="M4 9h12v5a5 5 0 0 1-5 5H9a5 5 0 0 1-5-5V9Z" />
          <path d="M16 10h1.8a3 3 0 0 1 0 6H16" />
          <path d="M8 3c0 1.2-1 1.6-1 2.8M12 3c0 1.2-1 1.6-1 2.8" />
        </symbol>
        <symbol id="ddup-ico-sun" viewBox="0 0 24 24" stroke-width="2">
          <circle cx="12" cy="12" r="4" />
          <path d="M12 2v2M12 20v2M4.93 4.93l1.41 1.41M17.66 17.66l1.41 1.41M2 12h2M20 12h2M6.34 17.66l-1.41 1.41M19.07 4.93l-1.41 1.41" />
        </symbol>
        <symbol id="ddup-ico-moon" viewBox="0 0 24 24" stroke-width="2">
          <path d="M20 14.5A8 8 0 0 1 9.5 4 8 8 0 1 0 20 14.5Z" />
        </symbol>
        <symbol id="ddup-ico-search" viewBox="0 0 24 24" stroke-width="2">
          <circle cx="11" cy="11" r="7" />
          <path d="m20 20-3.4-3.4" />
        </symbol>
        <symbol id="ddup-ico-refresh" viewBox="0 0 24 24" stroke-width="2">
          <path d="M3 12a9 9 0 1 0 9-9 9.75 9.75 0 0 0-6.74 2.74L3 8" />
          <path d="M3 3v5h5" />
        </symbol>
        <symbol id="ddup-ico-play" viewBox="0 0 24 24" stroke-width="2">
          <polygon points="6 3 20 12 6 21 6 3" />
        </symbol>
        <symbol id="ddup-ico-shield" viewBox="0 0 24 24" stroke-width="2">
          <path d="M12 3.4 5.6 5.9v5.5c0 4.2 2.6 7.5 6.4 9.2 3.8-1.7 6.4-5 6.4-9.2V5.9L12 3.4Z" />
          <path d="m9 11.9 2.1 2.1 3.9-4" />
        </symbol>
        <symbol id="ddup-ico-alert" viewBox="0 0 24 24" stroke-width="2">
          <path d="M10.3 4.2 2.6 17.5A1.6 1.6 0 0 0 4 20h16a1.6 1.6 0 0 0 1.4-2.5L13.7 4.2a1.95 1.95 0 0 0-3.4 0Z" />
          <path d="M12 9v4" />
          <path d="M12 17h.01" />
        </symbol>
        <symbol id="ddup-ico-lock" viewBox="0 0 24 24" stroke-width="2">
          <rect width="18" height="11" x="3" y="11" rx="2" ry="2" />
          <path d="M7 11V7a5 5 0 0 1 10 0v4" />
        </symbol>
        <symbol id="ddup-ico-unlock" viewBox="0 0 24 24" stroke-width="2">
          <rect width="18" height="11" x="3" y="11" rx="2" ry="2" />
          <path d="M7 11V7a5 5 0 0 1 9.6-2" />
        </symbol>
        <symbol id="ddup-ico-power" viewBox="0 0 24 24" stroke-width="2">
          <path d="M12 2v10" />
          <path d="M18.4 6.6a9 9 0 1 1-12.8 0" />
        </symbol>
        <symbol id="ddup-ico-trash" viewBox="0 0 24 24" stroke-width="2">
          <path d="M3 6h18" />
          <path d="M8 6V4h8v2" />
          <path d="M19 6l-1 14a2 2 0 0 1-2 2H8a2 2 0 0 1-2-2L5 6" />
          <path d="M10 11v6M14 11v6" />
        </symbol>
        <symbol id="ddup-ico-terminal" viewBox="0 0 24 24" stroke-width="2">
          <path d="M4 17l6-6-6-6" />
          <path d="M12 19h8" />
        </symbol>
        <symbol id="ddup-ico-chevron" viewBox="0 0 24 24" stroke-width="2">
          <path d="m6 9 6 6 6-6" />
        </symbol>
        <symbol id="ddup-ico-chevron-right" viewBox="0 0 24 24" stroke-width="2">
          <path d="m9 18 6-6-6-6" />
        </symbol>
        <symbol id="ddup-ico-plus" viewBox="0 0 24 24" stroke-width="2">
          <path d="M12 5v14M5 12h14" />
        </symbol>
        <symbol id="ddup-ico-close" viewBox="0 0 24 24" stroke-width="2">
          <path d="M6 6l12 12M18 6 6 18" />
        </symbol>
        <symbol id="ddup-ico-check" viewBox="0 0 24 24" stroke-width="2">
          <path d="m5 12.6 4.5 4.4L19 6.8" />
        </symbol>
        <symbol id="ddup-ico-bluetooth" viewBox="0 0 24 24" stroke-width="2">
          <path d="m7 7 10 10-5 4V3l5 4L7 17" />
        </symbol>
        <symbol id="ddup-ico-cpu" viewBox="0 0 24 24" stroke-width="2">
          <rect x="5" y="5" width="14" height="14" rx="2" />
          <rect x="9" y="9" width="6" height="6" rx="1" />
          <path d="M9 2v3M15 2v3M9 19v3M15 19v3M2 9h3M2 15h3M19 9h3M19 15h3" />
        </symbol>
        <symbol id="ddup-ico-gpu" viewBox="0 0 24 24" stroke-width="2">
          <rect x="2.5" y="5.5" width="19" height="13" rx="2.2" />
          <path d="M6 14.5 9.5 10l2.5 2.6L15 8.5l3 4" />
          <path d="M8 21h8" />
        </symbol>
        <symbol id="ddup-ico-memory" viewBox="0 0 24 24" stroke-width="2">
          <rect x="2.5" y="7" width="19" height="10" rx="2" />
          <path d="M6 7V4M10 7V4M14 7V4M18 7V4M6 20v-3M10 20v-3M14 20v-3M18 20v-3" />
          <path d="M6 11h12M6 14h8" />
        </symbol>
        <symbol id="ddup-ico-disk" viewBox="0 0 24 24" stroke-width="2">
          <rect x="3" y="5" width="18" height="14" rx="2.5" />
          <circle cx="17" cy="15" r="1" />
          <path d="M7 9h7" />
        </symbol>
        <symbol id="ddup-ico-network" viewBox="0 0 24 24" stroke-width="2">
          <path d="M2.5 9.5a14 14 0 0 1 19 0" />
          <path d="M5.5 13a9.5 9.5 0 0 1 13 0" />
          <path d="M8.6 16.4a5 5 0 0 1 6.8 0" />
          <path d="M12 19.5h.01" />
        </symbol>
        <symbol id="ddup-ico-thermal" viewBox="0 0 24 24" stroke-width="2">
          <path d="M10 13.5V5a2 2 0 1 1 4 0v8.5a4 4 0 1 1-4 0Z" />
          <path d="M12 9v6.5" />
        </symbol>
        <symbol id="ddup-ico-camera" viewBox="0 0 24 24" stroke-width="2">
          <path d="M4 7h3l1.5-2h7L17 7h3a1.5 1.5 0 0 1 1.5 1.5v9A1.5 1.5 0 0 1 20 19H4a1.5 1.5 0 0 1-1.5-1.5v-9A1.5 1.5 0 0 1 4 7Z" />
          <circle cx="12" cy="12.5" r="3.4" />
        </symbol>
        <symbol id="ddup-ico-mic" viewBox="0 0 24 24" stroke-width="2">
          <rect x="9" y="2.5" width="6" height="11" rx="3" />
          <path d="M5.5 11.5a6.5 6.5 0 0 0 13 0" />
          <path d="M12 18v3.5M8.5 21.5h7" />
        </symbol>
        <symbol id="ddup-ico-folder" viewBox="0 0 24 24" stroke-width="2">
          <path d="M3 6.5A1.5 1.5 0 0 1 4.5 5h4.2l2 2.2h8.8A1.5 1.5 0 0 1 21 8.7v9.8a1.5 1.5 0 0 1-1.5 1.5h-15A1.5 1.5 0 0 1 3 18.5v-12Z" />
        </symbol>
        <symbol id="ddup-ico-info" viewBox="0 0 24 24" stroke-width="2">
          <circle cx="12" cy="12" r="9" />
          <path d="M12 11v5M12 8h.01" />
        </symbol>
        <symbol id="ddup-ico-tree" viewBox="0 0 24 24" stroke-width="2">
          <rect x="3" y="3.5" width="7" height="5" rx="1.4" />
          <rect x="14" y="9.5" width="7" height="5" rx="1.4" />
          <rect x="14" y="15.5" width="7" height="5" rx="1.4" />
          <path d="M6.5 8.5v8.5h7.5M10 8.5h2l2 3.5" />
        </symbol>
      </defs>
    </svg>
  );
}

const VIEW_ICONS: Record<MainView, string> = {
  overview: "overview",
  cleanup: "spark",
  upgrades: "upgrade",
  registry: "layers",
  history: "clock",
  settings: "sliders",
};

export function ViewIcon({ view }: { view: MainView }) {
  return <Icon name={VIEW_ICONS[view]} />;
}

export function Icon({ name, class: className }: { name: string; class?: string }) {
  return (
    <svg
      class={className ? `ico ${className}` : "ico"}
      viewBox="0 0 24 24"
      fill="none"
      stroke="currentColor"
      stroke-linecap="round"
      stroke-linejoin="round"
      aria-hidden="true"
      focusable="false"
    >
      <use href={`#ddup-ico-${name}`} />
    </svg>
  );
}
