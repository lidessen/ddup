package monitor

import (
	"encoding/json"
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
	"time"
)

// ---- Generic numeric helpers ----

func parseUintString(raw string) (uint64, bool) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return 0, false
	}
	n, err := strconv.ParseUint(s, 10, 64)
	if err != nil {
		return 0, false
	}
	return n, true
}

func parseIntString(raw string) (int, bool) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return 0, false
	}
	n, err := strconv.Atoi(s)
	if err != nil {
		return 0, false
	}
	return n, true
}

func round2(v float64) float64 {
	return math.Round(v*100) / 100
}

func clampPercent(v float64) float64 {
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return 0
	}
	if v < 0 {
		return 0
	}
	if v > 100 {
		return 100
	}
	return round2(v)
}

func percentOf(part, total uint64) float64 {
	if total == 0 {
		return 0
	}
	return round2(float64(part) / float64(total) * 100)
}

func saturatingSub(a, b uint64) uint64 {
	if a <= b {
		return 0
	}
	return a - b
}

// mulUint64 returns a*b and reports whether the product fits in uint64.
func mulUint64(a, b uint64) (uint64, bool) {
	if a == 0 || b == 0 {
		return 0, true
	}
	if a > math.MaxUint64/b {
		return 0, false
	}
	return a * b, true
}

// addUint64 returns a+b and reports whether the sum fits in uint64.
func addUint64(a, b uint64) (uint64, bool) {
	if a > math.MaxUint64-b {
		return 0, false
	}
	return a + b, true
}

// ---- sysctl parsing ----

func parseLoadAvg(raw string) ([3]float64, bool) {
	replaced := strings.NewReplacer("{", " ", "}", " ").Replace(raw)
	fields := strings.Fields(replaced)
	if len(fields) < 3 {
		return [3]float64{}, false
	}
	var out [3]float64
	for i := 0; i < 3; i++ {
		v, err := strconv.ParseFloat(fields[i], 64)
		if err != nil || math.IsNaN(v) || math.IsInf(v, 0) {
			return [3]float64{}, false
		}
		if v < 0 {
			v = 0
		}
		out[i] = v
	}
	return out, true
}

func parseBootTime(raw string) (time.Time, bool) {
	sec, ok := findIntAfterKey(raw, "sec")
	if !ok {
		return time.Time{}, false
	}
	usec, _ := findIntAfterKey(raw, "usec")
	if usec < 0 || usec >= 1_000_000 {
		usec = 0
	}
	return time.Unix(sec, usec*1000).UTC(), true
}

func findIntAfterKey(raw, key string) (int64, bool) {
	search := raw
	for len(search) > 0 {
		idx := strings.Index(search, key)
		if idx < 0 {
			return 0, false
		}
		boundaryOK := idx == 0 || !isIdentChar(search[idx-1])
		if boundaryOK {
			after := search[idx+len(key):]
			if eq := strings.Index(after, "="); eq >= 0 && strings.TrimSpace(after[:eq]) == "" {
				rest := strings.TrimSpace(after[eq+1:])
				end := 0
				if end < len(rest) && (rest[end] == '-' || rest[end] == '+') {
					end++
				}
				digits := end
				for end < len(rest) && rest[end] >= '0' && rest[end] <= '9' {
					end++
				}
				if end > digits {
					if n, err := strconv.ParseInt(rest[:end], 10, 64); err == nil {
						return n, true
					}
				}
			}
		}
		search = search[idx+len(key):]
	}
	return 0, false
}

