package primitives

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"path"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/lidessen/ddup/internal/registry"
)

const (
	maxResponseBytes              = 4 << 20
	defaultHTTPTimeout            = 15 * time.Second
	defaultReleaseCacheTTLSeconds = 900
)

// ReleaseInfo is a parsed release record from any supported feed format.
type ReleaseInfo struct {
	Version      string    `json:"version"`
	BuildVersion string    `json:"build_version,omitempty"`
	Title        string    `json:"title,omitempty"`
	Name         string    `json:"name,omitempty"`
	URL          string    `json:"url,omitempty"`
	DownloadURL  string    `json:"download_url,omitempty"`
	PublishedAt  time.Time `json:"published_at,omitempty"`
	Notes        string    `json:"notes,omitempty"`
	Format       string    `json:"format,omitempty"`
}

// ReleaseCheck compares the installed version against the latest release.
type ReleaseCheck struct {
	CurrentVersion  string
	Latest          *ReleaseInfo
	UpdateAvailable bool
	FromCache       bool
}

type httpReleasePrimitive struct {
	deps Dependencies
}

func httpReleaseSpecFor(entry registry.Entry) (*registry.HTTPReleaseSpec, error) {
	if entry.Primitive.HTTPRelease == nil || entry.Primitive.Type != registry.PrimitiveHTTPRelease {
		return nil, fmt.Errorf("%w: entry %q: missing http_release spec", ErrInvalidSpec, entry.ID)
	}
	return entry.Primitive.HTTPRelease, nil
}

func validateReleaseURL(raw string) error {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
		return fmt.Errorf("%w: http_release.url %q must be an absolute http(s) URL", ErrInvalidSpec, raw)
	}
	return nil
}

// CheckRelease fetches (or reads from the TTL cache) a release and compares it
// with currentVersion. It is safe for reuse by app.bundle and other callers.
func (p *httpReleasePrimitive) CheckRelease(ctx context.Context, spec *registry.HTTPReleaseSpec, currentVersion string) (*ReleaseCheck, error) {
	if spec == nil {
		return nil, fmt.Errorf("%w: nil http_release spec", ErrInvalidSpec)
	}
	if err := validateReleaseURL(spec.URL); err != nil {
		return nil, err
	}
	switch spec.Format {
	case "", "sparkle", "github", "json":
	default:
		return nil, fmt.Errorf("%w: unknown http_release format %q", ErrInvalidSpec, spec.Format)
	}
	info, cached, err := p.fetchRelease(ctx, spec)
	if err != nil {
		return nil, err
	}
	check := &ReleaseCheck{
		CurrentVersion: strings.TrimSpace(currentVersion),
		Latest:         info,
		FromCache:      cached,
	}
	if check.CurrentVersion != "" && info.Version != "" {
		check.UpdateAvailable = CompareVersions(info.Version, check.CurrentVersion) > 0
	}
	return check, nil
}

func releaseCacheKey(spec *registry.HTTPReleaseSpec) string {
	headerKeys := make([]string, 0, len(spec.Headers))
	for k := range spec.Headers {
		headerKeys = append(headerKeys, k)
	}
	sort.Strings(headerKeys)
	var b strings.Builder
	b.WriteString(spec.URL)
	b.WriteByte('\n')
	b.WriteString(spec.Format)
	b.WriteByte('\n')
	b.WriteString(spec.AssetPattern)
	b.WriteByte('\n')
	b.WriteString(spec.JSONVersionField)
	b.WriteByte('\n')
	for _, k := range headerKeys {
		b.WriteString(k)
		b.WriteByte(':')
		b.WriteString(spec.Headers[k])
		b.WriteByte('\n')
	}
	sum := sha256.Sum256([]byte(b.String()))
	return "http.release:" + hex.EncodeToString(sum[:])
}

func (p *httpReleasePrimitive) fetchRelease(ctx context.Context, spec *registry.HTTPReleaseSpec) (*ReleaseInfo, bool, error) {
	ttl := time.Duration(defaultReleaseCacheTTLSeconds) * time.Second
	if spec.CacheTTLSeconds > 0 {
		ttl = time.Duration(spec.CacheTTLSeconds) * time.Second
	}
	key := releaseCacheKey(spec)
	if p.deps.Store != nil {
		if entry, err := p.deps.Store.GetScanCache(ctx, key); err == nil {
			var info ReleaseInfo
			if uerr := json.Unmarshal(entry.Payload, &info); uerr == nil && info.Version != "" {
				return &info, true, nil
			}
		}
	}
	body, err := p.httpGet(ctx, spec)
	if err != nil {
		return nil, false, err
	}
	info, err := parseRelease(body, spec)
	if err != nil {
		return nil, false, err
	}
	if p.deps.Store != nil {
		if payload, merr := json.Marshal(info); merr == nil {
			_ = p.deps.Store.PutScanCache(ctx, key, payload, ttl)
		}
	}
	return info, false, nil
}

