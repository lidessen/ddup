//go:build darwin

package monitor

import (
	"context"
	"fmt"
	"os"
	"runtime"
	"strings"
	"time"
)

// Absolute binary paths avoid PATH differences between terminals, launchd,
// and GUI applications (system paths such as /usr/sbin are often absent from
// GUI environments).
//
// cmdPS is invoked as `ps -axo pid=,pcpu=,rss=,time=,comm=`: the extra time=
// column lets one fast ps snapshot feed both TopProcesses and the cumulative
// CPU-time counters used for total CPU deltas across samples.
const (
	cmdSysctl         = "/usr/sbin/sysctl"
	cmdVMStat         = "/usr/bin/vm_stat"
	cmdNetstat        = "/usr/sbin/netstat"
	cmdNetworksetup   = "/usr/sbin/networksetup"
	cmdPS             = "/bin/ps"
	cmdIOReg          = "/usr/sbin/ioreg"
	cmdPMSet          = "/usr/bin/pmset"
	cmdSystemProfiler = "/usr/sbin/system_profiler"
)

func (m *Monitor) run(ctx context.Context, name string, args ...string) ([]byte, error) {
	if m.runner == nil {
		return nil, fmt.Errorf("monitor: command runner not configured")
	}
	return m.runner.Run(ctx, name, args...)
}

func (m *Monitor) sysctl(ctx context.Context, key string) (string, error) {
	out, err := m.run(ctx, cmdSysctl, "-n", key)
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(out)), nil
}

// ---- Host ----

func (m *Monitor) collectHost(ctx context.Context) HostInfo {
	m.mu.Lock()
	cached := m.hostCache
	m.mu.Unlock()
	if cached == nil {
		entry := m.probeHostStatic(ctx)
		m.mu.Lock()
		// A cancelled probe may have collected partial data; do not poison the
		// process-lifetime static cache with it.
		if m.hostCache == nil && ctx.Err() == nil {
			m.hostCache = entry
		}
		if m.hostCache != nil {
			cached = m.hostCache
		} else {
			cached = entry
		}
		m.mu.Unlock()
	}
	h := cached.info
	if cached.hasBoot {
		uptime := m.now().Sub(cached.bootTime)
		if uptime < 0 {
			uptime = 0
		}
		h.Uptime = uptime
	}
	return h
}