func isIdentChar(c byte) bool {
	return (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '_'
}

func parsePressureLevel(raw string) (string, bool) {
	n, ok := parseIntString(raw)
	if !ok {
		return PressureUnknown, false
	}
	switch n {
	case 1:
		return PressureNormal, true
	case 2:
		return PressureWarning, true
	case 4:
		return PressureCritical, true
	default:
		return PressureUnknown, false
	}
}

// ---- vm_stat parsing ----

type vmStatValues struct {
	PageSize uint64

	Free               uint64
	Active             uint64
	Inactive           uint64
	Speculative        uint64
	Wired              uint64
	Purgeable          uint64
	Anonymous          uint64
	FileBacked         uint64
	CompressorOccupied uint64

	HasFree               bool
	HasActive             bool
	HasInactive           bool
	HasSpeculative        bool
	HasWired              bool
	HasPurgeable          bool
	HasAnonymous          bool
	HasFileBacked         bool
	HasCompressorOccupied bool
}

func parseVMStat(data []byte) (vmStatValues, error) {
	var v vmStatValues
	recognized := 0
	for _, raw := range strings.Split(string(data), "\n") {
		line := strings.TrimSpace(raw)
		if line == "" {
			continue
		}
		if idx := strings.Index(line, "page size of "); idx >= 0 {
			rest := line[idx+len("page size of "):]
			end := strings.Index(rest, " ")
			if end < 0 {
				end = len(rest)
			}
			if n, err := strconv.ParseUint(rest[:end], 10, 64); err == nil && n > 0 {
				v.PageSize = n
			}
			continue
		}
		colon := strings.Index(line, ":")
		if colon <= 0 {
			continue
		}
		key := strings.Trim(strings.TrimSpace(line[:colon]), `"`)
		valStr := strings.TrimSpace(line[colon+1:])
		valStr = strings.TrimSpace(strings.TrimSuffix(valStr, "."))
		if valStr == "" {
			continue
		}
		n, err := strconv.ParseUint(valStr, 10, 64)
		if err != nil {
			continue
		}
		switch key {
		case "Pages free":
			v.Free, v.HasFree = n, true
			recognized++
		case "Pages active":
			v.Active, v.HasActive = n, true
			recognized++
		case "Pages inactive":
			v.Inactive, v.HasInactive = n, true
			recognized++
		case "Pages speculative":
			v.Speculative, v.HasSpeculative = n, true
			recognized++
		case "Pages wired down":
			v.Wired, v.HasWired = n, true
			recognized++
		case "Pages purgeable":
			v.Purgeable, v.HasPurgeable = n, true
			recognized++
		case "Anonymous pages":
			v.Anonymous, v.HasAnonymous = n, true
			recognized++
		case "File-backed pages":
			v.FileBacked, v.HasFileBacked = n, true
			recognized++
		case "Pages occupied by compressor":
			v.CompressorOccupied, v.HasCompressorOccupied = n, true
			recognized++
		}
	}
	if v.PageSize == 0 {
		return vmStatValues{}, fmt.Errorf("monitor: parse vm_stat: missing page size header")
	}
	if recognized == 0 {
		return vmStatValues{}, fmt.Errorf("monitor: parse vm_stat: no recognized counters")
	}
	return v, nil
}

// vmStatBytes holds the byte quantities derived from vm_stat page counts.
type vmStatBytes struct {
	App        uint64
	Wired      uint64
	Compressed uint64
	Cached     uint64
	Used       uint64
}

// vmStatByteTotals converts vm_stat page counts to bytes:
//
//	AppBytes        = max(Anonymous - Purgeable, 0) * pageSize
//	WiredBytes      = Wired * pageSize
//	CompressedBytes = CompressorOccupied * pageSize
//	UsedBytes       = AppBytes + WiredBytes + CompressedBytes
//	CachedBytes     = (FileBacked + Purgeable) * pageSize
//
// Every product and sum is range-checked. A corrupt or absurd page count
// returns an error instead of wrapping into a small value that would read as
// a plausible memory figure.
func vmStatByteTotals(vm vmStatValues) (vmStatBytes, error) {
	scaled := func(pages uint64, what string) (uint64, error) {
		v, ok := mulUint64(pages, vm.PageSize)
		if !ok {
			return 0, fmt.Errorf("monitor: vm_stat: %s page count %d overflows the byte range at page size %d",
				what, pages, vm.PageSize)
		}
		return v, nil
	}

	app, err := scaled(saturatingSub(vm.Anonymous, vm.Purgeable), "anonymous")
	if err != nil {
		return vmStatBytes{}, err
	}
	wired, err := scaled(vm.Wired, "wired")
	if err != nil {
		return vmStatBytes{}, err
	}
	compressed, err := scaled(vm.CompressorOccupied, "compressor")
	if err != nil {
		return vmStatBytes{}, err
	}
	cachedPages, ok := addUint64(vm.FileBacked, vm.Purgeable)
	if !ok {
		return vmStatBytes{}, fmt.Errorf("monitor: vm_stat: cached page count overflows uint64")
	}
	cached, err := scaled(cachedPages, "cached")
	if err != nil {
		return vmStatBytes{}, err
	}
	used, ok := addUint64(app, wired)
	if !ok {
		return vmStatBytes{}, fmt.Errorf("monitor: vm_stat: used byte total overflows uint64")
	}
	used, ok = addUint64(used, compressed)
	if !ok {
		return vmStatBytes{}, fmt.Errorf("monitor: vm_stat: used byte total overflows uint64")
	}
	return vmStatBytes{App: app, Wired: wired, Compressed: compressed, Cached: cached, Used: used}, nil
}

// ---- netstat parsing ----

type ifaceCounters struct {
	Name    string
	Ipkts   uint64
	Opkts   uint64
	RxBytes uint64
	TxBytes uint64
}

// parseNetstatIB parses `netstat -ibn`. Only link-layer rows ("<Link#N>") are
// used so per-address duplicate rows do not double-count traffic. The final
// seven columns of every such row are Ipkts, Ierrs, Ibytes, Opkts, Oerrs,
// Obytes, Coll regardless of whether the Address column is empty.
func parseNetstatIB(data []byte) (map[string]ifaceCounters, error) {
	out := make(map[string]ifaceCounters)
	for _, raw := range strings.Split(string(data), "\n") {
		fields := strings.Fields(raw)
		if len(fields) < 10 {
			continue
		}
		linkIdx := -1
		for i, f := range fields {
			if strings.HasPrefix(f, "<Link#") {
				linkIdx = i
				break
			}
		}
		if linkIdx < 0 {
			continue
		}
		name := strings.TrimSuffix(fields[0], "*")
		if name == "" || fields[0] == "Name" {
			continue
		}
		n := len(fields)
		ipkts, err1 := strconv.ParseUint(fields[n-7], 10, 64)
		iBytes, err3 := strconv.ParseUint(fields[n-5], 10, 64)
		opkts, err4 := strconv.ParseUint(fields[n-4], 10, 64)
		oBytes, err6 := strconv.ParseUint(fields[n-2], 10, 64)
		if err1 != nil || err3 != nil || err4 != nil || err6 != nil {
			continue
		}
		out[name] = ifaceCounters{
			Name:    name,
			Ipkts:   ipkts,
			Opkts:   opkts,
			RxBytes: iBytes,
			TxBytes: oBytes,
		}
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("monitor: parse netstat -ibn: no interface counters found")
	}
	return out, nil
}

type defaultRoute struct {
	Interface string
	Gateway   string
}

func parseNetstatRoutes(data []byte) []defaultRoute {
	var routes []defaultRoute
	for _, raw := range strings.Split(string(data), "\n") {
		fields := strings.Fields(raw)
		if len(fields) < 4 || fields[0] != "default" {
			continue
		}
		iface := fields[3]
		if iface == "" || iface == "Expire" || iface == "Netif" {
			continue
		}
		routes = append(routes, defaultRoute{Interface: iface, Gateway: fields[1]})
	}
	return routes
}

func isTunnelInterface(name string) bool {
	low := strings.ToLower(name)
	for _, prefix := range []string{"utun", "ipsec", "ppp", "tun", "tap", "wg"} {
		if strings.HasPrefix(low, prefix) {
			return true
		}
	}
	return false
}

func isNoiseInterface(name string) bool {
	low := strings.ToLower(name)
	for _, prefix := range []string{"lo", "gif", "stf", "awdl", "llw", "ap", "anpi", "bridge"} {
		if strings.HasPrefix(low, prefix) {
			return true
		}
	}
	return false
}

// selectActiveInterface picks the interface whose counters represent current
// network traffic. Preference order:
//  1. A default route with an explicit gateway on a non-tunnel interface.
//  2. The first default route whose interface has counters.
//  3. The busiest non-loopback, non-noise interface (viaRoute=false).
func selectActiveInterface(routes []defaultRoute, counters map[string]ifaceCounters) (name string, viaRoute bool) {
	for _, r := range routes {
		if r.Interface == "" || strings.HasPrefix(r.Interface, "lo") || isTunnelInterface(r.Interface) {
			continue
		}
		if r.Gateway != "" && !strings.HasPrefix(r.Gateway, "link#") {
			if _, ok := counters[r.Interface]; ok {
				return r.Interface, true
			}
		}
	}
	for _, r := range routes {
		if r.Interface == "" || strings.HasPrefix(r.Interface, "lo") {
			continue
		}
		if _, ok := counters[r.Interface]; ok {
			return r.Interface, true
		}
	}
	best := ""
	var bestTotal uint64
	for candidate, c := range counters {
		if strings.HasPrefix(candidate, "lo") || isNoiseInterface(candidate) {
			continue
		}
		total := c.RxBytes + c.TxBytes
		if best == "" || total > bestTotal || (total == bestTotal && candidate < best) {
			best = candidate
			bestTotal = total
		}
	}
	return best, false
}

func parseNetworksetupPorts(data []byte) map[string]string {
	out := make(map[string]string)
	port := ""
	for _, raw := range strings.Split(string(data), "\n") {
		line := strings.TrimSpace(raw)
		switch {
		case strings.HasPrefix(line, "Hardware Port:"):
			port = strings.TrimSpace(strings.TrimPrefix(line, "Hardware Port:"))
		case strings.HasPrefix(line, "Device:"):
			dev := strings.TrimSpace(strings.TrimPrefix(line, "Device:"))
			if dev != "" && port != "" {
				out[dev] = port
			}
			port = ""
		}
	}
	return out
}

func classifyInterface(iface string, ports map[string]string) string {
	if port, ok := ports[iface]; ok {
		low := strings.ToLower(port)
		switch {
		case strings.Contains(low, "wi-fi") || strings.Contains(low, "wifi") || strings.Contains(low, "airport"):
			return InterfaceWiFi
		case strings.Contains(low, "cellular") || strings.Contains(low, "modem") || strings.Contains(low, "wwan"):
			return InterfaceCellular
		case strings.Contains(low, "ethernet") || strings.Contains(low, "thunderbolt") || strings.Contains(low, "lan"):
			return InterfaceEthernet
		default:
			return InterfaceOther
		}
	}
	low := strings.ToLower(iface)
	switch {
	case isTunnelInterface(low):
		return InterfaceVPN
	case strings.HasPrefix(low, "pdp_ip"):
		return InterfaceCellular
	case strings.HasPrefix(low, "lo"):
		return InterfaceOther
	case strings.HasPrefix(low, "en"):
		// en* can be Wi-Fi or Ethernet; without the hardware-port map we do
		// not guess.
		return InterfaceUnknown
	default:
		return InterfaceUnknown
	}
}

// ---- ps parsing ----

type psProcess struct {
	PID        int
	CPUPercent float64
	RSSBytes   uint64
	CPUTime    time.Duration
	Name       string
}

// parsePS parses `ps -axo pid=,pcpu=,rss=,time=,comm=`.
func parsePS(data []byte) ([]psProcess, error) {
	var out []psProcess
	for _, raw := range strings.Split(string(data), "\n") {
		line := strings.TrimSpace(raw)
		if line == "" {
			continue
		}
		var fields [5]string
		rest := line
		ok := true
		for i := 0; i < 4; i++ {
			rest = strings.TrimLeft(rest, " \t")
			idx := strings.IndexAny(rest, " \t")
			if idx < 0 {
				ok = false
				break
			}
			fields[i] = rest[:idx]
			rest = rest[idx:]
		}
		if !ok {
			continue
		}
		fields[4] = strings.TrimSpace(rest)
		if fields[4] == "" {
			continue
		}
		pid, err := strconv.Atoi(fields[0])
		if err != nil || pid <= 0 {
			continue
		}
		pcpu, err := strconv.ParseFloat(fields[1], 64)
		if err != nil || math.IsNaN(pcpu) || math.IsInf(pcpu, 0) {
			continue
		}
		rssKB, err := strconv.ParseUint(fields[2], 10, 64)
		if err != nil || rssKB > math.MaxUint64/1024 {
			continue
		}
		cpuTime, err := parseCPUTime(fields[3])
		if err != nil {
			continue
		}
		out = append(out, psProcess{
			PID:        pid,
			CPUPercent: pcpu,
			RSSBytes:   rssKB * 1024,
			CPUTime:    cpuTime,
			Name:       fields[4],
		})
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("monitor: parse ps: no process rows found")
	}
	return out, nil
}

// parseCPUTime parses macOS ps TIME values such as "0:00.00", "12:34.56",
// "1:02:03", and "2-03:04:05".
//
// Every sub-field below the leading one must be in range (minutes and seconds
// below 60 whenever a higher field is present), every field must be
// non-negative and finite, and the total must fit in a time.Duration.
// Out-of-range input is rejected instead of wrapping into a duration that
// looks plausible.
func parseCPUTime(raw string) (time.Duration, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return 0, fmt.Errorf("monitor: parse cpu time: empty value")
	}
	var days int64
	if idx := strings.Index(s, "-"); idx >= 0 {
		d, err := strconv.ParseInt(s[:idx], 10, 64)
		if err != nil || d < 0 {
			return 0, fmt.Errorf("monitor: parse cpu time %q: invalid days", raw)
		}
		days = d
		s = s[idx+1:]
	}
	parts := strings.Split(s, ":")
	if len(parts) < 1 || len(parts) > 3 {
		return 0, fmt.Errorf("monitor: parse cpu time %q: invalid field count", raw)
	}

	var secs float64
	for i, part := range parts {
		last := i == len(parts)-1
		if last {
			v, err := strconv.ParseFloat(part, 64)
			if err != nil || math.IsNaN(v) || math.IsInf(v, 0) || v < 0 {
				return 0, fmt.Errorf("monitor: parse cpu time %q: invalid seconds", raw)
			}
			if i > 0 && v >= 60 {
				return 0, fmt.Errorf("monitor: parse cpu time %q: seconds out of range", raw)
			}
			secs += v
			continue
		}
		v, err := strconv.ParseInt(part, 10, 64)
		if err != nil || v < 0 {
			return 0, fmt.Errorf("monitor: parse cpu time %q: invalid field %q", raw, part)
		}
		if i > 0 && v >= 60 {
			return 0, fmt.Errorf("monitor: parse cpu time %q: field %q out of range", raw, part)
		}
		// Fields count down from the right: seconds, minutes, hours.
		unit := 1.0
		for k := i + 1; k < len(parts); k++ {
			unit *= 60
		}
		secs += float64(v) * unit
	}
	secs += float64(days) * 86400

	ns := secs * float64(time.Second)
	if math.IsNaN(ns) || math.IsInf(ns, 0) || ns < 0 || ns >= float64(math.MaxInt64) {
		return 0, fmt.Errorf("monitor: parse cpu time %q: out of range", raw)
	}
	return time.Duration(math.Round(ns)), nil
}

