package monitor

import "time"

// CapabilityStatus reports whether a telemetry capability is fully usable,
// partially usable, or unavailable on the current host. Unavailable and
// degraded capabilities always carry a non-empty Diagnostic string (C5/C7).
type CapabilityStatus string

const (
	StatusAvailable   CapabilityStatus = "available"
	StatusDegraded    CapabilityStatus = "degraded"
	StatusUnavailable CapabilityStatus = "unavailable"
)

// Valid reports whether s is one of the closed capability status set.
func (s CapabilityStatus) Valid() bool {
	switch s {
	case StatusAvailable, StatusDegraded, StatusUnavailable:
		return true
	default:
		return false
	}
}

// Health tiers, ordered from healthiest to most constrained.
const (
	TierExcellent = "Excellent"
	TierGood      = "Good"
	TierFair      = "Fair"
	TierPressure  = "Pressure"
)

// Memory pressure levels derived from kern.memorystatus_vm_pressure_level.
const (
	PressureNormal   = "Normal"
	PressureWarning  = "Warning"
	PressureCritical = "Critical"
	PressureUnknown  = "Unknown"
)

// Thermal levels reported by pmset -g therm and derived from CPU speed limits.
const (
	ThermalLevelNormal   = "Normal"
	ThermalLevelFair     = "Fair"
	ThermalLevelSerious  = "Serious"
	ThermalLevelCritical = "Critical"
	ThermalLevelUnknown  = "Unknown"
)

// Network interface classifications.
const (
	InterfaceWiFi     = "Wi-Fi"
	InterfaceEthernet = "Ethernet"
	InterfaceVPN      = "VPN"
	InterfaceCellular = "Cellular"
	InterfaceOther    = "Other"
	InterfaceUnknown  = "Unknown"
)

// Bluetooth device kinds inferred from system_profiler metadata and name.
const (
	DeviceKindAirPods        = "AirPods"
	DeviceKindHeadphones     = "Headphones"
	DeviceKindSpeaker        = "Speaker"
	DeviceKindMouse          = "Mouse"
	DeviceKindKeyboard       = "Keyboard"
	DeviceKindTrackpad       = "Trackpad"
	DeviceKindGameController = "Game Controller"
	DeviceKindOther          = "Other"
)

// Snapshot is an immutable-by-convention, JSON-serializable view of host
// telemetry at a point in time. Sample returns independent copies; callers may
// read or serialize a Snapshot freely without affecting later samples. The
// value contains slices, so Snapshots are not comparable with ==.
type Snapshot struct {
	Timestamp    time.Time        `json:"timestamp"`
	Host         HostInfo         `json:"host"`
	Health       HealthScore      `json:"health"`
	CPU          CPUStats         `json:"cpu"`
	GPU          GPUStats         `json:"gpu"`
	Memory       MemoryStats      `json:"memory"`
	Disk         DiskStats        `json:"disk"`
	Network      NetworkStats     `json:"network"`
	Thermal      ThermalStats     `json:"thermal"`
	Bluetooth    BluetoothStats   `json:"bluetooth"`
	TopProcesses ProcessStats     `json:"top_processes"`
	Media        MediaStatus      `json:"media"`
	Maintenance  MaintenanceStats `json:"maintenance"`
}

// HostInfo contains static host identity plus a live uptime value.
type HostInfo struct {
	Hostname         string           `json:"hostname"`
	ChipModel        string           `json:"chip_model"`
	OSVersion        string           `json:"os_version"`
	OSBuild          string           `json:"os_build"`
	Platform         string           `json:"platform"`
	Arch             string           `json:"arch"`
	TotalMemoryBytes uint64           `json:"total_memory_bytes"`
	LogicalCPUs      int              `json:"logical_cpus"`
	PhysicalCPUs     int              `json:"physical_cpus"`
	PerformanceCPUs  int              `json:"performance_cpus"`
	EfficiencyCPUs   int              `json:"efficiency_cpus"`
	Uptime           time.Duration    `json:"uptime"`
	Status           CapabilityStatus `json:"status"`
	Diagnostic       string           `json:"diagnostic"`
}

// HealthBreakdown lists the non-negative deductions applied to the 100-point
// health baseline per component. Total is their sum; Score is 100 - Total
// clamped to [0,100].
type HealthBreakdown struct {
	CPU     int `json:"cpu"`
	Memory  int `json:"memory"`
	Disk    int `json:"disk"`
	Thermal int `json:"thermal"`
	GPU     int `json:"gpu"`
	Total   int `json:"total"`
}