func (m *Monitor) probeHostStatic(ctx context.Context) *hostCacheEntry {
	entry := &hostCacheEntry{}
	info := &entry.info
	info.Platform = runtime.GOOS
	info.Arch = runtime.GOARCH
	var issues []string

	if v, err := m.sysctl(ctx, "kern.hostname"); err == nil && v != "" {
		info.Hostname = v
	} else if h, herr := os.Hostname(); herr == nil && h != "" {
		info.Hostname = h
	} else {
		issues = append(issues, "hostname unavailable")
	}

	if v, err := m.sysctl(ctx, "machdep.cpu.brand_string"); err == nil && v != "" {
		info.ChipModel = v
	} else if v, err := m.sysctl(ctx, "hw.model"); err == nil && v != "" {
		info.ChipModel = v
	} else {
		issues = append(issues, "chip model unavailable")
	}

	if v, err := m.sysctl(ctx, "kern.osproductversion"); err == nil && v != "" {
		info.OSVersion = v
	} else {
		issues = append(issues, "OS version unavailable")
	}
	if v, err := m.sysctl(ctx, "kern.osversion"); err == nil && v != "" {
		info.OSBuild = v
	} else {
		issues = append(issues, "OS build unavailable")
	}

	if v, err := m.sysctl(ctx, "hw.memsize"); err == nil {
		if n, ok := parseUintString(v); ok && n > 0 {
			info.TotalMemoryBytes = n
		} else {
			issues = append(issues, "total memory unavailable")
		}
	} else {
		issues = append(issues, "total memory unavailable")
	}

	logical := 0
	if v, err := m.sysctl(ctx, "hw.logicalcpu"); err == nil {
		if n, ok := parseIntString(v); ok && n > 0 {
			logical = n
		}
	}
	if logical == 0 {
		if v, err := m.sysctl(ctx, "hw.ncpu"); err == nil {
			if n, ok := parseIntString(v); ok && n > 0 {
				logical = n
			}
		}
	}
	if logical == 0 {
		logical = runtime.NumCPU()
	}
	info.LogicalCPUs = logical

	if v, err := m.sysctl(ctx, "hw.physicalcpu"); err == nil {
		if n, ok := parseIntString(v); ok && n > 0 {
			info.PhysicalCPUs = n
		}
	}
	if info.PhysicalCPUs == 0 {
		info.PhysicalCPUs = logical
	}

	if perf, eff, ok := m.probePerfLevels(ctx); ok {
		info.PerformanceCPUs = perf
		info.EfficiencyCPUs = eff
	} else {
		issues = append(issues, "hybrid core breakdown unavailable")
	}

	if v, err := m.sysctl(ctx, "kern.boottime"); err == nil {
		if boot, ok := parseBootTime(v); ok {
			entry.bootTime = boot
			entry.hasBoot = true
		} else {
			issues = append(issues, "boot time unparsable")
		}
	} else {
		issues = append(issues, "boot time unavailable")
	}

	essential := 0
	if info.Hostname != "" {
		essential++
	}
	if info.ChipModel != "" {
		essential++
	}
	if info.OSVersion != "" {
		essential++
	}
	if info.TotalMemoryBytes > 0 {
		essential++
	}
	if info.LogicalCPUs > 0 {
		essential++
	}
	switch {
	case essential == 0:
		info.Status = StatusUnavailable
	case len(issues) > 0:
		info.Status = StatusDegraded
	default:
		info.Status = StatusAvailable
	}
	info.Diagnostic = strings.Join(issues, "; ")
	if info.Status == StatusUnavailable && info.Diagnostic == "" {
		info.Diagnostic = "host telemetry unavailable"
	}
	return entry
}

func (m *Monitor) probePerfLevels(ctx context.Context) (performance, efficiency int, ok bool) {
	if raw, err := m.sysctl(ctx, "hw.nperflevels"); err == nil {
		if n, ok := parseIntString(raw); ok && n > 0 {
			total := 0
			for i := 0; i < n; i++ {
				count := 0
				if cRaw, err := m.sysctl(ctx, fmt.Sprintf("hw.perflevel%d.physicalcpu", i)); err == nil {
					if c, ok := parseIntString(cRaw); ok && c > 0 {
						count = c
					}
				}
				if count == 0 {
					continue
				}
				name := ""
				if nRaw, err := m.sysctl(ctx, fmt.Sprintf("hw.perflevel%d.name", i)); err == nil {
					name = strings.ToLower(nRaw)
				}
				if strings.Contains(name, "eff") {
					efficiency += count
				} else {
					performance += count
				}
				total += count
			}
			if total > 0 {
				return performance, efficiency, true
			}
		}
	}
	if p0, err := m.sysctlInt(ctx, "hw.perflevel0.physicalcpu"); err == nil && p0 > 0 {
		performance = p0
		ok = true
	}
	if p1, err := m.sysctlInt(ctx, "hw.perflevel1.physicalcpu"); err == nil && p1 > 0 {
		efficiency = p1
		ok = true
	}
	return performance, efficiency, ok
}

func (m *Monitor) sysctlInt(ctx context.Context, key string) (int, error) {
	raw, err := m.sysctl(ctx, key)
	if err != nil {
		return 0, err
	}
	n, ok := parseIntString(raw)
	if !ok {
		return 0, fmt.Errorf("monitor: sysctl %s returned non-integer %q", key, raw)
	}
	return n, nil
}

// ---- CPU ----