func topProcessesByCPU(procs []psProcess, limit int) []ProcessInfo {
	ordered := append([]psProcess(nil), procs...)
	sort.SliceStable(ordered, func(i, j int) bool {
		if ordered[i].CPUPercent != ordered[j].CPUPercent {
			return ordered[i].CPUPercent > ordered[j].CPUPercent
		}
		if ordered[i].PID != ordered[j].PID {
			return ordered[i].PID < ordered[j].PID
		}
		return ordered[i].Name < ordered[j].Name
	})
	return processInfos(ordered, limit)
}

func topProcessesByMemory(procs []psProcess, limit int) []ProcessInfo {
	ordered := append([]psProcess(nil), procs...)
	sort.SliceStable(ordered, func(i, j int) bool {
		if ordered[i].RSSBytes != ordered[j].RSSBytes {
			return ordered[i].RSSBytes > ordered[j].RSSBytes
		}
		if ordered[i].PID != ordered[j].PID {
			return ordered[i].PID < ordered[j].PID
		}
		return ordered[i].Name < ordered[j].Name
	})
	return processInfos(ordered, limit)
}

func processInfos(ordered []psProcess, limit int) []ProcessInfo {
	if limit <= 0 {
		limit = DefaultTopN
	}
	if len(ordered) > limit {
		ordered = ordered[:limit]
	}
	out := make([]ProcessInfo, len(ordered))
	for i, p := range ordered {
		out[i] = ProcessInfo{
			PID:         p.PID,
			Name:        p.Name,
			MemoryBytes: p.RSSBytes,
			CPUPercent:  round2(p.CPUPercent),
		}
	}
	return out
}

