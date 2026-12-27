package monitor

import "fmt"

// ComputeHealthScore derives a deterministic 0-100 health score from a
// Snapshot. Each component's deduction is recorded in Breakdown and explained
// in Reasons. Components whose Status is unavailable are skipped entirely and
// contribute no deduction, so missing permissions or unsupported platforms do
// not falsely penalize the score.
//
// CPU usage is scored only when CPUStats.UsageAvailable is true; an unmeasured
// usage percentage is never read as an idle one. When it is unavailable the
// input is listed in DegradedInputs (DegradedInputCPUUsage) so callers can
// distinguish "no CPU deduction" from "CPU usage was not measured". The load
// average is scored independently because it comes from a different source.
//
// Deduction table:
//
//	CPU     usage >=90% -> 20, >=75% -> 12, >=50% -> 5
//	        load1/logicalCPUs >1.5 -> 8, >1.0 -> 4
//	Memory  PressureLevel Critical -> 30, Warning -> 15;
//	        else UsedPercent >=90 -> 20, >=80 -> 10
//	Disk    UsedPercent >=95 -> 15, >=90 -> 10, >=80 -> 4
//	Thermal ThermalLevel Critical -> 25, Serious -> 15, Fair -> 8;
//	        CPU speed limit <50% -> 25, <80% -> 15, <90% -> 8
//	GPU     UtilizationPercent >=95 -> 10, >=85 -> 5
//
// Tier thresholds: >=85 Excellent, >=70 Good, >=50 Fair, else Pressure.
func ComputeHealthScore(snap Snapshot) HealthScore {
	var breakdown HealthBreakdown
	reasons := make([]string, 0, 4)
	var degradedInputs []string

	// CPU: usage and load average are additive but bounded by the thresholds.
	if !snap.CPU.UsageAvailable {
		degradedInputs = append(degradedInputs, DegradedInputCPUUsage)
	}
	if snap.CPU.Status != StatusUnavailable {
		usageDeduct := 0
		if snap.CPU.UsageAvailable {
			switch {
			case snap.CPU.UsagePercent >= 90:
				usageDeduct = 20
			case snap.CPU.UsagePercent >= 75:
				usageDeduct = 12
			case snap.CPU.UsagePercent >= 50:
				usageDeduct = 5
			}
		}
		loadDeduct := 0
		loadReason := ""
		if logical := snap.Host.LogicalCPUs; logical > 0 && snap.CPU.LoadAvg[0] > 0 {
			perCPU := snap.CPU.LoadAvg[0] / float64(logical)
			switch {
			case perCPU > 1.5:
				loadDeduct = 8
				loadReason = fmt.Sprintf("Load average %.2f is %.2fx logical CPUs", snap.CPU.LoadAvg[0], perCPU)
			case perCPU > 1.0:
				loadDeduct = 4
				loadReason = fmt.Sprintf("Load average %.2f is %.2fx logical CPUs", snap.CPU.LoadAvg[0], perCPU)
			}
		}
		breakdown.CPU = usageDeduct + loadDeduct
		switch {
		case usageDeduct >= 20:
			reasons = append(reasons, fmt.Sprintf("CPU usage %.0f%% is critical", snap.CPU.UsagePercent))
		case usageDeduct >= 12:
			reasons = append(reasons, fmt.Sprintf("CPU usage %.0f%% is high", snap.CPU.UsagePercent))
		case usageDeduct >= 5:
			reasons = append(reasons, fmt.Sprintf("CPU usage %.0f%% is elevated", snap.CPU.UsagePercent))
		}
		if loadDeduct > 0 {
			reasons = append(reasons, loadReason)
		}
	}

	// Memory: pressure and usage describe the same pressure condition, so the
	// larger deduction wins instead of double counting.
	if snap.Memory.Status != StatusUnavailable {
		pressureDeduct := 0
		switch snap.Memory.PressureLevel {
		case PressureCritical:
			pressureDeduct = 30
		case PressureWarning:
			pressureDeduct = 15
		}
		usageDeduct := 0
		switch {
		case snap.Memory.UsedPercent >= 90:
			usageDeduct = 20
		case snap.Memory.UsedPercent >= 80:
			usageDeduct = 10
		}
		if pressureDeduct >= usageDeduct {
			breakdown.Memory = pressureDeduct
			if pressureDeduct > 0 {
				reasons = append(reasons, fmt.Sprintf("Memory pressure is %s", snap.Memory.PressureLevel))
			}
		} else {
			breakdown.Memory = usageDeduct
			switch usageDeduct {
			case 20:
				reasons = append(reasons, fmt.Sprintf("Memory usage %.0f%% is critical", snap.Memory.UsedPercent))
			case 10:
				reasons = append(reasons, fmt.Sprintf("Memory usage %.0f%% is high", snap.Memory.UsedPercent))
			}
		}
	}

	// Disk usage.
	if snap.Disk.Status != StatusUnavailable {
		switch {
		case snap.Disk.UsedPercent >= 95:
			breakdown.Disk = 15
			reasons = append(reasons, fmt.Sprintf("Disk usage %.0f%% is critical", snap.Disk.UsedPercent))
		case snap.Disk.UsedPercent >= 90:
			breakdown.Disk = 10
			reasons = append(reasons, fmt.Sprintf("Disk usage %.0f%% is high", snap.Disk.UsedPercent))
		case snap.Disk.UsedPercent >= 80:
			breakdown.Disk = 4
			reasons = append(reasons, fmt.Sprintf("Disk usage %.0f%% is elevated", snap.Disk.UsedPercent))
		}
	}

	// Thermal: warning level and CPU speed limit describe related throttling;
	// keep the larger deduction and its reason.
	if snap.Thermal.Status != StatusUnavailable {
		levelDeduct := 0
		levelReason := ""
		switch snap.Thermal.ThermalLevel {
		case ThermalLevelCritical:
			levelDeduct = 25
			levelReason = "Thermal level is Critical"
		case ThermalLevelSerious:
			levelDeduct = 15
			levelReason = "Thermal level is Serious"
		case ThermalLevelFair:
			levelDeduct = 8
			levelReason = "Thermal level is Fair"
		}
		speedDeduct := 0
		speedReason := ""
		if snap.Thermal.CPUSpeedLimitPercent != nil {
			limit := *snap.Thermal.CPUSpeedLimitPercent
			switch {
			case limit < 50:
				speedDeduct = 25
				speedReason = fmt.Sprintf("CPU speed limited to %d%%", limit)
			case limit < 80:
				speedDeduct = 15
				speedReason = fmt.Sprintf("CPU speed limited to %d%%", limit)
			case limit < 90:
				speedDeduct = 8
				speedReason = fmt.Sprintf("CPU speed limited to %d%%", limit)
			}
		}
		if levelDeduct >= speedDeduct {
			breakdown.Thermal = levelDeduct
			if levelDeduct > 0 {
				reasons = append(reasons, levelReason)
			}
		} else {
			breakdown.Thermal = speedDeduct
			reasons = append(reasons, speedReason)
		}
	}

	// GPU utilization when reported.
	if snap.GPU.Status != StatusUnavailable && snap.GPU.UtilizationPercent != nil {
		util := *snap.GPU.UtilizationPercent
		switch {
		case util >= 95:
			breakdown.GPU = 10
			reasons = append(reasons, fmt.Sprintf("GPU utilization %.0f%% is critical", util))
		case util >= 85:
			breakdown.GPU = 5
			reasons = append(reasons, fmt.Sprintf("GPU utilization %.0f%% is high", util))
		}
	}

	breakdown.Total = breakdown.CPU + breakdown.Memory + breakdown.Disk + breakdown.Thermal + breakdown.GPU
	score := 100 - breakdown.Total
	if score < 0 {
		score = 0
	}
	if score > 100 {
		score = 100
	}
	return HealthScore{
		Score:          score,
		Tier:           healthTier(score),
		Reasons:        reasons,
		DegradedInputs: degradedInputs,
		Breakdown:      breakdown,
	}
}

func healthTier(score int) string {
	switch {
	case score >= 85:
		return TierExcellent
	case score >= 70:
		return TierGood
	case score >= 50:
		return TierFair
	default:
		return TierPressure
	}
}