func (m *Monitor) collectCPU(ctx context.Context) CPUStats {
	stats := CPUStats{
		PerCoreStatus: StatusUnavailable,
		SplitStatus:   StatusUnavailable,
		TempStatus:    StatusUnavailable,
	}
	var diags []string
	haveLoad := false
	if raw, err := m.sysctl(ctx, "vm.loadavg"); err != nil {
		diags = append(diags, "load average unavailable: "+err.Error())
	} else if load, ok := parseLoadAvg(raw); ok {
		stats.LoadAvg = load
		haveLoad = true
	} else {
		diags = append(diags, "load average unparsable")
	}

	diags = append(diags,
		"per-core CPU usage unavailable (requires Mach host_processor_info / privileged telemetry)",
		"user/system CPU split unavailable (ps reports total CPU time only)",
		"CPU temperature unavailable (SMC sensors require root)",
	)

	out, err := m.run(ctx, cmdPS, "-axo", "pid=,pcpu=,rss=,time=,comm=")
	if err != nil {
		diags = append(diags, "CPU usage unavailable: ps failed: "+err.Error())
		if haveLoad {
			stats.Status = StatusDegraded
		} else {
			stats.Status = StatusUnavailable
		}
		stats.Diagnostic = strings.Join(diags, "; ")
		return stats
	}
	procs, err := parsePS(out)
	if err != nil {
		diags = append(diags, "CPU usage unavailable: "+err.Error())
		if haveLoad {
			stats.Status = StatusDegraded
		} else {
			stats.Status = StatusUnavailable
		}
		stats.Diagnostic = strings.Join(diags, "; ")
		return stats
	}

	logical := m.collectHost(ctx).LogicalCPUs
	if logical <= 0 {
		logical = runtime.NumCPU()
	}
	now := m.now()
	m.mu.Lock()
	haveDelta := !m.cpuPrevAt.IsZero() && len(m.cpuPrev) > 0
	usage := 0.0
	resets := 0
	if haveDelta {
		elapsed := now.Sub(m.cpuPrevAt)
		if elapsed > 0 {
			usage, haveDelta, resets = computeCPUDelta(m.cpuPrev, procs, elapsed, logical)
		} else {
			haveDelta = false
		}
	}
	nextPrev := make(map[int]time.Duration, len(procs))
	for _, p := range procs {
		nextPrev[p.PID] = p.CPUTime
	}
	m.cpuPrev = nextPrev
	m.cpuPrevAt = now
	m.mu.Unlock()

	if !haveDelta {
		usage = estimateCPUFromPercpu(procs, logical)
		diags = append(diags, "CPU usage estimated from ps %cpu on first sample; subsequent samples use per-process CPU-time deltas")
	} else {
		diags = append(diags, "CPU usage derived from per-process CPU-time deltas via ps")
		if resets > 0 {
			diags = append(diags, fmt.Sprintf("CPU time went backwards for %d process(es); clamped to zero", resets))
		}
	}

	stats.UsagePercent = clampPercent(usage)
	stats.IdlePercent = clampPercent(100 - stats.UsagePercent)
	stats.Status = StatusDegraded
	stats.Diagnostic = strings.Join(diags, "; ")
	return stats
}

// ---- Memory ----