// computeCPUDelta converts per-process cumulative CPU time into total CPU
// utilization over elapsed wall time. New PIDs contribute their full sampled
// CPU time (they were spawned since the previous sample); vanished PIDs are
// ignored. A process whose CPU time decreases (pid reuse or counter reset) is
// clamped to zero and counted in resets.
func computeCPUDelta(prev map[int]time.Duration, curr []psProcess, elapsed time.Duration, logicalCPUs int) (usage float64, ok bool, resets int) {
	if len(prev) == 0 || elapsed <= 0 || logicalCPUs <= 0 {
		return 0, false, 0
	}
	var cpuSeconds float64
	for _, p := range curr {
		if p.CPUTime < 0 {
			continue
		}
		prevTime, exists := prev[p.PID]
		if !exists {
			cpuSeconds += p.CPUTime.Seconds()
			continue
		}
		if p.CPUTime < prevTime {
			resets++
			continue
		}
		cpuSeconds += (p.CPUTime - prevTime).Seconds()
	}
	usage = cpuSeconds / elapsed.Seconds() / float64(logicalCPUs) * 100
	return clampPercent(usage), true, resets
}

func estimateCPUFromPercpu(procs []psProcess, logicalCPUs int) float64 {
	if logicalCPUs <= 0 {
		return 0
	}
	var sum float64
	for _, p := range procs {
		if p.CPUPercent > 0 {
			sum += p.CPUPercent
		}
	}
	return clampPercent(sum / float64(logicalCPUs))
}

// ---- ioreg parsing ----

// extractIORegDict finds `"key" = { ... }` and returns the balanced dict
// including outer braces, respecting quoted strings.
func extractIORegDict(text, key string) (string, bool) {
	needle := `"` + key + `"`
	idx := strings.Index(text, needle)
	if idx < 0 {
		return "", false
	}
	rest := text[idx+len(needle):]
	eq := strings.Index(rest, "=")
	if eq < 0 {
		return "", false
	}
	rest = strings.TrimSpace(rest[eq+1:])
	if !strings.HasPrefix(rest, "{") {
		return "", false
	}
	depth := 0
	inQuotes := false
	escaped := false
	for i := 0; i < len(rest); i++ {
		c := rest[i]
		if inQuotes {
			if escaped {
				escaped = false
				continue
			}
			if c == '\\' {
				escaped = true
				continue
			}
			if c == '"' {
				inQuotes = false
			}
			continue
		}
		switch c {
		case '"':
			inQuotes = true
		case '{':
			depth++
		case '}':
			depth--
			if depth == 0 {
				return rest[:i+1], true
			}
		}
	}
	return "", false
}

func parseIORegDictPairs(dict string) map[string]string {
	out := make(map[string]string)
	s := strings.TrimSpace(dict)
	if strings.HasPrefix(s, "{") && strings.HasSuffix(s, "}") {
		s = s[1 : len(s)-1]
	}
	i := 0
	for i < len(s) {
		for i < len(s) && (isSpaceByte(s[i]) || s[i] == ',') {
			i++
		}
		if i >= len(s) {
			break
		}
		key, next, ok := scanIORegAtom(s, i)
		if !ok {
			break
		}
		i = next
		for i < len(s) && isSpaceByte(s[i]) {
			i++
		}
		if i >= len(s) || s[i] != '=' {
			continue
		}
		i++
		for i < len(s) && isSpaceByte(s[i]) {
			i++
		}
		val, next, ok := scanIORegValue(s, i)
		if !ok {
			break
		}
		out[strings.TrimSpace(key)] = val
		i = next
	}
	return out
}