func (p *httpReleasePrimitive) httpGet(ctx context.Context, spec *registry.HTTPReleaseSpec) ([]byte, error) {
	tctx, cancel := withTimeout(ctx, spec.TimeoutSeconds, defaultHTTPTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(tctx, http.MethodGet, spec.URL, nil)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrFetchFailed, err)
	}
	req.Header.Set("User-Agent", "ddup")
	for k, v := range spec.Headers {
		req.Header.Set(k, v)
	}
	client := p.deps.HTTPClient
	if client == nil {
		client = &http.Client{}
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("%w: GET %s: %w", ErrFetchFailed, spec.URL, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
		return nil, fmt.Errorf("%w: GET %s: unexpected status %s", ErrFetchFailed, spec.URL, resp.Status)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes+1))
	if err != nil {
		return nil, fmt.Errorf("%w: GET %s: read body: %w", ErrFetchFailed, spec.URL, err)
	}
	if len(body) > maxResponseBytes {
		return nil, fmt.Errorf("%w: GET %s exceeds %d bytes", ErrResponseTooLarge, spec.URL, maxResponseBytes)
	}
	return body, nil
}

func parseRelease(body []byte, spec *registry.HTTPReleaseSpec) (*ReleaseInfo, error) {
	format := spec.Format
	if format == "" {
		format = detectReleaseFormat(body)
	}
	var (
		info *ReleaseInfo
		err  error
	)
	switch format {
	case "sparkle":
		info, err = parseSparkleAppcast(body)
	case "github":
		info, err = parseGitHubReleases(body, spec.AssetPattern)
	case "json":
		info, err = parseJSONRelease(body, spec.JSONVersionField)
	default:
		return nil, fmt.Errorf("%w: unknown http_release format %q", ErrInvalidSpec, format)
	}
	if err != nil {
		return nil, err
	}
	if info == nil || info.Version == "" {
		return nil, fmt.Errorf("%w: no release version found", ErrNoMatchingRelease)
	}
	if info.URL == "" {
		info.URL = spec.URL
	}
	info.Format = format
	return info, nil
}

func detectReleaseFormat(body []byte) string {
	trimmed := bytes.TrimSpace(bytes.TrimPrefix(body, []byte("\xef\xbb\xbf")))
	if len(trimmed) == 0 {
		return "json"
	}
	switch trimmed[0] {
	case '<':
		return "sparkle"
	case '{', '[':
		if v, err := decodeJSONValue(trimmed); err == nil && looksLikeGitHubRelease(v) {
			return "github"
		}
		return "json"
	}
	head := trimmed
	if len(head) > 512 {
		head = head[:512]
	}
	if bytes.Contains(bytes.ToLower(head), []byte("<rss")) || bytes.Contains(bytes.ToLower(head), []byte("<!doctype")) {
		return "sparkle"
	}
	return "json"
}

func looksLikeGitHubRelease(v any) bool {
	switch tv := v.(type) {
	case map[string]any:
		_, ok := tv["tag_name"]
		return ok
	case []any:
		if len(tv) == 0 {
			return false
		}
		if m, ok := tv[0].(map[string]any); ok {
			_, has := m["tag_name"]
			return has
		}
	}
	return false
}

// --- Sparkle Appcast ---

type sparkleEntry struct {
	childShort  string
	childBuild  string
	attrShort   string
	attrBuild   string
	Title       string
	Link        string
	DownloadURL string
	PubDate     string
	Notes       string
}