func (m *Monitor) collectMemory(ctx context.Context) MemoryStats {
	stats := MemoryStats{PressureLevel: PressureUnknown, Status: StatusUnavailable}
	var diags []string

	pressureKnown := false
	if raw, err := m.sysctl(ctx, "kern.memorystatus_vm_pressure_level"); err != nil {
		diags = append(diags, "memory pressure level unavailable: "+err.Error())
	} else if level, ok := parsePressureLevel(raw); ok {
		stats.PressureLevel = level
		pressureKnown = true
	} else {
		diags = append(diags, "memory pressure level unrecognized: "+raw)
	}

	total := m.collectHost(ctx).TotalMemoryBytes
	if total == 0 {
		if raw, err := m.sysctl(ctx, "hw.memsize"); err == nil {
			if n, ok := parseUintString(raw); ok {
				total = n
			}
		}
	}

	out, err := m.run(ctx, cmdVMStat)
	if err != nil {
		diags = append(diags, "vm_stat unavailable: "+err.Error())
		stats.Diagnostic = strings.Join(diags, "; ")
		return stats
	}
	vm, err := parseVMStat(out)
	if err != nil {
		diags = append(diags, err.Error())
		stats.Diagnostic = strings.Join(diags, "; ")
		return stats
	}
	if total == 0 {
		diags = append(diags, "total memory unavailable")
		stats.Diagnostic = strings.Join(diags, "; ")
		return stats
	}

	if !vm.HasAnonymous {
		diags = append(diags, "vm_stat missing anonymous pages")
	}
	if !vm.HasWired {
		diags = append(diags, "vm_stat missing wired pages")
	}
	if !vm.HasCompressorOccupied {
		diags = append(diags, "vm_stat missing compressor pages")
	}
	if !vm.HasFileBacked {
		diags = append(diags, "vm_stat missing file-backed pages")
	}
	if !vm.HasPurgeable {
		diags = append(diags, "vm_stat missing purgeable pages")
	}

	page := vm.PageSize
	app := saturatingSub(vm.Anonymous, vm.Purgeable) * page
	wired := vm.Wired * page
	compressed := vm.CompressorOccupied * page
	cached := (vm.FileBacked + vm.Purgeable) * page
	used := app + wired + compressed
	if used > total {
		used = total
	}
	available := total - used

	stats.TotalBytes = total
	stats.UsedBytes = used
	stats.AvailableBytes = available
	stats.AppBytes = app
	stats.WiredBytes = wired
	stats.CompressedBytes = compressed
	stats.CachedBytes = cached
	stats.UsedPercent = percentOf(used, total)
	if pressureKnown && len(diags) == 0 {
		stats.Status = StatusAvailable
	} else {
		stats.Status = StatusDegraded
	}
	stats.Diagnostic = strings.Join(diags, "; ")
	return stats
}

// ---- Network ----

func (m *Monitor) collectNetwork(ctx context.Context) NetworkStats {
	stats := NetworkStats{Status: StatusUnavailable}
	out, err := m.run(ctx, cmdNetstat, "-ibn")
	if err != nil {
		stats.Diagnostic = "netstat -ibn unavailable: " + err.Error()
		return stats
	}
	counters, err := parseNetstatIB(out)
	if err != nil {
		stats.Diagnostic = err.Error()
		return stats
	}

	var routes []defaultRoute
	var diags []string
	if routeOut, routeErr := m.run(ctx, cmdNetstat, "-rn", "-f", "inet"); routeErr != nil {
		diags = append(diags, "default route lookup unavailable: "+routeErr.Error())
	} else {
		routes = parseNetstatRoutes(routeOut)
		if len(routes) == 0 {
			diags = append(diags, "no default route reported")
		}
	}
	active, viaRoute := selectActiveInterface(routes, counters)
	if active == "" {
		diags = append(diags, "no active network interface detected")
		stats.Status = StatusDegraded
		stats.Diagnostic = strings.Join(diags, "; ")
		return stats
	}

	c := counters[active]
	stats.ActiveInterface = active
	stats.TotalRxBytes = c.RxBytes
	stats.TotalTxBytes = c.TxBytes
	stats.Connected = viaRoute || c.RxBytes+c.TxBytes > 0

	ports, portDiag := m.hardwarePorts(ctx)
	if portDiag != "" {
		diags = append(diags, portDiag)
	}
	stats.InterfaceType = classifyInterface(active, ports)
	if stats.InterfaceType == InterfaceUnknown {
		diags = append(diags, "interface type unknown for "+active)
	}
	if !viaRoute {
		diags = append(diags, "selected busiest interface because no default route matched")
	}

	now := m.now()
	m.mu.Lock()
	prev := m.netPrev
	rateComputed := false
	rateDiag := ""
	if prev != nil && prev.iface == active {
		elapsed := now.Sub(prev.at)
		if elapsed > 0 {
			rxRate, rxReset := computeByteRate(prev.rx, c.RxBytes, elapsed)
			txRate, txReset := computeByteRate(prev.tx, c.TxBytes, elapsed)
			stats.RxBytesPerSec = rxRate
			stats.TxBytesPerSec = txRate
			rateComputed = true
			if rxReset || txReset {
				rateDiag = "network counter reset detected; rate clamped to zero"
			}
		} else {
			rateDiag = "non-monotonic sample clock; network rate unavailable"
		}
	} else if prev != nil {
		rateDiag = fmt.Sprintf("network interface changed from %s to %s; rate sample primed", prev.iface, active)
	} else {
		rateDiag = "priming network rate sample; throughput available on next sample"
	}
	m.netPrev = &networkPrevSample{iface: active, at: now, rx: c.RxBytes, tx: c.TxBytes}
	m.mu.Unlock()

	if rateDiag != "" {
		diags = append(diags, rateDiag)
	}
	if rateComputed && len(diags) == 0 {
		stats.Status = StatusAvailable
	} else {
		stats.Status = StatusDegraded
	}
	stats.Diagnostic = strings.Join(diags, "; ")
	if stats.Status == StatusDegraded && stats.Diagnostic == "" {
		stats.Diagnostic = "network telemetry degraded"
	}
	return stats
}