// DegradedInputCPUUsage is the DegradedInputs entry recorded when CPU usage
// could not be measured, so a zero usage deduction cannot be mistaken for a
// measured idle CPU.
const DegradedInputCPUUsage = "cpu_usage"

// HealthScore is a deterministic 0-100 health score with transparent reasons.
type HealthScore struct {
	Score int    `json:"score"`
	Tier  string `json:"tier"`
	// Reasons explains every applied deduction.
	Reasons []string `json:"reasons"`
	// DegradedInputs names scoring inputs that were not measured and therefore
	// contributed no deduction. It exists for inputs whose absence is
	// otherwise indistinguishable from a healthy measured value (currently
	// DegradedInputCPUUsage); inputs with their own CapabilityStatus are
	// reported there.
	DegradedInputs []string        `json:"degraded_inputs,omitempty"`
	Breakdown      HealthBreakdown `json:"breakdown"`
}

// CoreUsage is one logical CPU core's utilization.
type CoreUsage struct {
	Index        int     `json:"index"`
	UsagePercent float64 `json:"usage_percent"`
}

// CPUStats is CPU utilization telemetry. PerCore, User/System split, and
// temperature each carry their own status so unavailable sub-capabilities are
// never confused with real zero values.
type CPUStats struct {
	UsagePercent float64 `json:"usage_percent"`
	// UsageAvailable reports whether UsagePercent was actually measured.
	// When false (ps blocked, parse failure, or an unsupported platform)
	// UsagePercent and IdlePercent are zero placeholders, not idle readings,
	// and consumers must not read them as measurements.
	UsageAvailable bool             `json:"usage_available"`
	UserPercent    float64          `json:"user_percent"`
	SystemPercent  float64          `json:"system_percent"`
	IdlePercent    float64          `json:"idle_percent"`
	LoadAvg        [3]float64       `json:"load_avg"`
	PerCore        []CoreUsage      `json:"per_core"`
	PerCoreStatus  CapabilityStatus `json:"per_core_status"`
	SplitStatus    CapabilityStatus `json:"split_status"`
	TempCelsius    *float64         `json:"temp_celsius"`
	TempStatus     CapabilityStatus `json:"temp_status"`
	Status         CapabilityStatus `json:"status"`
	Diagnostic     string           `json:"diagnostic"`
}

// GPUStats is GPU utilization telemetry. Nil pointers mean the metric was not
// available zero-root and are explained by Diagnostic.
type GPUStats struct {
	Name               string           `json:"name"`
	UtilizationPercent *float64         `json:"utilization_percent"`
	RendererPercent    *float64         `json:"renderer_percent"`
	TilerPercent       *float64         `json:"tiler_percent"`
	PowerWatts         *float64         `json:"power_watts"`
	TempCelsius        *float64         `json:"temp_celsius"`
	InUseMemoryBytes   *uint64          `json:"in_use_memory_bytes"`
	Status             CapabilityStatus `json:"status"`
	Diagnostic         string           `json:"diagnostic"`
}

// MemoryStats is physical memory telemetry.
//
// macOS formula used by the darwin collector (documented for transparency):
//
//	AppBytes        = max(Anonymous pages - Purgeable pages, 0) * pageSize
//	WiredBytes      = Pages wired down * pageSize
//	CompressedBytes = Pages occupied by compressor * pageSize
//	UsedBytes       = AppBytes + WiredBytes + CompressedBytes
//	AvailableBytes  = TotalBytes - UsedBytes
//	CachedBytes     = (File-backed pages + Purgeable pages) * pageSize
type MemoryStats struct {
	TotalBytes      uint64           `json:"total_bytes"`
	UsedBytes       uint64           `json:"used_bytes"`
	AvailableBytes  uint64           `json:"available_bytes"`
	AppBytes        uint64           `json:"app_bytes"`
	WiredBytes      uint64           `json:"wired_bytes"`
	CompressedBytes uint64           `json:"compressed_bytes"`
	CachedBytes     uint64           `json:"cached_bytes"`
	UsedPercent     float64          `json:"used_percent"`
	PressureLevel   string           `json:"pressure_level"`
	Status          CapabilityStatus `json:"status"`
	Diagnostic      string           `json:"diagnostic"`
}