func parseSparkleAppcast(data []byte) (*ReleaseInfo, error) {
	dec := xml.NewDecoder(bytes.NewReader(data))
	var candidates []sparkleEntry
	var cur *sparkleEntry
	var stack []string
	for {
		tok, err := dec.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("%w: sparkle xml: %v", ErrParseFailed, err)
		}
		switch t := tok.(type) {
		case xml.StartElement:
			local := t.Name.Local
			if local == "item" || local == "entry" {
				cur = &sparkleEntry{}
				stack = stack[:0]
				continue
			}
			if cur == nil {
				continue
			}
			stack = append(stack, local)
			switch local {
			case "enclosure":
				for _, a := range t.Attr {
					switch a.Name.Local {
					case "url":
						if cur.DownloadURL == "" {
							cur.DownloadURL = a.Value
						}
					case "shortVersionString":
						cur.attrShort = a.Value
					case "version":
						cur.attrBuild = a.Value
					}
				}
			case "link":
				for _, a := range t.Attr {
					if a.Name.Local == "href" && a.Value != "" && cur.Link == "" {
						cur.Link = a.Value
					}
				}
			}
		case xml.CharData:
			if cur == nil || len(stack) == 0 {
				continue
			}
			text := string(t)
			switch stack[len(stack)-1] {
			case "shortVersionString":
				cur.childShort += text
			case "version":
				cur.childBuild += text
			case "title":
				cur.Title += text
			case "link":
				cur.Link += text
			case "description", "summary":
				cur.Notes += text
			case "pubDate", "updated":
				cur.PubDate += text
			}
		case xml.EndElement:
			local := t.Name.Local
			if local == "item" || local == "entry" {
				if cur != nil {
					candidates = append(candidates, *cur)
					cur = nil
				}
				stack = stack[:0]
				continue
			}
			if cur != nil && len(stack) > 0 {
				stack = stack[:len(stack)-1]
			}
		}
	}

	var best *ReleaseInfo
	for _, c := range candidates {
		short := strings.TrimSpace(firstNonEmpty(c.childShort, c.attrShort))
		build := strings.TrimSpace(firstNonEmpty(c.childBuild, c.attrBuild))
		version := short
		if version == "" {
			version = build
		}
		if version == "" {
			continue
		}
		info := &ReleaseInfo{
			Version:      version,
			BuildVersion: build,
			Title:        strings.TrimSpace(c.Title),
			URL:          strings.TrimSpace(c.Link),
			DownloadURL:  strings.TrimSpace(c.DownloadURL),
			PublishedAt:  parseReleaseDate(c.PubDate),
			Notes:        strings.TrimSpace(c.Notes),
		}
		if best == nil || CompareVersions(info.Version, best.Version) > 0 {
			best = info
		}
	}
	if best == nil {
		return nil, fmt.Errorf("%w: sparkle feed contains no versioned items", ErrNoMatchingRelease)
	}
	return best, nil
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}

func parseReleaseDate(s string) time.Time {
	s = strings.TrimSpace(s)
	if s == "" {
		return time.Time{}
	}
	layouts := []string{
		time.RFC1123Z,
		time.RFC1123,
		time.RFC822Z,
		time.RFC822,
		time.RFC3339,
		"Mon, 2 Jan 2006 15:04:05 -0700",
		"Mon, 2 Jan 2006 15:04:05 MST",
	}
	for _, layout := range layouts {
		if t, err := time.Parse(layout, s); err == nil {
			return t.UTC()
		}
	}
	return time.Time{}
}

// --- GitHub Releases ---