func (m *Monitor) hardwarePorts(ctx context.Context) (map[string]string, string) {
	m.mu.Lock()
	if m.ifacePortsLoaded {
		ports, diag := m.ifacePorts, m.ifacePortsDiag
		m.mu.Unlock()
		return ports, diag
	}
	m.mu.Unlock()

	out, err := m.run(ctx, cmdNetworksetup, "-listallhardwareports")
	ports := map[string]string{}
	diag := ""
	if err != nil {
		diag = "hardware port mapping unavailable: " + err.Error()
	} else {
		ports = parseNetworksetupPorts(out)
		if len(ports) == 0 {
			diag = "hardware port mapping returned no devices"
		}
	}

	m.mu.Lock()
	if !m.ifacePortsLoaded && ctx.Err() == nil {
		m.ifacePorts = ports
		m.ifacePortsDiag = diag
		m.ifacePortsLoaded = true
	}
	if m.ifacePortsLoaded {
		ports, diag = m.ifacePorts, m.ifacePortsDiag
	}
	m.mu.Unlock()
	return ports, diag
}

// ---- GPU ----

func (m *Monitor) collectGPU(ctx context.Context) GPUStats {
	stats := GPUStats{Status: StatusUnavailable}
	out, err := m.run(ctx, cmdIOReg, "-r", "-d", "1", "-w", "0", "-c", "IOAccelerator")
	if err != nil {
		stats.Diagnostic = "IOAccelerator query unavailable: " + err.Error()
		return stats
	}
	g, err := parseIORegGPU(out)
	if err != nil {
		stats.Diagnostic = err.Error()
		return stats
	}
	stats.Name = g.Model
	if stats.Name == "" {
		stats.Name = g.Class
	}
	stats.UtilizationPercent = g.UtilizationPercent
	stats.RendererPercent = g.RendererPercent
	stats.TilerPercent = g.TilerPercent
	stats.InUseMemoryBytes = g.InUseMemoryBytes

	var diags []string
	if !g.HasStats || g.UtilizationPercent == nil {
		diags = append(diags, "GPU utilization not reported by IOAccelerator")
	}
	if g.RendererPercent == nil {
		diags = append(diags, "GPU renderer utilization unavailable")
	}
	if g.TilerPercent == nil {
		diags = append(diags, "GPU tiler utilization unavailable")
	}
	if g.InUseMemoryBytes == nil {
		diags = append(diags, "GPU in-use memory unavailable")
	}
	diags = append(diags, "GPU power and temperature unavailable zero-root (SMC/powermetrics require root)")

	if stats.Name == "" && stats.UtilizationPercent == nil && stats.InUseMemoryBytes == nil {
		stats.Status = StatusUnavailable
		stats.Diagnostic = strings.Join(diags, "; ")
		return stats
	}
	stats.Status = StatusDegraded
	stats.Diagnostic = strings.Join(diags, "; ")
	return stats
}