func scanIORegAtom(s string, i int) (string, int, bool) {
	if i >= len(s) {
		return "", i, false
	}
	if s[i] == '"' {
		return scanQuoted(s, i)
	}
	start := i
	for i < len(s) && s[i] != '=' && s[i] != ',' && !isSpaceByte(s[i]) {
		i++
	}
	if i == start {
		return "", i, false
	}
	return s[start:i], i, true
}

func scanIORegValue(s string, i int) (string, int, bool) {
	if i >= len(s) {
		return "", i, false
	}
	if s[i] == '"' {
		return scanQuoted(s, i)
	}
	if s[i] == '{' || s[i] == '(' || s[i] == '[' {
		open := s[i]
		var closeByte byte
		switch open {
		case '{':
			closeByte = '}'
		case '(':
			closeByte = ')'
		case '[':
			closeByte = ']'
		}
		depth := 0
		inQuotes := false
		escaped := false
		start := i
		for ; i < len(s); i++ {
			c := s[i]
			if inQuotes {
				if escaped {
					escaped = false
					continue
				}
				if c == '\\' {
					escaped = true
					continue
				}
				if c == '"' {
					inQuotes = false
				}
				continue
			}
			switch c {
			case '"':
				inQuotes = true
			case open:
				depth++
			case closeByte:
				depth--
				if depth == 0 {
					return s[start : i+1], i + 1, true
				}
			}
		}
		return "", i, false
	}
	start := i
	for i < len(s) && s[i] != ',' && s[i] != '\n' && s[i] != '\r' && s[i] != '}' {
		i++
	}
	return strings.TrimSpace(s[start:i]), i, true
}

func scanQuoted(s string, i int) (string, int, bool) {
	if i >= len(s) || s[i] != '"' {
		return "", i, false
	}
	i++
	var b strings.Builder
	for i < len(s) {
		c := s[i]
		if c == '\\' && i+1 < len(s) {
			b.WriteByte(s[i+1])
			i += 2
			continue
		}
		if c == '"' {
			return b.String(), i + 1, true
		}
		b.WriteByte(c)
		i++
	}
	return "", i, false
}

func isSpaceByte(c byte) bool {
	return c == ' ' || c == '\t' || c == '\n' || c == '\r'
}

func findIORegScalar(text, key string) string {
	needle := `"` + key + `"`
	search := text
	for len(search) > 0 {
		idx := strings.Index(search, needle)
		if idx < 0 {
			return ""
		}
		after := search[idx+len(needle):]
		eq := strings.Index(after, "=")
		if eq >= 0 && strings.TrimSpace(after[:eq]) == "" {
			rest := strings.TrimSpace(after[eq+1:])
			if strings.HasPrefix(rest, `"`) {
				if val, _, ok := scanQuoted(rest, 0); ok {
					return val
				}
				return ""
			}
			if rest != "" && rest[0] != '{' && rest[0] != '(' && rest[0] != '[' {
				end := 0
				for end < len(rest) && !isSpaceByte(rest[end]) && rest[end] != ',' && rest[end] != '}' {
					end++
				}
				if end > 0 {
					return strings.TrimSpace(rest[:end])
				}
			}
		}
		search = search[idx+len(needle):]
	}
	return ""
}

type gpuIORegData struct {
	Model              string
	Class              string
	UtilizationPercent *float64
	RendererPercent    *float64
	TilerPercent       *float64
	InUseMemoryBytes   *uint64
	HasStats           bool
}

func parseIORegGPU(data []byte) (gpuIORegData, error) {
	text := string(data)
	if strings.TrimSpace(text) == "" {
		return gpuIORegData{}, fmt.Errorf("monitor: parse ioreg IOAccelerator: empty output")
	}
	var g gpuIORegData
	if dict, ok := extractIORegDict(text, "PerformanceStatistics"); ok {
		g.HasStats = true
		pairs := parseIORegDictPairs(dict)
		g.UtilizationPercent = lookupIORegFloat(pairs, "Device Utilization %", "Device Utilization", "GPU Core Utilization")
		g.RendererPercent = lookupIORegFloat(pairs, "Renderer Utilization %", "Renderer Utilization")
		g.TilerPercent = lookupIORegFloat(pairs, "Tiler Utilization %", "Tiler Utilization")
		g.InUseMemoryBytes = lookupIORegUint(pairs, "In use system memory", "In use system memory (driver)")
	}
	g.Model = findIORegScalar(text, "model")
	g.Class = findIORegScalar(text, "IOClass")
	if g.Class == "" {
		if idx := strings.Index(text, "<class "); idx >= 0 {
			rest := text[idx+len("<class "):]
			if end := strings.IndexAny(rest, ",>"); end > 0 {
				g.Class = strings.TrimSpace(rest[:end])
			}
		}
	}
	if g.Model == "" && g.Class == "" && !g.HasStats {
		return gpuIORegData{}, fmt.Errorf("monitor: parse ioreg IOAccelerator: no accelerator data")
	}
	return g, nil
}

func lookupIORegFloat(pairs map[string]string, keys ...string) *float64 {
	for _, key := range keys {
		raw, ok := pairs[key]
		if !ok {
			continue
		}
		raw = strings.TrimSpace(strings.Trim(raw, `"`))
		v, err := strconv.ParseFloat(raw, 64)
		if err != nil || math.IsNaN(v) || math.IsInf(v, 0) {
			continue
		}
		out := v
		return &out
	}
	return nil
}

func lookupIORegUint(pairs map[string]string, keys ...string) *uint64 {
	for _, key := range keys {
		raw, ok := pairs[key]
		if !ok {
			continue
		}
		raw = strings.TrimSpace(strings.Trim(raw, `"`))
		v, err := strconv.ParseUint(raw, 10, 64)
		if err != nil {
			continue
		}
		out := v
		return &out
	}
	return nil
}

