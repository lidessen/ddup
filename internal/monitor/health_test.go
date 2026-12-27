package monitor

import (
	"reflect"
	"strings"
	"testing"
)

func floatPtr(v float64) *float64 { return &v }
func uintPtr(v uint64) *uint64    { return &v }

func healthySnapshot() Snapshot {
	return Snapshot{
		Host: HostInfo{LogicalCPUs: 8},
		CPU: CPUStats{
			UsagePercent:   10,
			UsageAvailable: true,
			LoadAvg:        [3]float64{0.5, 0.5, 0.5},
			Status:         StatusAvailable,
		},
		Memory: MemoryStats{
			UsedPercent:   40,
			PressureLevel: PressureNormal,
			Status:        StatusAvailable,
		},
		Disk: DiskStats{
			TotalBytes:  1000,
			UsedPercent: 50,
			Status:      StatusAvailable,
		},
		Thermal: ThermalStats{
			ThermalLevel: ThermalLevelNormal,
			Status:       StatusAvailable,
		},
		GPU: GPUStats{
			UtilizationPercent: floatPtr(20),
			Status:             StatusAvailable,
		},
	}
}

func TestComputeHealthScoreHealthy(t *testing.T) {
	score := ComputeHealthScore(healthySnapshot())
	if score.Score != 100 || score.Tier != TierExcellent {
		t.Errorf("healthy score = (%d, %q), want (100, Excellent)", score.Score, score.Tier)
	}
	if score.Breakdown != (HealthBreakdown{}) {
		t.Errorf("healthy breakdown = %+v, want zero", score.Breakdown)
	}
	if len(score.Reasons) != 0 {
		t.Errorf("healthy reasons = %v, want none", score.Reasons)
	}
}

func TestComputeHealthScoreTiersAndReasons(t *testing.T) {
	t.Run("good", func(t *testing.T) {
		snap := healthySnapshot()
		snap.CPU.UsagePercent = 80 // -12
		snap.Disk.UsedPercent = 91 // -10
		score := ComputeHealthScore(snap)
		if score.Score != 78 || score.Tier != TierGood {
			t.Errorf("score = (%d, %q), want (78, Good)", score.Score, score.Tier)
		}
		wantBreakdown := HealthBreakdown{CPU: 12, Disk: 10, Total: 22}
		if score.Breakdown != wantBreakdown {
			t.Errorf("breakdown = %+v, want %+v", score.Breakdown, wantBreakdown)
		}
		wantReasons := []string{"CPU usage 80% is high", "Disk usage 91% is high"}
		if !reflect.DeepEqual(score.Reasons, wantReasons) {
			t.Errorf("reasons = %v, want %v", score.Reasons, wantReasons)
		}
	})

	t.Run("fair", func(t *testing.T) {
		snap := healthySnapshot()
		snap.CPU.UsagePercent = 92                  // -20
		snap.Memory.PressureLevel = PressureWarning // -15
		snap.Disk.UsedPercent = 85                  // -4
		score := ComputeHealthScore(snap)
		if score.Score != 61 || score.Tier != TierFair {
			t.Errorf("score = (%d, %q), want (61, Fair)", score.Score, score.Tier)
		}
		wantBreakdown := HealthBreakdown{CPU: 20, Memory: 15, Disk: 4, Total: 39}
		if score.Breakdown != wantBreakdown {
			t.Errorf("breakdown = %+v, want %+v", score.Breakdown, wantBreakdown)
		}
		if len(score.Reasons) != 3 {
			t.Errorf("reasons = %v, want 3", score.Reasons)
		}
		if !strings.Contains(score.Reasons[0], "CPU usage 92% is critical") ||
			!strings.Contains(score.Reasons[1], "Memory pressure is Warning") ||
			!strings.Contains(score.Reasons[2], "Disk usage 85% is elevated") {
			t.Errorf("reasons = %v", score.Reasons)
		}
	})

	t.Run("pressure with load", func(t *testing.T) {
		snap := healthySnapshot()
		snap.CPU.UsagePercent = 95                   // -20
		snap.CPU.LoadAvg[0] = 8                      // 8/8 = 1.0 -> no load deduction
		snap.Memory.PressureLevel = PressureCritical // -30
		score := ComputeHealthScore(snap)
		// 100 - 20 - 30 = 50 -> Fair boundary.
		if score.Score != 50 || score.Tier != TierFair {
			t.Errorf("score = (%d, %q), want (50, Fair)", score.Score, score.Tier)
		}

		snap.CPU.LoadAvg[0] = 13 // 13/8 = 1.625 -> -8
		score = ComputeHealthScore(snap)
		if score.Score != 42 || score.Tier != TierPressure {
			t.Errorf("score with high load = (%d, %q), want (42, Pressure)", score.Score, score.Tier)
		}
		if score.Breakdown.CPU != 28 || score.Breakdown.Memory != 30 {
			t.Errorf("breakdown = %+v", score.Breakdown)
		}
		if len(score.Reasons) != 3 {
			t.Errorf("reasons = %v, want CPU usage, load, memory pressure", score.Reasons)
		}
		if !strings.Contains(score.Reasons[1], "Load average 13.00 is 1.62x logical CPUs") {
			t.Errorf("load reason = %q", score.Reasons[1])
		}
	})
}