// ---- Thermal ----

func (m *Monitor) collectThermal(ctx context.Context) ThermalStats {
	stats := ThermalStats{ThermalLevel: ThermalLevelUnknown, Status: StatusUnavailable}
	var diags []string
	haveThermalInfo := false

	out, err := m.run(ctx, cmdPMSet, "-g", "therm")
	if err != nil {
		diags = append(diags, "pmset -g therm unavailable: "+err.Error())
	} else {
		therm := parsePMSetTherm(out)
		stats.CPUSpeedLimitPercent = therm.CPUSpeedLimitPercent
		switch {
		case therm.ThermalWarningLevel != nil:
			stats.ThermalLevel = thermalLevelFromWarning(*therm.ThermalWarningLevel)
			haveThermalInfo = true
		case therm.CPUSpeedLimitPercent != nil:
			stats.ThermalLevel = thermalLevelFromSpeedLimit(*therm.CPUSpeedLimitPercent)
			haveThermalInfo = true
		case therm.NoThermalWarningRecorded:
			stats.ThermalLevel = ThermalLevelNormal
			haveThermalInfo = true
		default:
			diags = append(diags, "pmset reported no thermal state")
		}
		if therm.CPUSpeedLimitPercent == nil {
			diags = append(diags, "CPU speed limit not reported by pmset")
		}
	}

	if iout, ierr := m.run(ctx, cmdIOReg, "-r", "-d", "1", "-w", "0", "-c", "AppleSMC"); ierr == nil {
		sensors := parseThermalIOReg(iout)
		stats.TempCelsius = sensors.TempCelsius
		stats.FanRPM = sensors.FanRPM
	} else {
		diags = append(diags, "ioreg AppleSMC unavailable: "+ierr.Error())
	}
	if stats.TempCelsius == nil {
		diags = append(diags, "temperature sensor unavailable zero-root (SMC requires root)")
	}
	if stats.FanRPM == nil {
		diags = append(diags, "fan speed unavailable zero-root (SMC requires root)")
	}

	switch {
	case haveThermalInfo:
		if stats.CPUSpeedLimitPercent != nil && stats.TempCelsius != nil && stats.FanRPM != nil && stats.ThermalLevel != ThermalLevelUnknown {
			stats.Status = StatusAvailable
		} else {
			stats.Status = StatusDegraded
		}
	case stats.TempCelsius != nil || stats.FanRPM != nil:
		stats.Status = StatusDegraded
	default:
		stats.Status = StatusUnavailable
	}
	stats.Diagnostic = strings.Join(diags, "; ")
	if stats.Status == StatusUnavailable && stats.Diagnostic == "" {
		stats.Diagnostic = "thermal telemetry unavailable"
	}
	return stats
}

func thermalLevelFromWarning(level int) string {
	switch {
	case level <= 0:
		return ThermalLevelNormal
	case level == 1:
		return ThermalLevelFair
	case level == 2:
		return ThermalLevelSerious
	default:
		return ThermalLevelCritical
	}
}

func thermalLevelFromSpeedLimit(limit int) string {
	switch {
	case limit >= 90:
		return ThermalLevelNormal
	case limit >= 80:
		return ThermalLevelFair
	case limit >= 60:
		return ThermalLevelSerious
	default:
		return ThermalLevelCritical
	}
}

// ---- Top processes ----