func parseGitHubReleases(data []byte, assetPattern string) (*ReleaseInfo, error) {
	if assetPattern != "" {
		if _, err := path.Match(assetPattern, ""); err != nil {
			return nil, fmt.Errorf("%w: invalid asset_pattern %q: %v", ErrInvalidSpec, assetPattern, err)
		}
	}
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 {
		return nil, fmt.Errorf("%w: empty GitHub release body", ErrParseFailed)
	}
	root, err := decodeJSONValue(trimmed)
	if err != nil {
		return nil, fmt.Errorf("%w: github json: %v", ErrParseFailed, err)
	}
	var list []any
	switch tv := root.(type) {
	case map[string]any:
		list = []any{tv}
	case []any:
		list = tv
	default:
		return nil, fmt.Errorf("%w: GitHub release JSON must be an object or array", ErrParseFailed)
	}

	var best *ReleaseInfo
	for _, elem := range list {
		m, ok := elem.(map[string]any)
		if !ok {
			continue
		}
		if draft, _ := m["draft"].(bool); draft {
			continue
		}
		if prerelease, _ := m["prerelease"].(bool); prerelease {
			continue
		}
		version := valueToString(m["tag_name"])
		if version == "" {
			version = valueToString(m["name"])
		}
		if version == "" {
			continue
		}
		assetName, assetURL := "", ""
		if assetPattern != "" {
			if assets, ok := m["assets"].([]any); ok {
				for _, raw := range assets {
					am, ok := raw.(map[string]any)
					if !ok {
						continue
					}
					name := valueToString(am["name"])
					matched, merr := path.Match(assetPattern, name)
					if merr != nil {
						return nil, fmt.Errorf("%w: invalid asset_pattern %q: %v", ErrInvalidSpec, assetPattern, merr)
					}
					if matched {
						assetName = name
						assetURL = valueToString(am["browser_download_url"])
						break
					}
				}
			}
			if assetURL == "" {
				continue
			}
		}
		info := &ReleaseInfo{
			Version:     version,
			Name:        assetName,
			Title:       valueToString(m["name"]),
			URL:         valueToString(m["html_url"]),
			DownloadURL: assetURL,
			PublishedAt: parseReleaseDate(valueToString(m["published_at"])),
			Notes:       strings.TrimSpace(valueToString(m["body"])),
		}
		if best == nil || CompareVersions(info.Version, best.Version) > 0 {
			best = info
		}
	}
	if best == nil {
		if assetPattern != "" {
			return nil, fmt.Errorf("%w: no non-draft, non-prerelease release with asset matching %q", ErrNoMatchingRelease, assetPattern)
		}
		return nil, fmt.Errorf("%w: no non-draft, non-prerelease release found", ErrNoMatchingRelease)
	}
	return best, nil
}

// --- generic JSON ---

func parseJSONRelease(data []byte, field string) (*ReleaseInfo, error) {
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 {
		return nil, fmt.Errorf("%w: empty JSON body", ErrParseFailed)
	}
	root, err := decodeJSONValue(trimmed)
	if err != nil {
		return nil, fmt.Errorf("%w: json: %v", ErrParseFailed, err)
	}
	var fields []string
	if strings.TrimSpace(field) != "" {
		fields = []string{normalizeJSONPath(field)}
	} else {
		fields = []string{"version", "latest_version", "latest"}
	}
	for _, f := range fields {
		v, ok := lookupJSONPath(root, f)
		if !ok {
			continue
		}
		if s := valueToString(v); s != "" {
			return &ReleaseInfo{Version: s}, nil
		}
	}
	if field != "" {
		return nil, fmt.Errorf("%w: json_version_field %q not found", ErrParseFailed, field)
	}
	return nil, fmt.Errorf("%w: no version field found in JSON response", ErrParseFailed)
}

// --- version comparison ---

type versionToken struct {
	numeric bool
	value   string
}

// CompareVersions compares two version strings, returning -1, 0, or 1.
// It handles semver prerelease/build suffixes as well as dotted numeric
// versions ("2024.1", "v1.2.3", "3.0.0-beta.1") without requiring a v prefix.
func CompareVersions(a, b string) int {
	ta := versionTokens(a)
	tb := versionTokens(b)
	if len(ta) == 0 && len(tb) == 0 {
		return 0
	}
	if len(ta) == 0 {
		return -1
	}
	if len(tb) == 0 {
		return 1
	}
	for i := 0; i < len(ta) && i < len(tb); i++ {
		if c := compareVersionToken(ta[i], tb[i]); c != 0 {
			return c
		}
	}
	if len(ta) == len(tb) {
		return 0
	}
	if len(ta) > len(tb) {
		extra := ta[len(tb):]
		if allZeroNumeric(extra) {
			return 0
		}
		if extra[0].numeric {
			return 1
		}
		return -1
	}
	extra := tb[len(ta):]
	if allZeroNumeric(extra) {
		return 0
	}
	if extra[0].numeric {
		return -1
	}
	return 1
}

func allZeroNumeric(tokens []versionToken) bool {
	for _, t := range tokens {
		if !t.numeric || strings.TrimLeft(t.value, "0") != "" {
			return false
		}
	}
	return len(tokens) > 0
}

func versionTokens(s string) []versionToken {
	s = strings.TrimSpace(s)
	s = strings.TrimPrefix(strings.TrimPrefix(s, "v"), "V")
	if i := strings.IndexByte(s, '+'); i >= 0 {
		s = s[:i]
	}
	var out []versionToken
	var cur strings.Builder
	curNumeric := false
	flush := func() {
		if cur.Len() > 0 {
			out = append(out, versionToken{numeric: curNumeric, value: cur.String()})
			cur.Reset()
		}
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case c >= '0' && c <= '9':
			if cur.Len() > 0 && !curNumeric {
				flush()
			}
			curNumeric = true
			cur.WriteByte(c)
		case (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z'):
			if cur.Len() > 0 && curNumeric {
				flush()
			}
			curNumeric = false
			cur.WriteByte(c)
		default:
			flush()
		}
	}
	flush()
	return out
}