// ---- pmset / thermal parsing ----

type pmsetThermData struct {
	CPUSpeedLimitPercent         *int
	ThermalWarningLevel          *int
	NoThermalWarningRecorded     bool
	NoPerformanceWarningRecorded bool
	NoCPUPowerStatusRecorded     bool
}

func parsePMSetTherm(data []byte) pmsetThermData {
	var out pmsetThermData
	for _, raw := range strings.Split(string(data), "\n") {
		line := strings.TrimSpace(raw)
		if line == "" {
			continue
		}
		low := strings.ToLower(line)
		switch {
		case strings.Contains(low, "no thermal warning level has been recorded"):
			out.NoThermalWarningRecorded = true
			continue
		case strings.Contains(low, "no performance warning level has been recorded"):
			out.NoPerformanceWarningRecorded = true
			continue
		case strings.Contains(low, "no cpu power status has been recorded"):
			out.NoCPUPowerStatusRecorded = true
			continue
		}
		key, val, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		key = strings.TrimSpace(key)
		val = strings.TrimSpace(val)
		n, err := strconv.Atoi(val)
		if err != nil {
			continue
		}
		switch {
		case strings.EqualFold(key, "CPU_Speed_Limit"):
			v := n
			out.CPUSpeedLimitPercent = &v
		case strings.Contains(strings.ToLower(key), "thermal warning level"):
			v := n
			out.ThermalWarningLevel = &v
		}
	}
	return out
}

type thermalIORegData struct {
	TempCelsius *float64
	FanRPM      *int
}

func parseThermalIOReg(data []byte) thermalIORegData {
	var out thermalIORegData
	for _, raw := range strings.Split(string(data), "\n") {
		line := strings.TrimSpace(raw)
		key, val, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		key = strings.Trim(strings.TrimSpace(key), `"`)
		val = strings.Trim(strings.TrimSpace(val), `"`)
		low := strings.ToLower(key)
		switch {
		case out.TempCelsius == nil && (strings.Contains(low, "cpu temperature") || strings.Contains(low, "cpu die temperature") || low == "temperature"):
			if f, err := strconv.ParseFloat(val, 64); err == nil && !math.IsNaN(f) && !math.IsInf(f, 0) && f > -40 && f < 200 {
				v := f
				out.TempCelsius = &v
			}
		case out.FanRPM == nil && strings.Contains(low, "fan") && (strings.Contains(low, "rpm") || strings.Contains(low, "speed")):
			if f, err := strconv.ParseFloat(val, 64); err == nil && !math.IsNaN(f) && !math.IsInf(f, 0) && f >= 0 && f < 1_000_000 {
				v := int(math.Round(f))
				out.FanRPM = &v
			}
		}
	}
	return out
}

// ---- Bluetooth system_profiler JSON parsing ----

type bluetoothParseResult struct {
	Devices         []BluetoothDevice
	ControllerState string
	HasController   bool
}

type spBluetoothEnvelope struct {
	Data []spBluetoothController `json:"SPBluetoothDataType"`
}

type spBluetoothController struct {
	ControllerProperties map[string]any              `json:"controller_properties"`
	DeviceConnected      []map[string]map[string]any `json:"device_connected"`
	DeviceNotConnected   []map[string]map[string]any `json:"device_not_connected"`
}

func parseBluetoothSystemProfiler(data []byte) (bluetoothParseResult, error) {
	var env spBluetoothEnvelope
	if err := json.Unmarshal(data, &env); err != nil {
		return bluetoothParseResult{}, fmt.Errorf("monitor: parse bluetooth json: %w", err)
	}
	if len(env.Data) == 0 {
		return bluetoothParseResult{}, fmt.Errorf("monitor: parse bluetooth json: missing SPBluetoothDataType")
	}
	var res bluetoothParseResult
	for _, ctrl := range env.Data {
		if len(ctrl.ControllerProperties) > 0 {
			res.HasController = true
			if s, ok := anyString(ctrl.ControllerProperties["controller_state"]); ok {
				res.ControllerState = s
			}
		}
		groups := []struct {
			connected bool
			devices   []map[string]map[string]any
		}{
			{true, ctrl.DeviceConnected},
			{false, ctrl.DeviceNotConnected},
		}
		for _, group := range groups {
			for _, entry := range group.devices {
				for name, props := range entry {
					res.Devices = append(res.Devices, buildBluetoothDevice(name, props, group.connected))
				}
			}
		}
	}
	sort.SliceStable(res.Devices, func(i, j int) bool {
		if res.Devices[i].Connected != res.Devices[j].Connected {
			return res.Devices[i].Connected
		}
		if res.Devices[i].Name != res.Devices[j].Name {
			return res.Devices[i].Name < res.Devices[j].Name
		}
		return res.Devices[i].Address < res.Devices[j].Address
	})
	if res.Devices == nil {
		res.Devices = []BluetoothDevice{}
	}
	return res, nil
}

func buildBluetoothDevice(name string, props map[string]any, connected bool) BluetoothDevice {
	dev := BluetoothDevice{Name: strings.TrimSpace(name), Connected: connected}
	if addr, ok := anyString(props["device_address"]); ok {
		dev.Address = addr
	}
	minor, _ := anyString(props["device_minorType"])
	dev.BatteryPercent = batteryPercent(props["device_batteryLevel"])
	if dev.BatteryPercent == nil {
		dev.BatteryPercent = batteryPercent(props["device_batteryPercent"])
	}
	dev.LeftBatteryPercent = batteryPercent(props["device_batteryLevelLeft"])
	dev.RightBatteryPercent = batteryPercent(props["device_batteryLevelRight"])
	dev.CaseBatteryPercent = batteryPercent(props["device_batteryLevelCase"])
	hasEarbudBatteries := dev.LeftBatteryPercent != nil || dev.RightBatteryPercent != nil || dev.CaseBatteryPercent != nil
	dev.Kind = classifyBluetoothKind(dev.Name, minor, hasEarbudBatteries)
	return dev
}