func TestComputeHealthScoreBoundaries(t *testing.T) {
	cases := []struct {
		score int
		tier  string
	}{
		{100, TierExcellent},
		{85, TierExcellent},
		{84, TierGood},
		{70, TierGood},
		{69, TierFair},
		{50, TierFair},
		{49, TierPressure},
		{0, TierPressure},
	}
	for _, tc := range cases {
		if got := healthTier(tc.score); got != tc.tier {
			t.Errorf("healthTier(%d) = %q, want %q", tc.score, got, tc.tier)
		}
	}
}

func TestComputeHealthScoreUnavailableMetricsNotPenalized(t *testing.T) {
	snap := Snapshot{
		Host: HostInfo{LogicalCPUs: 4},
		CPU: CPUStats{
			UsagePercent: 99,
			LoadAvg:      [3]float64{100, 100, 100},
			Status:       StatusUnavailable,
		},
		Memory: MemoryStats{
			UsedPercent:   99,
			PressureLevel: PressureCritical,
			Status:        StatusUnavailable,
		},
		Disk: DiskStats{
			UsedPercent: 99,
			Status:      StatusUnavailable,
		},
		Thermal: ThermalStats{
			ThermalLevel:         ThermalLevelCritical,
			CPUSpeedLimitPercent: intPtr(5),
			Status:               StatusUnavailable,
		},
		GPU: GPUStats{
			UtilizationPercent: floatPtr(99),
			Status:             StatusUnavailable,
		},
	}
	score := ComputeHealthScore(snap)
	if score.Score != 100 || score.Tier != TierExcellent {
		t.Errorf("unavailable score = (%d, %q), want (100, Excellent)", score.Score, score.Tier)
	}
	if score.Breakdown != (HealthBreakdown{}) {
		t.Errorf("unavailable breakdown = %+v, want zero", score.Breakdown)
	}
	if len(score.Reasons) != 0 {
		t.Errorf("unavailable reasons = %v, want none", score.Reasons)
	}
	if !reflect.DeepEqual(score.DegradedInputs, []string{DegradedInputCPUUsage}) {
		t.Errorf("unavailable degraded inputs = %v, want [%s]", score.DegradedInputs, DegradedInputCPUUsage)
	}

	// A partially available snapshot scores only available components.
	snap = unhealthyPartialSnapshot()
	partial := ComputeHealthScore(snap)
	if partial.Breakdown.Disk != 0 || partial.Breakdown.CPU != 5 {
		t.Errorf("partial breakdown = %+v, want CPU 5 only", partial.Breakdown)
	}
	if partial.Score != 95 || partial.Tier != TierExcellent {
		t.Errorf("partial score = (%d, %q)", partial.Score, partial.Tier)
	}
}

func unhealthyPartialSnapshot() Snapshot {
	return Snapshot{
		Host: HostInfo{LogicalCPUs: 8},
		CPU:  CPUStats{UsagePercent: 55, UsageAvailable: true, Status: StatusAvailable}, // -5
		Memory: MemoryStats{
			UsedPercent: 99,
			Status:      StatusUnavailable,
		},
		Disk: DiskStats{UsedPercent: 99, Status: StatusUnavailable},
		Thermal: ThermalStats{
			ThermalLevel: ThermalLevelCritical,
			Status:       StatusUnavailable,
		},
		GPU: GPUStats{Status: StatusUnavailable},
	}
}

