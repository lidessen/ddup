//go:build !darwin

package monitor

import (
	"context"
	"os"
	"runtime"
)

func (m *Monitor) collectHost(ctx context.Context) HostInfo {
	info := HostInfo{
		Platform: runtime.GOOS,
		Arch:     runtime.GOARCH,
		Status:   StatusDegraded,
		Diagnostic: "macOS-only host telemetry unavailable on " + runtime.GOOS +
			"; showing hostname/platform/arch only",
	}
	if hostname, err := os.Hostname(); err == nil && hostname != "" {
		info.Hostname = hostname
	} else {
		info.Status = StatusUnavailable
		info.Diagnostic = "hostname unavailable and macOS-only host telemetry unavailable on " + runtime.GOOS
	}
	return info
}

func (m *Monitor) collectCPU(ctx context.Context) CPUStats {
	return CPUStats{
		// UsageAvailable stays false: no CPU usage source exists on this
		// platform, so the zero UsagePercent is not an idle reading.
		UsageAvailable: false,
		PerCoreStatus:  StatusUnavailable,
		SplitStatus:    StatusUnavailable,
		TempStatus:     StatusUnavailable,
		Status:         StatusUnavailable,
		Diagnostic:     "CPU telemetry is macOS-only in DDUP v2 (requires macOS sysctl/ps)",
	}
}

func (m *Monitor) collectGPU(ctx context.Context) GPUStats {
	return GPUStats{
		Status:     StatusUnavailable,
		Diagnostic: "GPU telemetry requires macOS IOAccelerator ioreg",
	}
}

func (m *Monitor) collectMemory(ctx context.Context) MemoryStats {
	return MemoryStats{
		PressureLevel: PressureUnknown,
		Status:        StatusUnavailable,
		Diagnostic:    "memory telemetry requires macOS vm_stat and memory pressure sysctl",
	}
}

func (m *Monitor) collectNetwork(ctx context.Context) NetworkStats {
	return NetworkStats{
		InterfaceType: InterfaceUnknown,
		Status:        StatusUnavailable,
		Diagnostic:    "network throughput telemetry requires macOS netstat",
	}
}

func (m *Monitor) collectThermal(ctx context.Context) ThermalStats {
	return ThermalStats{
		ThermalLevel: ThermalLevelUnknown,
		Status:       StatusUnavailable,
		Diagnostic:   "thermal telemetry requires macOS pmset and ioreg",
	}
}

func (m *Monitor) collectTopProcesses(ctx context.Context) ProcessStats {
	return ProcessStats{
		Limit:      m.topN,
		Status:     StatusUnavailable,
		Diagnostic: "top process telemetry requires macOS ps",
	}
}

func (m *Monitor) collectMedia(ctx context.Context) MediaStatus {
	return MediaStatus{
		Status:     StatusUnavailable,
		Diagnostic: "camera/microphone in-use telemetry requires macOS ioreg (TCC/root gated)",
	}
}

func defaultBluetoothProbe(m *Monitor) BluetoothProbe {

	return func(ctx context.Context) BluetoothStats {
		return BluetoothStats{
			Status:     StatusUnavailable,
			Diagnostic: "Bluetooth battery telemetry requires macOS system_profiler SPBluetoothDataType",
		}
	}
}