func classifyBluetoothKind(name, minor string, hasEarbudBatteries bool) string {
	lowName := strings.ToLower(name)
	lowMinor := strings.ToLower(minor)
	switch {
	case strings.Contains(lowName, "airpods") || strings.Contains(lowMinor, "airpods"):
		return DeviceKindAirPods
	case strings.Contains(lowMinor, "headphone") || strings.Contains(lowMinor, "headset") || strings.Contains(lowName, "headphone") || strings.Contains(lowName, "headset"):
		if hasEarbudBatteries && strings.Contains(lowName, "airpods") {
			return DeviceKindAirPods
		}
		return DeviceKindHeadphones
	case strings.Contains(lowMinor, "mouse") || strings.Contains(lowName, "mouse"):
		return DeviceKindMouse
	case strings.Contains(lowMinor, "trackpad") || strings.Contains(lowName, "trackpad"):
		return DeviceKindTrackpad
	case strings.Contains(lowMinor, "keyboard") || strings.Contains(lowName, "keyboard"):
		return DeviceKindKeyboard
	case strings.Contains(lowMinor, "speaker") || strings.Contains(lowName, "speaker") || strings.Contains(lowName, "homepod"):
		return DeviceKindSpeaker
	case strings.Contains(lowMinor, "game") || strings.Contains(lowMinor, "controller") || strings.Contains(lowName, "controller"):
		return DeviceKindGameController
	default:
		return DeviceKindOther
	}
}

func anyString(v any) (string, bool) {
	s, ok := v.(string)
	if !ok {
		return "", false
	}
	s = strings.TrimSpace(s)
	if s == "" {
		return "", false
	}
	return s, true
}

func batteryPercent(v any) *int {
	var f float64
	switch x := v.(type) {
	case nil:
		return nil
	case float64:
		f = x
	case int:
		f = float64(x)
	case json.Number:
		parsed, err := x.Float64()
		if err != nil {
			return nil
		}
		f = parsed
	case string:
		s := strings.TrimSpace(x)
		if s == "" || s == "-" {
			return nil
		}
		s = strings.TrimSpace(strings.TrimSuffix(s, "%"))
		if s == "" {
			return nil
		}
		parsed, err := strconv.ParseFloat(s, 64)
		if err != nil {
			return nil
		}
		f = parsed
	default:
		return nil
	}
	if math.IsNaN(f) || math.IsInf(f, 0) {
		return nil
	}
	n := int(math.Round(f))
	if n < 0 || n > 100 {
		return nil
	}
	return &n
}

// ---- media (camera/mic) ioreg parsing ----

// cutIORegLine splits a `"key" = value` property line. ioreg prefixes nested
// property lines with tree guide characters (spaces and `|`), so they are
// stripped before the key is read.
func cutIORegLine(line string) (key, val string, ok bool) {
	left, right, found := strings.Cut(line, "=")
	if !found {
		return "", "", false
	}
	key = strings.Trim(strings.TrimSpace(strings.TrimLeft(left, " |")), `"`)
	val = strings.Trim(strings.TrimSpace(right), `"`)
	if key == "" {
		return "", "", false
	}
	return key, val, true
}

func parseIORegBool(val string) (bool, bool) {
	switch strings.ToLower(strings.TrimSpace(val)) {
	case "yes", "true", "1", "on":
		return true, true
	case "no", "false", "0", "off":
		return false, true
	default:
		return false, false
	}
}

// Stream direction values defined by IOAudioFamily.
const (
	audioStreamOutput = 0
	audioStreamInput  = 1
)

// audioStream is one IOAudioStream child node under an audio engine.
type audioStream struct {
	direction    int
	hasDirection bool
	// unreadable records an invalid (not 0 or 1) or contradictory direction
	// value on the stream. Anything but input or output makes the stream's
	// direction unknown; it is never rounded to output.
	unreadable bool
}

// readable reports whether the stream's direction is known to be exactly
// input (1) or output (0).
func (s audioStream) readable() bool { return s.hasDirection && !s.unreadable }

// audioEngineBlock accumulates the properties of one IOAudioEngine subtree
// (the engine node plus its IOAudioStream children).
type audioEngineBlock struct {
	state       int
	hasState    bool
	activeUsers int
	hasUsers    bool

	// streams holds the engine's IOAudioStream child nodes. Direction is
	// tracked per stream: a single stream without a readable direction makes
	// the whole engine ambiguous, because the unseen stream could be the
	// microphone.
	streams []audioStream
	// Direction evidence found in the engine's own property dictionary, for
	// registries that inline stream data instead of nesting child nodes.
	inlineInput, inlineOutput int
	inlineUnknown             bool
	// ambiguous records a child node whose class could not be read, which may
	// hide a stream.
	ambiguous bool

	clients []string
}

// streamDirections folds the block's stream evidence into input/output counts
// and reports whether every stream's direction was readable.
func (b *audioEngineBlock) streamDirections() (input, output int, allReadable bool) {
	input, output, allReadable = b.inlineInput, b.inlineOutput, !b.inlineUnknown && !b.ambiguous
	for _, s := range b.streams {
		switch {
		case !s.readable():
			allReadable = false
		case s.direction == audioStreamInput:
			input++
		case s.direction == audioStreamOutput:
			output++
		default:
			// Defence in depth: an unknown direction value is never output.
			allReadable = false
		}
	}
	return input, output, allReadable
}

// active reports whether the engine is running or has user clients attached.
func (b *audioEngineBlock) active() bool {
	return (b.hasState && b.state > 0) || (b.hasUsers && b.activeUsers > 0)
}

// measured reports whether the block exposes any activity evidence.
func (b *audioEngineBlock) measured() bool {
	return b.hasState || b.hasUsers
}

// ioregNodeIndent reports how many guide characters (spaces and '|') precede
// a `+-o` node line. Zero means a subtree root; ok is false for any other
// line.
func ioregNodeIndent(line string) (indent int, ok bool) {
	for i := 0; i < len(line); i++ {
		switch line[i] {
		case ' ', '|':
			continue
		case '+':
			return i, strings.HasPrefix(line[i:], "+-o ")
		default:
			return 0, false
		}
	}
	return 0, false
}