func compareVersionToken(a, b versionToken) int {
	if a.numeric && b.numeric {
		an := strings.TrimLeft(a.value, "0")
		bn := strings.TrimLeft(b.value, "0")
		if an == "" {
			an = "0"
		}
		if bn == "" {
			bn = "0"
		}
		if len(an) != len(bn) {
			if len(an) < len(bn) {
				return -1
			}
			return 1
		}
		return strings.Compare(an, bn)
	}
	if a.numeric != b.numeric {
		if a.numeric {
			return -1
		}
		return 1
	}
	return strings.Compare(strings.ToLower(a.value), strings.ToLower(b.value))
}

// --- Scan / Execute ---

func (p *httpReleasePrimitive) currentVersion(ctx context.Context, spec *registry.HTTPReleaseSpec) (string, error) {
	if strings.TrimSpace(spec.VersionCommand) == "" {
		return "", nil
	}
	tokens, err := tokenizeCommandLine(spec.VersionCommand)
	if err != nil {
		return "", fmt.Errorf("version_command: %w", err)
	}
	args := append(append([]string(nil), tokens[1:]...), spec.CurrentVersionArgs...)
	if err := validateNoShell(tokens[0], args); err != nil {
		return "", err
	}
	tctx, cancel := withTimeout(ctx, spec.TimeoutSeconds, defaultHTTPTimeout)
	defer cancel()
	out, runErr := runDirect(tctx, p.deps.ExecRunner, Command{Name: tokens[0], Args: args})
	if runErr != nil {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		if errors.Is(runErr, context.DeadlineExceeded) || errors.Is(tctx.Err(), context.DeadlineExceeded) {
			return "", errors.New("version command timed out")
		}
		return "", fmt.Errorf("version command failed: %s", commandErrorDetail(runErr, out))
	}
	text := strings.TrimSpace(string(out.Stdout))
	if text == "" {
		text = strings.TrimSpace(string(out.Stderr))
	}
	if spec.CurrentVersionRegex != "" {
		re, err := regexp.Compile(spec.CurrentVersionRegex)
		if err != nil {
			return "", fmt.Errorf("current_version_regex: %w", err)
		}
		m := re.FindStringSubmatch(text)
		if m == nil {
			return "", fmt.Errorf("current_version_regex %q did not match version command output", spec.CurrentVersionRegex)
		}
		for i := 1; i < len(m); i++ {
			if v := strings.TrimSpace(m[i]); v != "" {
				return v, nil
			}
		}
		return strings.TrimSpace(m[0]), nil
	}
	if versions := findSemverMatches(text); len(versions) > 0 {
		return versions[0], nil
	}
	if text != "" {
		line, _, _ := strings.Cut(text, "\n")
		if line = strings.TrimSpace(line); line != "" {
			return line, nil
		}
	}
	return "", errors.New("version command output contained no version")
}

func releaseErrorDiagnostic(spec *registry.HTTPReleaseSpec, err error) Diagnostic {
	target := ""
	if spec != nil {
		target = spec.URL
	}
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		return Diagnostic{Level: LevelError, Code: CodeTimeout, Message: err.Error(), Target: target}
	case errors.Is(err, ErrResponseTooLarge):
		return Diagnostic{Level: LevelError, Code: CodeHTTPTooLarge, Message: err.Error(), Target: target}
	case errors.Is(err, ErrParseFailed), errors.Is(err, ErrNoMatchingRelease), errors.Is(err, ErrInvalidSpec):
		return Diagnostic{Level: LevelError, Code: CodeParseFailed, Message: err.Error(), Target: target}
	default:
		return Diagnostic{Level: LevelError, Code: CodeHTTPFailed, Message: err.Error(), Target: target}
	}
}