func TestComputeHealthScoreCPUUsageAvailability(t *testing.T) {
	// A measured idle CPU costs nothing and reports nothing degraded.
	measured := healthySnapshot()
	measured.CPU.UsagePercent = 0
	score := ComputeHealthScore(measured)
	if score.Breakdown.CPU != 0 || len(score.DegradedInputs) != 0 || len(score.Reasons) != 0 {
		t.Errorf("measured 0%% CPU = %+v, want no deduction and no degraded inputs", score)
	}

	busy := healthySnapshot()
	busy.CPU.UsagePercent = 95 // -20
	score = ComputeHealthScore(busy)
	if score.Breakdown.CPU != 20 || len(score.DegradedInputs) != 0 {
		t.Errorf("measured 95%% CPU = %+v, want a 20-point deduction", score)
	}

	// ps blocked but load average real: the zero usage value must not be read
	// as idle, the usage input is reported degraded, and only the measured
	// load average is scored.
	unmeasured := healthySnapshot()
	unmeasured.CPU.UsagePercent = 0
	unmeasured.CPU.UsageAvailable = false
	unmeasured.CPU.Status = StatusDegraded
	unmeasured.CPU.Diagnostic = "CPU usage unavailable: ps failed"
	unmeasured.CPU.LoadAvg = [3]float64{13, 13, 13} // 13/8 > 1.5 -> -8
	score = ComputeHealthScore(unmeasured)
	if score.Breakdown.CPU != 8 {
		t.Errorf("unmeasured CPU breakdown = %+v, want only the load deduction", score.Breakdown)
	}
	if !reflect.DeepEqual(score.DegradedInputs, []string{DegradedInputCPUUsage}) {
		t.Errorf("unmeasured degraded inputs = %v, want [%s]", score.DegradedInputs, DegradedInputCPUUsage)
	}
	if len(score.Reasons) != 1 || !strings.Contains(score.Reasons[0], "Load average") {
		t.Errorf("unmeasured reasons = %v, want only the load reason", score.Reasons)
	}

	// The gate is availability, not the value: a stale-looking critical
	// percentage is not scored either.
	unmeasured.CPU.UsagePercent = 99
	score = ComputeHealthScore(unmeasured)
	if score.Breakdown.CPU != 8 || !reflect.DeepEqual(score.DegradedInputs, []string{DegradedInputCPUUsage}) {
		t.Errorf("unmeasured 99%% CPU = %+v, want no usage deduction", score)
	}

	// Fully unavailable CPU (unsupported platform): no deduction, still
	// reported so callers can tell it apart from a healthy measurement.
	off := healthySnapshot()
	off.CPU = CPUStats{
		UsagePercent:   99,
		UsageAvailable: false,
		LoadAvg:        [3]float64{100, 100, 100},
		Status:         StatusUnavailable,
		Diagnostic:     "CPU telemetry is macOS-only",
	}
	score = ComputeHealthScore(off)
	if score.Breakdown.CPU != 0 || !reflect.DeepEqual(score.DegradedInputs, []string{DegradedInputCPUUsage}) {
		t.Errorf("unavailable CPU = %+v, want no deduction and a degraded input", score)
	}
}

func TestComputeHealthScoreMemoryAndThermalDeduplication(t *testing.T) {
	// Memory pressure vs usage: the larger deduction is applied once.
	snap := healthySnapshot()
	snap.Memory.PressureLevel = PressureWarning // 15
	snap.Memory.UsedPercent = 95                // 20
	score := ComputeHealthScore(snap)
	if score.Breakdown.Memory != 20 {
		t.Errorf("memory breakdown = %d, want 20", score.Breakdown.Memory)
	}
	if len(score.Reasons) != 1 || !strings.Contains(score.Reasons[0], "Memory usage 95% is critical") {
		t.Errorf("memory reasons = %v", score.Reasons)
	}

	// Thermal level vs speed limit: the larger deduction wins.
	snap = healthySnapshot()
	snap.Thermal.ThermalLevel = ThermalLevelFair   // 8
	snap.Thermal.CPUSpeedLimitPercent = intPtr(40) // 25
	score = ComputeHealthScore(snap)
	if score.Breakdown.Thermal != 25 {
		t.Errorf("thermal breakdown = %d, want 25", score.Breakdown.Thermal)
	}
	if len(score.Reasons) != 1 || !strings.Contains(score.Reasons[0], "CPU speed limited to 40%") {
		t.Errorf("thermal reasons = %v", score.Reasons)
	}

	snap = healthySnapshot()
	snap.Thermal.ThermalLevel = ThermalLevelSerious // 15
	snap.Thermal.CPUSpeedLimitPercent = intPtr(85)  // 8
	score = ComputeHealthScore(snap)
	if score.Breakdown.Thermal != 15 || !strings.Contains(score.Reasons[0], "Thermal level is Serious") {
		t.Errorf("thermal = %+v reasons=%v", score.Breakdown, score.Reasons)
	}
}

func TestComputeHealthScoreClampAndDeterminism(t *testing.T) {
	snap := healthySnapshot()
	snap.CPU.UsagePercent = 95                       // -20
	snap.CPU.LoadAvg[0] = 100                        // 12.5x -> -8
	snap.Memory.PressureLevel = PressureCritical     // -30
	snap.Disk.UsedPercent = 96                       // -15
	snap.Thermal.ThermalLevel = ThermalLevelCritical // -25
	snap.GPU.UtilizationPercent = floatPtr(97)       // -10

	first := ComputeHealthScore(snap)
	second := ComputeHealthScore(snap)
	if !reflect.DeepEqual(first, second) {
		t.Errorf("non-deterministic score:\nfirst=%+v\nsecond=%+v", first, second)
	}
	if first.Score != 0 || first.Tier != TierPressure {
		t.Errorf("clamped score = (%d, %q), want (0, Pressure)", first.Score, first.Tier)
	}
	wantTotal := first.Breakdown.CPU + first.Breakdown.Memory + first.Breakdown.Disk + first.Breakdown.Thermal + first.Breakdown.GPU
	if first.Breakdown.Total != wantTotal {
		t.Errorf("Breakdown.Total = %d, want sum %d", first.Breakdown.Total, wantTotal)
	}
	if first.Breakdown.CPU != 28 || first.Breakdown.Memory != 30 || first.Breakdown.Disk != 15 ||
		first.Breakdown.Thermal != 25 || first.Breakdown.GPU != 10 {
		t.Errorf("breakdown = %+v", first.Breakdown)
	}
	if len(first.Reasons) != 6 {
		t.Errorf("reasons = %v, want 6 deductions", first.Reasons)
	}
}