// ioregNodeClass returns the class name from a node line such as
// `+-o IOAudioStream  <class IOAudioStream, id 0x1000002, ...>`, or "" when
// the line carries no readable class.
func ioregNodeClass(line string) string {
	const marker = "<class "
	start := strings.Index(line, marker)
	if start < 0 {
		return ""
	}
	rest := line[start+len(marker):]
	end := strings.IndexAny(rest, ",>")
	if end < 0 {
		end = len(rest)
	}
	return strings.TrimSpace(rest[:end])
}

// parseAudioIOReg extracts microphone in-use state from
// `ioreg -r -d 2 -c IOAudioEngine`, which shows each engine together with its
// IOAudioStream children.
//
// A running audio engine is not evidence of microphone use: the same state
// is reported while audio is merely playing through speakers or headphones.
// MicInUse is therefore derived only from engines whose every stream child
// has a readable direction (exactly 0 for output or 1 for input) and which
// expose an input stream (IOAudioStreamDirection = 1) and no output stream.
// Whenever the registry cannot distinguish input from output — a stream
// without a readable direction or with a value outside {0, 1}, an engine with
// both directions or none at all, a child node whose class cannot be read —
// or an input engine exposes no activity evidence, inUse stays nil and diag
// explains why instead of asserting a value that playback would falsify.
//
// clients lists the user clients of active input engines only.
func parseAudioIOReg(data []byte) (inUse *bool, clients []string, diag string) {
	var blocks []*audioEngineBlock
	var cur *audioEngineBlock
	var stream *audioStream
	for _, raw := range strings.Split(string(data), "\n") {
		if indent, isNode := ioregNodeIndent(raw); isNode {
			stream = nil
			if indent == 0 {
				cur = &audioEngineBlock{}
				blocks = append(blocks, cur)
				continue
			}
			if cur == nil {
				continue
			}
			switch class := ioregNodeClass(raw); class {
			case "":
				cur.ambiguous = true
			case "IOAudioStream":
				cur.streams = append(cur.streams, audioStream{})
				stream = &cur.streams[len(cur.streams)-1]
			}
			continue
		}
		if cur == nil {
			continue
		}
		key, val, ok := cutIORegLine(strings.TrimSpace(raw))
		if !ok {
			continue
		}
		switch key {
		case "IOAudioEngineState":
			if n, err := strconv.Atoi(val); err == nil {
				cur.state, cur.hasState = n, true
			}
		case "IOAudioEngineNumActiveUserClients":
			if n, err := strconv.Atoi(val); err == nil {
				cur.activeUsers, cur.hasUsers = n, true
			}
		case "IOAudioStreamDirection":
			n, err := strconv.Atoi(val)
			valid := err == nil && (n == audioStreamInput || n == audioStreamOutput)
			if stream != nil {
				switch {
				case !valid:
					stream.unreadable = true
				case !stream.hasDirection:
					stream.direction, stream.hasDirection = n, true
				case stream.direction != n:
					stream.unreadable = true
				}
				continue
			}
			switch {
			case !valid:
				cur.inlineUnknown = true
			case n == audioStreamInput:
				cur.inlineInput++
			default:
				cur.inlineOutput++
			}
		case "IOUserClientCreator", "ClientName":
			if val != "" {
				cur.clients = append(cur.clients, val)
			}
		}
	}

	if len(blocks) == 0 {
		return nil, nil, "no IOAudioEngine entries in the audio registry (zero-root/TCC may be required); microphone state unknown"
	}

	var inputs []*audioEngineBlock
	hasOutputOnly, hasDuplex, hasUndirected, hasIncomplete := false, false, false, false
	for _, b := range blocks {
		input, output, allReadable := b.streamDirections()
		switch {
		case !allReadable:
			hasIncomplete = true
		case input > 0 && output == 0:
			inputs = append(inputs, b)
		case input > 0:
			hasDuplex = true
		case output > 0:
			hasOutputOnly = true
		default:
			hasUndirected = true
		}
	}

	// An active input engine is positive evidence; anything else needs every
	// possibly-input engine to be readable before false can be asserted.
	anyActive := false
	allInputsMeasured := true
	for _, b := range inputs {
		if b.active() {
			anyActive = true
			clients = append(clients, b.clients...)
		}
		if !b.measured() {
			allInputsMeasured = false
		}
	}
	if anyActive {
		v := true
		sort.Strings(clients)
		return &v, clients, ""
	}
	if !allInputsMeasured {
		return nil, nil, "input audio engine exposes no activity state; microphone state unknown"
	}
	switch {
	case hasIncomplete:
		return nil, nil, "audio engine has a stream without a readable IOAudioStreamDirection; microphone state unknown"
	case hasDuplex:
		return nil, nil, "audio engines expose both input and output streams; microphone state not distinguishable"
	case hasUndirected:
		return nil, nil, "audio registry does not expose stream direction; microphone state unknown"
	case len(inputs) > 0:
		v := false
		return &v, nil, ""
	case hasOutputOnly:
		return nil, nil, "audio registry exposes output-only engines; microphone input state not exposed"
	default:
		return nil, nil, "audio registry does not expose stream direction; microphone state unknown"
	}
}

// parseCameraIOReg extracts camera in-use state from
// `ioreg -c AppleCameraInterface`. It returns nil when no CameraInUse entry is
// present.
func parseCameraIOReg(data []byte) (inUse *bool, clients []string) {
	found := false
	anyActive := false
	for _, raw := range strings.Split(string(data), "\n") {
		key, val, ok := cutIORegLine(strings.TrimSpace(raw))
		if !ok {
			continue
		}
		if strings.EqualFold(key, "CameraInUse") {
			if active, ok := parseIORegBool(val); ok {
				found = true
				if active {
					anyActive = true
				}
			}
			continue
		}
		if key == "IOUserClientCreator" || key == "ClientName" {
			if val != "" {
				clients = append(clients, val)
			}
		}
	}
	if found {
		v := anyActive
		inUse = &v
	}
	sort.Strings(clients)
	return inUse, clients
}