// Scan checks the configured release feed and reports an upgrade item when a
// newer version is available (or when no installed version probe is set).
func (p *httpReleasePrimitive) Scan(ctx context.Context, entry registry.Entry) (*ScanResult, error) {
	spec, err := httpReleaseSpecFor(entry)
	if err != nil {
		return nil, err
	}
	res := &ScanResult{EntryID: entry.ID}
	addDiag := func(d Diagnostic) { res.Diagnostics = append(res.Diagnostics, d) }

	current, verErr := p.currentVersion(ctx, spec)
	if verErr != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if errors.Is(verErr, ErrShellExecution) || errors.Is(verErr, ErrInvalidSpec) {
			return nil, verErr
		}
		addDiag(Diagnostic{Level: LevelWarn, Code: CodeVersionProbe, Message: verErr.Error(), Target: spec.VersionCommand})
	}

	check, err := p.CheckRelease(ctx, spec, current)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		diag := releaseErrorDiagnostic(spec, err)
		addDiag(diag)
		res.Skipped = true
		res.SkipReason = diag.Message
		return res, nil
	}
	latest := check.Latest
	if latest == nil || latest.Version == "" {
		return res, nil
	}
	if check.CurrentVersion != "" && !check.UpdateAvailable {
		return res, nil
	}

	metadata := map[string]string{
		"current_version": check.CurrentVersion,
		"latest_version":  latest.Version,
		"format":          latest.Format,
		"cached":          boolStr(check.FromCache),
	}
	if check.CurrentVersion == "" {
		metadata["update_available"] = "unknown"
	} else {
		metadata["update_available"] = boolStr(check.UpdateAvailable)
	}
	if latest.BuildVersion != "" {
		metadata["build_version"] = latest.BuildVersion
	}
	if latest.Name != "" {
		metadata["asset_name"] = latest.Name
	}
	if latest.URL != "" {
		metadata["release_url"] = latest.URL
	}
	if latest.DownloadURL != "" {
		metadata["download_url"] = latest.DownloadURL
	} else if latest.URL != "" {
		metadata["download_url"] = latest.URL
	}
	if spec.ChecksumURL != "" {
		metadata["checksum_url"] = spec.ChecksumURL
	}
	if spec.InstallPath != "" {
		metadata["install_path"] = spec.InstallPath
	}
	reason := "latest release"
	if check.UpdateAvailable {
		reason = "update available"
	}
	target := spec.InstallPath
	if target == "" {
		target = spec.URL
	}
	res.Items = []Item{{
		ID:             entry.ID,
		Title:          entry.Name,
		Target:         target,
		Kind:           entry.Kind,
		CurrentVersion: check.CurrentVersion,
		LatestVersion:  latest.Version,
		Reason:         reason,
		Metadata:       metadata,
	}}
	res.TotalBytes = totalItemBytes(res.Items)
	return res, nil
}

// Execute never installs binaries or mutates InstallPath. It reports structured
// dry-run or skipped results carrying the release/download metadata.
func (p *httpReleasePrimitive) Execute(ctx context.Context, entry registry.Entry, items []Item, opts ExecuteOptions) (*ExecuteResult, error) {
	if _, err := httpReleaseSpecFor(entry); err != nil {
		return nil, err
	}
	res := &ExecuteResult{EntryID: entry.ID}
	addDiag := func(d Diagnostic) { res.Diagnostics = append(res.Diagnostics, d) }
	for _, it := range items {
		if err := ctx.Err(); err != nil {
			// Completed results are never discarded on cancellation.
			return res, err
		}
		if len(opts.SelectedItemIDs) > 0 && !opts.SelectedItemIDs[it.ID] {
			res.Results = append(res.Results, skippedResult(it, ActionUpgrade))
			continue
		}
		r := ItemResult{Item: it, Action: ActionUpgrade}
		latest := it.LatestVersion
		download := ""
		if it.Metadata != nil {
			if latest == "" {
				latest = it.Metadata["latest_version"]
			}
			download = it.Metadata["download_url"]
			if download == "" {
				download = it.Metadata["release_url"]
			}
		}
		msg := it.Title
		if latest != "" {
			msg += ": latest version " + latest
		}
		if download != "" {
			msg += "; download " + download
		}
		if opts.DryRun {
			r.Status = StatusDryRun
			r.Output = msg
			res.Results = append(res.Results, r)
			continue
		}
		r.Status = StatusSkipped
		r.Output = msg + "; automatic installation is not performed by http.release"
		addDiag(Diagnostic{Level: LevelInfo, Code: CodeManualInstall, Message: r.Output, Target: it.Target})
		res.Results = append(res.Results, r)
	}
	return res, nil
}