// DiskStats is filesystem capacity telemetry for one mount point.
type DiskStats struct {
	MountPoint     string           `json:"mount_point"`
	TotalBytes     uint64           `json:"total_bytes"`
	UsedBytes      uint64           `json:"used_bytes"`
	AvailableBytes uint64           `json:"available_bytes"`
	UsedPercent    float64          `json:"used_percent"`
	Status         CapabilityStatus `json:"status"`
	Diagnostic     string           `json:"diagnostic"`
}

// NetworkStats is active-interface throughput telemetry. Rates are deltas
// between consecutive samples; the first sample reports counters only and
// marks Status degraded with a priming diagnostic. LatencyMs is an optional
// best-effort probe and remains nil when not performed.
type NetworkStats struct {
	ActiveInterface string           `json:"active_interface"`
	InterfaceType   string           `json:"interface_type"`
	Connected       bool             `json:"connected"`
	RxBytesPerSec   float64          `json:"rx_bytes_per_sec"`
	TxBytesPerSec   float64          `json:"tx_bytes_per_sec"`
	TotalRxBytes    uint64           `json:"total_rx_bytes"`
	TotalTxBytes    uint64           `json:"total_tx_bytes"`
	LatencyMs       *float64         `json:"latency_ms"`
	Status          CapabilityStatus `json:"status"`
	Diagnostic      string           `json:"diagnostic"`
}

// ThermalStats is opportunistic thermal telemetry. Nil pointers indicate
// metrics that could not be read zero-root and are described by Diagnostic.
type ThermalStats struct {
	ThermalLevel         string           `json:"thermal_level"`
	CPUSpeedLimitPercent *int             `json:"cpu_speed_limit_percent"`
	TempCelsius          *float64         `json:"temp_celsius"`
	FanRPM               *int             `json:"fan_rpm"`
	Status               CapabilityStatus `json:"status"`
	Diagnostic           string           `json:"diagnostic"`
}

// BluetoothDevice is one remembered or connected Bluetooth device.
type BluetoothDevice struct {
	Name                string `json:"name"`
	Address             string `json:"address"`
	Kind                string `json:"kind"`
	Connected           bool   `json:"connected"`
	BatteryPercent      *int   `json:"battery_percent"`
	LeftBatteryPercent  *int   `json:"left_battery_percent"`
	RightBatteryPercent *int   `json:"right_battery_percent"`
	CaseBatteryPercent  *int   `json:"case_battery_percent"`
}

// BluetoothStats is a cached Bluetooth battery snapshot. UpdatedAt records
// when the background probe last completed, even if the cached status is
// unavailable.
type BluetoothStats struct {
	Devices    []BluetoothDevice `json:"devices"`
	UpdatedAt  time.Time         `json:"updated_at"`
	Status     CapabilityStatus  `json:"status"`
	Diagnostic string            `json:"diagnostic"`
}

// ProcessInfo is one process from the top-process sampler.
type ProcessInfo struct {
	PID         int     `json:"pid"`
	Name        string  `json:"name"`
	MemoryBytes uint64  `json:"memory_bytes"`
	CPUPercent  float64 `json:"cpu_percent"`
}

// ProcessStats lists the top processes by CPU and by memory, each capped at
// Limit.
type ProcessStats struct {
	ByCPU      []ProcessInfo    `json:"by_cpu"`
	ByMemory   []ProcessInfo    `json:"by_memory"`
	Limit      int              `json:"limit"`
	Status     CapabilityStatus `json:"status"`
	Diagnostic string           `json:"diagnostic"`
}

// MediaStatus reflects camera and microphone in-use state when the host
// exposes it zero-root. Nil pointers mean the state is unknown (not false).
type MediaStatus struct {
	CameraInUse   *bool            `json:"camera_in_use"`
	MicInUse      *bool            `json:"mic_in_use"`
	CameraClients []string         `json:"camera_clients"`
	MicClients    []string         `json:"mic_clients"`
	Status        CapabilityStatus `json:"status"`
	Diagnostic    string           `json:"diagnostic"`
}

// MaintenanceStats summarizes successful DDUP cleanup and upgrade history.
type MaintenanceStats struct {
	CleanedBytes  int64            `json:"cleaned_bytes"`
	UpgradedCount int64            `json:"upgraded_count"`
	CleanedRuns   int64            `json:"cleaned_runs"`
	LastCleanupAt time.Time        `json:"last_cleanup_at"`
	LastUpgradeAt time.Time        `json:"last_upgrade_at"`
	Status        CapabilityStatus `json:"status"`
	Diagnostic    string           `json:"diagnostic"`
}
