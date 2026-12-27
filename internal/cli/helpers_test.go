package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"

	"github.com/lidessen/ddup/internal/config"
	"github.com/lidessen/ddup/internal/registry"
)

type testEnv struct {
	t         *testing.T
	home      string
	xdg       string
	storePath string
	trashDir  string
	env       map[string]string
}

func newTestEnv(t *testing.T) *testEnv {
	t.Helper()
	home := t.TempDir()
	return &testEnv{
		t:         t,
		home:      home,
		xdg:       filepath.Join(home, ".config"),
		storePath: filepath.Join(home, ".ddup", "state.db"),
		trashDir:  filepath.Join(home, ".Trash"),
		env:       map[string]string{},
	}
}

func (e *testEnv) opts(args ...string) Options {
	if args == nil {
		args = []string{}
	}
	return Options{
		Args:          args,
		In:            strings.NewReader(""),
		HomeDir:       e.home,
		XDGConfigHome: e.xdg,
		StorePath:     e.storePath,
		TrashDir:      e.trashDir,
		Getenv:        func(k string) string { return e.env[k] },
		IsTTY:         func() bool { return false },
		Version:       "test",
	}
}

func (e *testEnv) configPath() string {
	return filepath.Join(e.xdg, "ddup", "config.yaml")
}

type runResult struct {
	stdout string
	stderr string
	err    error
	outBuf *bytes.Buffer
	errBuf *bytes.Buffer
}

func runCLI(t *testing.T, opts Options) runResult {
	t.Helper()
	return runCLIContext(t, context.Background(), opts)
}

func runCLIContext(t *testing.T, ctx context.Context, opts Options) runResult {
	t.Helper()
	out := &bytes.Buffer{}
	errb := &bytes.Buffer{}
	opts.Out = out
	opts.Err = errb
	if opts.In == nil {
		opts.In = strings.NewReader("")
	}
	if opts.IsTTY == nil {
		opts.IsTTY = func() bool { return false }
	}
	if opts.Version == "" {
		opts.Version = "test"
	}
	if opts.Args == nil {
		opts.Args = []string{}
	}
	err := Execute(ctx, opts)
	return runResult{
		stdout: out.String(),
		stderr: errb.String(),
		err:    err,
		outBuf: out,
		errBuf: errb,
	}
}

func decodeJSON(t *testing.T, data []byte, v any) {
	t.Helper()
	dec := json.NewDecoder(bytes.NewReader(data))
	if err := dec.Decode(v); err != nil {
		t.Fatalf("decode JSON %q: %v", string(data), err)
	}
	var extra any
	if err := dec.Decode(&extra); err != io.EOF {
		t.Fatalf("expected one JSON document, trailing decode: %v (data %q)", err, string(data))
	}
}

func parseJSON[T any](t *testing.T, s string) T {
	t.Helper()
	var v T
	decodeJSON(t, []byte(s), &v)
	return v
}

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("mkdir for %s: %v", path, err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}

func writeConfig(t *testing.T, path string, cfg *config.Config) {
	t.Helper()
	data, err := yaml.Marshal(cfg)
	if err != nil {
		t.Fatalf("marshal config: %v", err)
	}
	writeFile(t, path, string(data))
}

func newConfig() *config.Config {
	return config.DefaultConfig()
}

func fsEntry(id, name string, kind registry.Kind, category string, risk registry.Risk, target string) registry.Entry {
	return registry.Entry{
		ID:               id,
		Name:             name,
		Description:      "test fixture entry",
		Kind:             kind,
		Category:         category,
		Risk:             risk,
		EnabledByDefault: true,
		Primitive: registry.PrimitiveSpec{
			Type: registry.PrimitiveFS,
			FS: &registry.FSSpec{
				Paths:  []string{target},
				Action: "trash",
			},
		},
	}
}

// probeUpgradeEntry builds a deterministic upgrade entry whose read-only
// probe echoes one outdated package and whose run command is supplied by the
// test (e.g. touch a marker file).
func probeUpgradeEntry(id, name, category string, risk registry.Risk, runCommand string, runArgs ...string) registry.Entry {
	return registry.Entry{
		ID:               id,
		Name:             name,
		Description:      "test upgrade fixture",
		Kind:             registry.KindUpgrade,
		Category:         category,
		Risk:             risk,
		EnabledByDefault: true,
		Primitive: registry.PrimitiveSpec{
			Type: registry.PrimitiveCmd,
			Cmd: &registry.CmdSpec{
				Probe: &registry.CmdProbeSpec{
					Command:        "/bin/echo",
					Args:           []string{`{"packages":[{"name":"pkg-a","current":"1.0.0","latest":"2.0.0"}]}`},
					TimeoutSeconds: 10,
					Parser:         "json",
					JSONPath:       "packages",
					NameField:      "name",
					CurrentField:   "current",
					LatestField:    "latest",
				},
				Run: &registry.CmdRunSpec{
					Command:        runCommand,
					Args:           runArgs,
					TimeoutSeconds: 10,
				},
			},
		},
	}
}