func (m *Monitor) collectTopProcesses(ctx context.Context) ProcessStats {
	stats := ProcessStats{Limit: m.topN, Status: StatusUnavailable}
	out, err := m.run(ctx, cmdPS, "-axo", "pid=,pcpu=,rss=,time=,comm=")
	if err != nil {
		stats.Diagnostic = "ps unavailable: " + err.Error()
		return stats
	}
	procs, err := parsePS(out)
	if err != nil {
		stats.Diagnostic = err.Error()
		return stats
	}
	stats.ByCPU = topProcessesByCPU(procs, m.topN)
	stats.ByMemory = topProcessesByMemory(procs, m.topN)
	if len(stats.ByCPU) == 0 || len(stats.ByMemory) == 0 {
		stats.Status = StatusDegraded
		stats.Diagnostic = "ps returned no process rows"
		return stats
	}
	stats.Status = StatusAvailable
	return stats
}

// ---- Media (camera / microphone) ----

func (m *Monitor) collectMedia(ctx context.Context) MediaStatus {
	stats := MediaStatus{Status: StatusUnavailable}
	var diags []string

	audioOut, audioErr := m.run(ctx, cmdIOReg, "-r", "-d", "1", "-w", "0", "-c", "IOAudioEngine")
	if audioErr != nil {
		diags = append(diags, "audio registry unavailable: "+audioErr.Error())
	} else {
		mic, clients := parseAudioIOReg(audioOut)
		stats.MicInUse = mic
		if len(clients) > 0 {
			stats.MicClients = clients
		}
	}
	cameraOut, cameraErr := m.run(ctx, cmdIOReg, "-r", "-d", "1", "-w", "0", "-c", "AppleCameraInterface")
	if cameraErr != nil {
		diags = append(diags, "camera registry unavailable: "+cameraErr.Error())
	} else {
		camera, clients := parseCameraIOReg(cameraOut)
		stats.CameraInUse = camera
		if len(clients) > 0 {
			stats.CameraClients = clients
		}
	}
	if stats.MicInUse == nil {
		diags = append(diags, "microphone in-use state not exposed zero-root by IOAudioEngine (requires TCC/root)")
	}
	if stats.CameraInUse == nil {
		diags = append(diags, "camera in-use state not exposed zero-root by AppleCameraInterface (requires TCC/root)")
	}
	switch {
	case stats.MicInUse != nil && stats.CameraInUse != nil:
		stats.Status = StatusAvailable
	case stats.MicInUse != nil || stats.CameraInUse != nil:
		stats.Status = StatusDegraded
	default:
		stats.Status = StatusUnavailable
	}
	stats.Diagnostic = strings.Join(diags, "; ")
	if stats.Status == StatusUnavailable && stats.Diagnostic == "" {
		stats.Diagnostic = "camera/microphone in-use state unavailable"
	}
	return stats
}

// ---- Bluetooth probe (run asynchronously behind the TTL cache) ----

func defaultBluetoothProbe(m *Monitor) BluetoothProbe {
	return func(ctx context.Context) BluetoothStats {
		out, err := m.run(ctx, cmdSystemProfiler, "SPBluetoothDataType", "-json")
		if err != nil {
			return BluetoothStats{
				Status:     StatusUnavailable,
				Diagnostic: "Bluetooth probe failed: " + err.Error(),
			}
		}
		res, err := parseBluetoothSystemProfiler(out)
		if err != nil {
			return BluetoothStats{
				Status:     StatusUnavailable,
				Diagnostic: err.Error(),
			}
		}
		if !res.HasController {
			return BluetoothStats{
				Status:     StatusUnavailable,
				Diagnostic: "system_profiler reported no Bluetooth controller",
			}
		}
		stats := BluetoothStats{Devices: res.Devices, Status: StatusAvailable}
		if strings.Contains(strings.ToLower(res.ControllerState), "off") {
			stats.Status = StatusDegraded
			stats.Diagnostic = "Bluetooth controller is off; device battery data may be stale or empty"
		}
		return stats
	}
}
