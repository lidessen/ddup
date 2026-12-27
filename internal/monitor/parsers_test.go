package monitor

import (
	"encoding/json"
	"math"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestParseVMStat(t *testing.T) {
	got, err := parseVMStat([]byte(fixtureVMStat))
	if err != nil {
		t.Fatalf("parseVMStat: %v", err)
	}
	if got.PageSize != 16384 {
		t.Errorf("PageSize = %d, want 16384", got.PageSize)
	}
	checks := []struct {
		name string
		got  uint64
		want uint64
		has  bool
	}{
		{"free", got.Free, 83926, got.HasFree},
		{"active", got.Active, 399974, got.HasActive},
		{"inactive", got.Inactive, 395063, got.HasInactive},
		{"speculative", got.Speculative, 3859, got.HasSpeculative},
		{"wired", got.Wired, 205200, got.HasWired},
		{"purgeable", got.Purgeable, 2858, got.HasPurgeable},
		{"anonymous", got.Anonymous, 464940, got.HasAnonymous},
		{"file-backed", got.FileBacked, 333956, got.HasFileBacked},
		{"compressor", got.CompressorOccupied, 447253, got.HasCompressorOccupied},
	}
	for _, tc := range checks {
		if tc.got != tc.want || !tc.has {
			t.Errorf("%s = (%d, has=%v), want (%d, true)", tc.name, tc.got, tc.has, tc.want)
		}
	}

	partial, err := parseVMStat([]byte("Mach Virtual Memory Statistics: (page size of 4096 bytes)\nPages free: 10.\n"))
	if err != nil {
		t.Fatalf("parseVMStat partial: %v", err)
	}
	if partial.PageSize != 4096 || partial.Free != 10 || !partial.HasFree || partial.HasAnonymous {
		t.Errorf("partial = %+v", partial)
	}

	malformed, err := parseVMStat([]byte("Mach Virtual Memory Statistics: (page size of 16384 bytes)\nPages free: abc.\nAnonymous pages: 12\n"))
	if err != nil {
		t.Fatalf("parseVMStat malformed values: %v", err)
	}
	if malformed.HasFree || !malformed.HasAnonymous || malformed.Anonymous != 12 {
		t.Errorf("malformed = %+v", malformed)
	}

	cases := []string{
		"",
		"no header here",
		"Mach Virtual Memory Statistics: (page size of 16384 bytes)\n",
	}
	for _, input := range cases {
		if _, err := parseVMStat([]byte(input)); err == nil {
			t.Errorf("parseVMStat(%q) succeeded, want error", input)
		}
	}
}

func TestVMStatByteTotalsAndOverflow(t *testing.T) {
	vm, err := parseVMStat([]byte(fixtureVMStat))
	if err != nil {
		t.Fatalf("parseVMStat: %v", err)
	}
	const page = uint64(16384)
	want := vmStatBytes{
		App:        uint64(464940-2858) * page,
		Wired:      uint64(205200) * page,
		Compressed: uint64(447253) * page,
		Cached:     uint64(333956+2858) * page,
	}
	want.Used = want.App + want.Wired + want.Compressed
	got, err := vmStatByteTotals(vm)
	if err != nil {
		t.Fatalf("vmStatByteTotals: %v", err)
	}
	if got != want {
		t.Errorf("vmStatByteTotals = %+v, want %+v", got, want)
	}

	// Page counts whose byte products or sums leave the uint64 range are
	// rejected; they must never wrap into a plausible-looking figure.
	for _, tc := range []struct {
		name string
		vm   vmStatValues
	}{
		{"wired product", vmStatValues{PageSize: page, Wired: math.MaxUint64/page + 1}},
		{"app product", vmStatValues{PageSize: page, Anonymous: math.MaxUint64/page + 2, Purgeable: 1}},
		{"compressed product", vmStatValues{PageSize: page, CompressorOccupied: math.MaxUint64/page + 1}},
		{"cached page sum", vmStatValues{PageSize: 1, FileBacked: math.MaxUint64, Purgeable: 1}},
		{"cached product", vmStatValues{PageSize: 2, FileBacked: math.MaxUint64}},
		{"used sum", vmStatValues{PageSize: 1, Anonymous: 1, Wired: math.MaxUint64 - 1, CompressorOccupied: 1}},
	} {
		if _, err := vmStatByteTotals(tc.vm); err == nil {
			t.Errorf("%s: vmStatByteTotals succeeded, want overflow error", tc.name)
		}
	}

	// The largest page count whose byte product still fits is accepted.
	exact := vmStatValues{PageSize: page, Wired: math.MaxUint64 / page}
	got, err = vmStatByteTotals(exact)
	if err != nil || got.Wired != (math.MaxUint64/page)*page {
		t.Errorf("exact-fit product = (%d, %v), want (%d, nil)", got.Wired, err, (math.MaxUint64/page)*page)
	}
}

func TestParsePressureLevel(t *testing.T) {
	cases := []struct {
		raw   string
		level string
		ok    bool
	}{
		{"1\n", PressureNormal, true},
		{" 2 ", PressureWarning, true},
		{"4", PressureCritical, true},
		{"0", PressureUnknown, false},
		{"3", PressureUnknown, false},
		{"", PressureUnknown, false},
		{"high", PressureUnknown, false},
	}
	for _, tc := range cases {
		level, ok := parsePressureLevel(tc.raw)
		if level != tc.level || ok != tc.ok {
			t.Errorf("parsePressureLevel(%q) = (%q, %v), want (%q, %v)", tc.raw, level, ok, tc.level, tc.ok)
		}
	}
}

func TestParseLoadAvgAndBootTime(t *testing.T) {
	load, ok := parseLoadAvg(fixtureSysctlLoadAvg)
	if !ok {
		t.Fatal("parseLoadAvg fixture failed")
	}
	if load != [3]float64{5.74, 5.13, 4.96} {
		t.Errorf("load = %v", load)
	}
	if load, ok := parseLoadAvg("1.0 0.5 0.25"); !ok || load != [3]float64{1, 0.5, 0.25} {
		t.Errorf("parseLoadAvg bare = (%v, %v)", load, ok)
	}
	for _, raw := range []string{"", "{}", "{ a b c }", "{ 1 2 }"} {
		if _, ok := parseLoadAvg(raw); ok {
			t.Errorf("parseLoadAvg(%q) succeeded", raw)
		}
	}

	boot, ok := parseBootTime(fixtureSysctlBootTime)
	if !ok {
		t.Fatal("parseBootTime fixture failed")
	}
	want := time.Unix(1798218326, 825225000).UTC()
	if !boot.Equal(want) || boot.Location() != time.UTC {
		t.Errorf("boot = %v, want %v UTC", boot, want)
	}
	if boot, ok := parseBootTime("{ usec = 5, sec = 10 }"); !ok || !boot.Equal(time.Unix(10, 5000).UTC()) {
		t.Errorf("parseBootTime reordered = (%v, %v)", boot, ok)
	}
	for _, raw := range []string{"", "{}", "{ foo = bar }"} {
		if _, ok := parseBootTime(raw); ok {
			t.Errorf("parseBootTime(%q) succeeded", raw)
		}
	}
}

func TestParseNetstatIB(t *testing.T) {
	counters, err := parseNetstatIB([]byte(fixtureNetstatIB))
	if err != nil {
		t.Fatalf("parseNetstatIB: %v", err)
	}
	if len(counters) != 11 {
		t.Errorf("interface count = %d, want 11", len(counters))
	}
	en0, ok := counters["en0"]
	if !ok {
		t.Fatal("en0 missing")
	}
	if en0.RxBytes != 10088407766 || en0.TxBytes != 20298859451 {
		t.Errorf("en0 counters = %+v", en0)
	}
	// Address-specific duplicate rows for en0 must not overwrite or double count.
	if en0.Ipkts != 18921052 || en0.Opkts != 29043053 {
		t.Errorf("en0 packets = %+v", en0)
	}
	lo0 := counters["lo0"]
	if lo0.RxBytes != 80048382910 || lo0.TxBytes != 80048382910 {
		t.Errorf("lo0 counters = %+v", lo0)
	}
	// Trailing '*' on inactive interfaces is stripped.
	if _, ok := counters["en9"]; !ok {
		t.Error("en9 (from en9*) missing")
	}
	utun4 := counters["utun4"]
	if utun4.RxBytes != 59685389 || utun4.TxBytes != 1095795956 {
		t.Errorf("utun4 counters = %+v", utun4)
	}

	for _, input := range []string{"", "Name Mtu Network Address Ipkts Ierrs Ibytes Opkts Oerrs Obytes Coll\n", "garbage\n"} {
		if _, err := parseNetstatIB([]byte(input)); err == nil {
			t.Errorf("parseNetstatIB(%q) succeeded, want error", input)
		}
	}
}

func TestParseNetstatRoutesAndSelection(t *testing.T) {
	counters, err := parseNetstatIB([]byte(fixtureNetstatIB))
	if err != nil {
		t.Fatalf("parseNetstatIB: %v", err)
	}
	routes := parseNetstatRoutes([]byte(fixtureNetstatRoutes))
	if len(routes) != 5 {
		t.Fatalf("routes = %+v, want 5 default routes", routes)
	}
	active, viaRoute := selectActiveInterface(routes, counters)
	if active != "en0" || !viaRoute {
		t.Errorf("active = (%q, %v), want (en0, true)", active, viaRoute)
	}

	// Without a route table, fall back to the busiest non-loopback interface
	// while ignoring noise/tunnel-only traffic.
	if active, viaRoute := selectActiveInterface(nil, counters); active != "en0" || viaRoute {
		t.Errorf("fallback active = (%q, %v), want (en0, false)", active, viaRoute)
	}
	// A default route to a tunnel is still honored when it is the only route.
	tunnelRoutes := []defaultRoute{{Interface: "utun4", Gateway: "link#26"}}
	if active, viaRoute := selectActiveInterface(tunnelRoutes, counters); active != "utun4" || !viaRoute {
		t.Errorf("tunnel active = (%q, %v), want (utun4, true)", active, viaRoute)
	}
	if active, viaRoute := selectActiveInterface(nil, map[string]ifaceCounters{}); active != "" || viaRoute {
		t.Errorf("empty selection = (%q, %v), want empty", active, viaRoute)
	}

	// Deterministic tie-break picks the lexicographically smaller name.
	tied := map[string]ifaceCounters{
		"en5": {Name: "en5", RxBytes: 100, TxBytes: 100},
		"en2": {Name: "en2", RxBytes: 100, TxBytes: 100},
		"lo0": {Name: "lo0", RxBytes: 999999, TxBytes: 999999},
	}
	if active, _ := selectActiveInterface(nil, tied); active != "en2" {
		t.Errorf("tie-break active = %q, want en2", active)
	}
}

func TestParseNetworksetupAndClassify(t *testing.T) {
	ports := parseNetworksetupPorts([]byte(fixtureHardwarePorts))
	if ports["en0"] != "Ethernet" || ports["en1"] != "Wi-Fi" || ports["en2"] != "Thunderbolt 1" || ports["en9"] != "iPhone USB" {
		t.Errorf("ports = %+v", ports)
	}
	cases := []struct {
		iface string
		want  string
	}{
		{"en0", InterfaceEthernet},
		{"en1", InterfaceWiFi},
		{"en2", InterfaceEthernet},
		{"en9", InterfaceOther},
		{"utun4", InterfaceVPN},
		{"pdp_ip0", InterfaceCellular},
		{"lo0", InterfaceOther},
		{"en5", InterfaceUnknown},
	}
	for _, tc := range cases {
		if got := classifyInterface(tc.iface, ports); got != tc.want {
			t.Errorf("classifyInterface(%q) = %q, want %q", tc.iface, got, tc.want)
		}
	}
	// Without the port map, en* cannot be distinguished as Wi-Fi or Ethernet.
	if got := classifyInterface("en0", nil); got != InterfaceUnknown {
		t.Errorf("classifyInterface(en0, nil) = %q, want Unknown", got)
	}
	if got := classifyInterface("utun3", nil); got != InterfaceVPN {
		t.Errorf("classifyInterface(utun3, nil) = %q, want VPN", got)
	}
}

func TestParsePSAndCPUTime(t *testing.T) {
	procs, err := parsePS([]byte(fixturePS))
	if err != nil {
		t.Fatalf("parsePS: %v", err)
	}
	if len(procs) != 4 {
		t.Fatalf("processes = %d, want 4 (malformed rows skipped): %+v", len(procs), procs)
	}
	byPID := make(map[int]psProcess, len(procs))
	for _, p := range procs {
		byPID[p.PID] = p
	}
	vscode := byPID[496]
	if vscode.Name != "/Applications/Visual Studio Code.app/Contents/MacOS/Electron" {
		t.Errorf("comm with spaces = %q", vscode.Name)
	}
	if vscode.CPUPercent != 12.5 || vscode.RSSBytes != 204800*1024 || vscode.CPUTime != 5500*time.Millisecond {
		t.Errorf("pid 496 = %+v", vscode)
	}
	if got := byPID[512].CPUTime; got != (time.Hour + 2*time.Minute + 3*time.Second) {
		t.Errorf("pid 512 CPUTime = %v", got)
	}
	if got := byPID[777].CPUTime; got != (2*24*time.Hour + 3*time.Hour + 4*time.Minute + 5*time.Second) {
		t.Errorf("pid 777 CPUTime = %v", got)
	}
	if byPID[777].Name != "/opt/helper daemon" {
		t.Errorf("pid 777 name = %q", byPID[777].Name)
	}

	timeCases := []struct {
		in   string
		want time.Duration
	}{
		{"0:00.00", 0},
		{"0:05.50", 5500 * time.Millisecond},
		{"12:34.56", 12*time.Minute + 34560*time.Millisecond},
		{"1:02:03", time.Hour + 2*time.Minute + 3*time.Second},
		{"2-03:04:05", 2*24*time.Hour + 3*time.Hour + 4*time.Minute + 5*time.Second},
		{"45.5", 45500 * time.Millisecond},
	}
	for _, tc := range timeCases {
		got, err := parseCPUTime(tc.in)
		if err != nil || got != tc.want {
			t.Errorf("parseCPUTime(%q) = (%v, %v), want %v", tc.in, got, err, tc.want)
		}
	}
	for _, bad := range []string{"", "abc", "1:2:3:4", "-1:00", "1:-2", "nan"} {
		if _, err := parseCPUTime(bad); err == nil {
			t.Errorf("parseCPUTime(%q) succeeded, want error", bad)
		}
	}

	for _, input := range []string{"", "not a ps line\n", "1 bad 2 0:00.00 cmd\n"} {
		if _, err := parsePS([]byte(input)); err == nil {
			t.Errorf("parsePS(%q) succeeded, want error", input)
		}
	}

	byCPU := topProcessesByCPU(procs, 2)
	if len(byCPU) != 2 || byCPU[0].PID != 496 || byCPU[1].PID != 512 {
		t.Errorf("top by CPU = %+v", byCPU)
	}
	byMem := topProcessesByMemory(procs, 3)
	if len(byMem) != 3 || byMem[0].PID != 496 || byMem[1].PID != 512 || byMem[2].PID != 1 {
		t.Errorf("top by memory = %+v", byMem)
	}
	if got := topProcessesByCPU(procs, 0); len(got) != len(procs) {
		t.Errorf("topN=0 returned %d rows, want default/all %d", len(got), len(procs))
	}
	// Ties are resolved by PID ascending.
	tied := []psProcess{
		{PID: 20, CPUPercent: 1, RSSBytes: 10, Name: "b"},
		{PID: 10, CPUPercent: 1, RSSBytes: 10, Name: "a"},
	}
	if got := topProcessesByCPU(tied, 2); got[0].PID != 10 {
		t.Errorf("CPU tie order = %+v", got)
	}
	if got := topProcessesByMemory(tied, 2); got[0].PID != 10 {
		t.Errorf("memory tie order = %+v", got)
	}
}

func TestParseCPUTimeRangeChecks(t *testing.T) {
	// Sub-fields below the leading one must stay below 60, and a total that
	// leaves the time.Duration range must be rejected instead of wrapping.
	for _, bad := range []string{
		"1:60:00",                  // minutes with hours present
		"1:00:60",                  // seconds with hours present
		"12:60.00",                 // seconds with minutes present
		"0:60",                     // seconds with minutes present
		"1:00:60.5",                // fractional seconds out of range
		"inf",                      // non-finite
		"1e400",                    // overflows to +Inf
		"99999999999999999999-0:0", // days overflow int64
		"1000000000000-00:00:00",   // total overflows time.Duration
	} {
		if got, err := parseCPUTime(bad); err == nil {
			t.Errorf("parseCPUTime(%q) = %v, want error", bad, got)
		}
	}

	// Leading fields are unbounded: ps rolls them up into the next unit.
	for _, tc := range []struct {
		in   string
		want time.Duration
	}{
		{"99:30.00", 99*time.Minute + 30*time.Second},
		{"100:00:00", 100 * time.Hour},
		{"3-00:00:00", 3 * 24 * time.Hour},
		{"59.99", 59990 * time.Millisecond},
	} {
		got, err := parseCPUTime(tc.in)
		if err != nil || got != tc.want {
			t.Errorf("parseCPUTime(%q) = (%v, %v), want %v", tc.in, got, err, tc.want)
		}
	}

	// A row with an out-of-range TIME column is skipped, not misparsed.
	if _, err := parsePS([]byte("  1  0.0  1024  1:60:00 launchd\n")); err == nil {
		t.Error("parsePS accepted an out-of-range cpu time row")
	}
}

func TestComputeCPUDelta(t *testing.T) {
	prev := map[int]time.Duration{1: 5 * time.Second, 2: 10 * time.Second}
	curr := []psProcess{
		{PID: 1, CPUTime: 6500 * time.Millisecond},
		{PID: 2, CPUTime: 10250 * time.Millisecond},
		{PID: 3, CPUTime: 500 * time.Millisecond},
	}
	usage, ok, resets := computeCPUDelta(prev, curr, time.Second, 4)
	if !ok || resets != 0 {
		t.Fatalf("computeCPUDelta ok=%v resets=%d", ok, resets)
	}
	// (1.5 + 0.25 + 0.5)s / 1s / 4 CPUs = 56.25%.
	if usage != 56.25 {
		t.Errorf("usage = %v, want 56.25", usage)
	}

	// Counter going backwards is clamped and reported as a reset.
	resetUsage, ok, resets := computeCPUDelta(map[int]time.Duration{1: 10 * time.Second}, []psProcess{{PID: 1, CPUTime: 2 * time.Second}}, time.Second, 4)
	if !ok || resets != 1 || resetUsage != 0 {
		t.Errorf("reset delta = (%v, %v, %d), want (0, true, 1)", resetUsage, ok, resets)
	}

	// Clamp to 100%.
	high, ok, _ := computeCPUDelta(map[int]time.Duration{1: 0}, []psProcess{{PID: 1, CPUTime: 100 * time.Second}}, time.Second, 1)
	if !ok || high != 100 {
		t.Errorf("clamped usage = (%v, %v), want 100", high, ok)
	}

	if _, ok, _ := computeCPUDelta(nil, curr, time.Second, 4); ok {
		t.Error("nil prev returned ok")
	}
	if _, ok, _ := computeCPUDelta(prev, curr, 0, 4); ok {
		t.Error("zero elapsed returned ok")
	}
	if _, ok, _ := computeCPUDelta(prev, curr, time.Second, 0); ok {
		t.Error("zero logical CPUs returned ok")
	}

	est := estimateCPUFromPercpu([]psProcess{{CPUPercent: 50}, {CPUPercent: 25}, {CPUPercent: -1}}, 4)
	if est != 18.75 {
		t.Errorf("estimate = %v, want 18.75", est)
	}
	if est := estimateCPUFromPercpu([]psProcess{{CPUPercent: 900}}, 2); est != 100 {
		t.Errorf("clamped estimate = %v, want 100", est)
	}
}

func TestParseIORegGPU(t *testing.T) {
	g, err := parseIORegGPU([]byte(fixtureIORegGPU))
	if err != nil {
		t.Fatalf("parseIORegGPU: %v", err)
	}
	if g.Model != "Apple M6" || g.Class != "AGXAcceleratorG18G" || !g.HasStats {
		t.Errorf("identity = %+v", g)
	}
	if g.UtilizationPercent == nil || *g.UtilizationPercent != 27 {
		t.Errorf("UtilizationPercent = %v", g.UtilizationPercent)
	}
	if g.RendererPercent == nil || *g.RendererPercent != 17 {
		t.Errorf("RendererPercent = %v", g.RendererPercent)
	}
	if g.TilerPercent == nil || *g.TilerPercent != 9 {
		t.Errorf("TilerPercent = %v", g.TilerPercent)
	}
	if g.InUseMemoryBytes == nil || *g.InUseMemoryBytes != 91144192 {
		t.Errorf("InUseMemoryBytes = %v", g.InUseMemoryBytes)
	}

	noStats, err := parseIORegGPU([]byte(fixtureIORegGPUNoStats))
	if err != nil {
		t.Fatalf("parseIORegGPU no stats: %v", err)
	}
	if noStats.HasStats || noStats.Model != "Apple M6" || noStats.UtilizationPercent != nil || noStats.InUseMemoryBytes != nil {
		t.Errorf("noStats = %+v", noStats)
	}

	badNumbers, err := parseIORegGPU([]byte(`+-o GPU <class AGXAccelerator>
    {
      "PerformanceStatistics" = {"Device Utilization %"=oops,"In use system memory"=-1,"Renderer Utilization %"=" 42 "}
      "model" = "Test GPU"
    }`))
	if err != nil {
		t.Fatalf("parseIORegGPU bad numbers: %v", err)
	}
	if badNumbers.UtilizationPercent != nil || badNumbers.InUseMemoryBytes != nil {
		t.Errorf("invalid numbers parsed: %+v", badNumbers)
	}
	if badNumbers.RendererPercent == nil || *badNumbers.RendererPercent != 42 {
		t.Errorf("quoted renderer percent = %v", badNumbers.RendererPercent)
	}

	for _, input := range []string{"", "   \n", "no accelerator keys here"} {
		if _, err := parseIORegGPU([]byte(input)); err == nil {
			t.Errorf("parseIORegGPU(%q) succeeded, want error", input)
		}
	}

	pairs := parseIORegDictPairs(`{"A"=1,"B"="two","C"={"x"=1},"D"=Yes,"E"="a } b"}`)
	if pairs["A"] != "1" || pairs["B"] != "two" || pairs["C"] != `{"x"=1}` || pairs["D"] != "Yes" || pairs["E"] != "a } b" {
		t.Errorf("pairs = %+v", pairs)
	}
	dict, ok := extractIORegDict(`"Other" = {"a"=1} "PerformanceStatistics" = {"Nested"={"k"="v}"},"Device Utilization %"=5}`, "PerformanceStatistics")
	if !ok || !strings.Contains(dict, `"Device Utilization %"=5`) {
		t.Errorf("extractIORegDict = (%q, %v)", dict, ok)
	}
	if _, ok := extractIORegDict(`"PerformanceStatistics" = {"broken"`, "PerformanceStatistics"); ok {
		t.Error("unbalanced dict accepted")
	}
}

func TestParsePMSetThermAndIORegThermal(t *testing.T) {
	notes := parsePMSetTherm([]byte(fixturePMSetTherm))
	if !notes.NoThermalWarningRecorded || !notes.NoPerformanceWarningRecorded || !notes.NoCPUPowerStatusRecorded {
		t.Errorf("notes flags = %+v", notes)
	}
	if notes.CPUSpeedLimitPercent != nil || notes.ThermalWarningLevel != nil {
		t.Errorf("notes pointers = %+v", notes)
	}

	limited := parsePMSetTherm([]byte(fixturePMSetThermLimited))
	if limited.CPUSpeedLimitPercent == nil || *limited.CPUSpeedLimitPercent != 70 {
		t.Errorf("speed limit = %v", limited.CPUSpeedLimitPercent)
	}
	if limited.ThermalWarningLevel == nil || *limited.ThermalWarningLevel != 1 {
		t.Errorf("warning level = %v", limited.ThermalWarningLevel)
	}
	if limited.NoThermalWarningRecorded {
		t.Error("limited fixture marked as no warning recorded")
	}

	if got := parsePMSetTherm([]byte("garbage\nCPU_Speed_Limit = abc\n")); got.CPUSpeedLimitPercent != nil {
		t.Errorf("malformed pmset = %+v", got)
	}

	sensors := parseThermalIOReg([]byte(fixtureIORegThermal))
	if sensors.TempCelsius == nil || *sensors.TempCelsius != 45.5 {
		t.Errorf("TempCelsius = %v", sensors.TempCelsius)
	}
	if sensors.FanRPM == nil || *sensors.FanRPM != 1800 {
		t.Errorf("FanRPM = %v", sensors.FanRPM)
	}
	if empty := parseThermalIOReg([]byte("no sensors\n")); empty.TempCelsius != nil || empty.FanRPM != nil {
		t.Errorf("empty sensors = %+v", empty)
	}
	outOfRange := parseThermalIOReg([]byte(`"CPU Temperature" = 999
"Fan RPM" = -5
`))
	if outOfRange.TempCelsius != nil || outOfRange.FanRPM != nil {
		t.Errorf("out-of-range sensors accepted: %+v", outOfRange)
	}
}

func TestParseBluetoothSystemProfiler(t *testing.T) {
	res, err := parseBluetoothSystemProfiler([]byte(fixtureBluetoothJSON))
	if err != nil {
		t.Fatalf("parseBluetoothSystemProfiler: %v", err)
	}
	if !res.HasController || res.ControllerState != "attrib_on" {
		t.Errorf("controller = (%v, %q)", res.HasController, res.ControllerState)
	}
	if len(res.Devices) != 5 {
		t.Fatalf("devices = %d, want 5: %+v", len(res.Devices), res.Devices)
	}
	// Connected devices come first, then name ascending.
	wantOrder := []string{"AirPods Pro", "Lumia 1520", "Magic Mouse", "Crisp Keyboard", "Side Earpiece"}
	for i, name := range wantOrder {
		if res.Devices[i].Name != name {
			t.Errorf("device[%d] = %q, want %q", i, res.Devices[i].Name, name)
		}
	}

	byName := make(map[string]BluetoothDevice, len(res.Devices))
	for _, d := range res.Devices {
		byName[d.Name] = d
	}
	airpods := byName["AirPods Pro"]
	if !airpods.Connected || airpods.Kind != DeviceKindAirPods || airpods.Address != "A1:B2:C3:D4:E5:F6" {
		t.Errorf("airpods = %+v", airpods)
	}
	if airpods.BatteryPercent != nil {
		t.Errorf("airpods single battery = %v, want nil", *airpods.BatteryPercent)
	}
	if airpods.LeftBatteryPercent == nil || *airpods.LeftBatteryPercent != 85 ||
		airpods.RightBatteryPercent == nil || *airpods.RightBatteryPercent != 80 ||
		airpods.CaseBatteryPercent == nil || *airpods.CaseBatteryPercent != 100 {
		t.Errorf("airpods battery = L%v R%v C%v", airpods.LeftBatteryPercent, airpods.RightBatteryPercent, airpods.CaseBatteryPercent)
	}

	mouse := byName["Magic Mouse"]
	if !mouse.Connected || mouse.Kind != DeviceKindMouse || mouse.BatteryPercent == nil || *mouse.BatteryPercent != 64 {
		t.Errorf("mouse = %+v", mouse)
	}
	if mouse.LeftBatteryPercent != nil || mouse.RightBatteryPercent != nil || mouse.CaseBatteryPercent != nil {
		t.Errorf("mouse earbud batteries = %+v", mouse)
	}

	lumia := byName["Lumia 1520"]
	if lumia.Kind != DeviceKindOther || lumia.BatteryPercent != nil {
		t.Errorf("lumia = %+v", lumia)
	}
	keyboard := byName["Crisp Keyboard"]
	if keyboard.Connected || keyboard.Kind != DeviceKindKeyboard || keyboard.BatteryPercent == nil || *keyboard.BatteryPercent != 42 {
		t.Errorf("keyboard = %+v", keyboard)
	}
	headphones := byName["Side Earpiece"]
	if headphones.Connected || headphones.Kind != DeviceKindHeadphones || headphones.BatteryPercent != nil {
		t.Errorf("headphones = %+v", headphones)
	}

	// Controller state off is parsed; the probe maps it to degraded.
	off := strings.Replace(fixtureBluetoothJSON, `"attrib_on"`, `"attrib_off"`, 1)
	offRes, err := parseBluetoothSystemProfiler([]byte(off))
	if err != nil || offRes.ControllerState != "attrib_off" {
		t.Errorf("off controller = (%q, %v)", offRes.ControllerState, err)
	}

	// Numeric battery values and edge-case percent strings.
	batteryCases := []struct {
		in   any
		want *int
	}{
		{"85%", intPtr(85)},
		{"85", intPtr(85)},
		{"0%", intPtr(0)},
		{"100%", intPtr(100)},
		{float64(55), intPtr(55)},
		{json.Number("33.5"), intPtr(34)},
		{"-1%", nil},
		{"101%", nil},
		{"abc", nil},
		{"", nil},
		{"-", nil},
		{nil, nil},
		{true, nil},
	}
	for _, tc := range batteryCases {
		got := batteryPercent(tc.in)
		if (got == nil) != (tc.want == nil) || (got != nil && *got != *tc.want) {
			t.Errorf("batteryPercent(%#v) = %v, want %v", tc.in, got, tc.want)
		}
	}

	for _, input := range []string{
		"",
		"not json",
		`{}`,
		`{"SPBluetoothDataType": []}`,
		`{"SPBluetoothDataType": "wrong"}`,
	} {
		if _, err := parseBluetoothSystemProfiler([]byte(input)); err == nil {
			t.Errorf("parseBluetoothSystemProfiler(%q) succeeded, want error", input)
		}
	}
}

func TestParseMediaIOReg(t *testing.T) {
	mic, clients, diag := parseAudioIOReg([]byte(fixtureMediaAudioActive))
	if mic == nil || !*mic {
		t.Errorf("active mic = %v", mic)
	}
	if !reflect.DeepEqual(clients, []string{"pid 1234, Zoom"}) {
		t.Errorf("mic clients = %v", clients)
	}
	if diag != "" {
		t.Errorf("active mic diagnostic = %q, want none", diag)
	}

	mic, clients, diag = parseAudioIOReg([]byte(fixtureMediaAudioIdle))
	if mic == nil || *mic {
		t.Errorf("idle mic = %v", mic)
	}
	if len(clients) != 0 {
		t.Errorf("idle mic clients = %v", clients)
	}
	if diag != "" {
		t.Errorf("idle mic diagnostic = %q, want none", diag)
	}

	// Playback through an output-only engine is not microphone use.
	mic, clients, diag = parseAudioIOReg([]byte(fixtureMediaAudioOutputActive))
	if mic != nil {
		t.Errorf("output-only playback reported mic = %v, want unknown", mic)
	}
	if len(clients) != 0 {
		t.Errorf("output-only playback reported mic clients = %v", clients)
	}
	if !strings.Contains(diag, "output-only") {
		t.Errorf("output-only diagnostic = %q", diag)
	}

	// An input engine running alongside playback is still microphone use, and
	// only its own client is a microphone client.
	mic, clients, _ = parseAudioIOReg([]byte(fixtureMediaAudioInputAndOutputActive))
	if mic == nil || !*mic {
		t.Errorf("input+output active mic = %v", mic)
	}
	if !reflect.DeepEqual(clients, []string{"pid 1234, Zoom"}) {
		t.Errorf("input+output clients = %v, want only the input engine client", clients)
	}

	// Direction cannot be read: never guess from engine state or names.
	for _, tc := range []struct {
		name    string
		fixture string
		want    string
	}{
		// Active engine, two stream children, second one without a direction:
		// the engine is not input-only and the microphone stays unknown.
		{"partial stream direction", fixtureMediaAudioPartialStreamDirection, "without a readable IOAudioStreamDirection"},
		{"conflicting stream direction", fixtureMediaAudioConflictingStreamDirection, "without a readable IOAudioStreamDirection"},
		{"unknown child class", fixtureMediaAudioUnknownChildClass, "without a readable IOAudioStreamDirection"},
		// Idle input engine plus an engine whose stream direction is outside
		// {0, 1}: the unknown value must not read as output and yield a
		// confident idle microphone.
		{"invalid stream direction", fixtureMediaAudioInvalidStreamDirection, "without a readable IOAudioStreamDirection"},
		{"negative stream direction", fixtureMediaAudioNegativeStreamDirection, "without a readable IOAudioStreamDirection"},
		{"duplex", fixtureMediaAudioDuplex, "both input and output"},
		{"no direction", fixtureMediaAudioNoDirection, "stream direction"},
		{"unmeasured input", fixtureMediaAudioInputUnmeasured, "no activity state"},
		{"empty", "", "zero-root"},
	} {
		mic, clients, diag = parseAudioIOReg([]byte(tc.fixture))
		if mic != nil {
			t.Errorf("%s: mic = %v, want unknown", tc.name, mic)
		}
		if len(clients) != 0 {
			t.Errorf("%s: clients = %v, want none", tc.name, clients)
		}
		if !strings.Contains(diag, tc.want) {
			t.Errorf("%s: diagnostic = %q, want it to mention %q", tc.name, diag, tc.want)
		}
	}

	// Direction inlined in the engine's own dictionary (no child nodes) is
	// still positive input evidence.
	mic, clients, diag = parseAudioIOReg([]byte(fixtureMediaAudioInlineDirection))
	if mic == nil || !*mic {
		t.Errorf("inline-direction mic = %v, want in use", mic)
	}
	if !reflect.DeepEqual(clients, []string{"pid 1234, Zoom"}) {
		t.Errorf("inline-direction clients = %v", clients)
	}
	if diag != "" {
		t.Errorf("inline-direction diagnostic = %q, want none", diag)
	}

	camera, clients := parseCameraIOReg([]byte(fixtureMediaCameraActive))
	if camera == nil || !*camera {
		t.Errorf("active camera = %v", camera)
	}
	if !reflect.DeepEqual(clients, []string{"pid 5678, FaceTime"}) {
		t.Errorf("camera clients = %v", clients)
	}
	camera, _ = parseCameraIOReg([]byte(fixtureMediaCameraIdle))
	if camera == nil || *camera {
		t.Errorf("idle camera = %v", camera)
	}
	camera, _ = parseCameraIOReg([]byte("garbage\n"))
	if camera != nil {
		t.Errorf("garbage camera = %v, want unknown", camera)
	}

	if got, ok := parseIORegBool("YES"); !ok || !got {
		t.Errorf("parseIORegBool(YES) = (%v, %v)", got, ok)
	}
	if got, ok := parseIORegBool("0"); !ok || got {
		t.Errorf("parseIORegBool(0) = (%v, %v)", got, ok)
	}
	if _, ok := parseIORegBool("maybe"); ok {
		t.Error("parseIORegBool(maybe) succeeded")
	}
}

func intPtr(v int) *int { return &v }
