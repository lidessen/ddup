package primitives

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/lidessen/ddup/internal/registry"
)

func TestCmdScanJSONArrayNestedFields(t *testing.T) {
	runner := &fakeRunner{run: func(ctx context.Context, cmd Command) (ExecOutput, error) {
		return ExecOutput{Stdout: []byte(`{"formulas":[
			{"name":"git","installed_versions":["2.40.0"],"current_version":"2.43.0"},
			{"name":"jq","installed_versions":["1.6"],"current_version":"1.7"}
		]}`)}, nil
	}}
	set, _, _ := newTestSet(t, withRunner(runner))
	entry := cmdEntry("brew-formulae", "Homebrew Formulae", &registry.CmdSpec{
		Probe: &registry.CmdProbeSpec{
			Command:        "brew",
			Args:           []string{"outdated", "--formula", "--json=v2"},
			TimeoutSeconds: 5,
			Parser:         "json",
			JSONPath:       "formulas",
			NameField:      "name",
			CurrentField:   "installed_versions",
			LatestField:    "current_version",
		},
	})
	res, err := set.cmd.Scan(context.Background(), entry)
	if err != nil {
		t.Fatalf("Scan: %v", err)
	}
	if len(res.Items) != 2 {
		t.Fatalf("items = %+v, want 2", res.Items)
	}
	git, ok := itemByID(res.Items, "git")
	if !ok {
		t.Fatalf("missing git item: %+v", res.Items)
	}
	if git.CurrentVersion != "2.40.0" || git.LatestVersion != "2.43.0" {
		t.Errorf("git versions = %q -> %q", git.CurrentVersion, git.LatestVersion)
	}
	if git.Reason != "update available" {
		t.Errorf("git Reason = %q", git.Reason)
	}
	if git.Metadata["current_version"] != "2.40.0" || git.Metadata["latest_version"] != "2.43.0" {
		t.Errorf("git metadata = %+v", git.Metadata)
	}
	if _, ok := itemByID(res.Items, "jq"); !ok {
		t.Errorf("missing jq item: %+v", res.Items)
	}

	calls := runner.Calls()
	if len(calls) != 1 || calls[0].Name != "brew" || strings.Join(calls[0].Args, " ") != "outdated --formula --json=v2" {
		t.Errorf("calls = %+v", calls)
	}
}

func TestCmdScanJSONPathDollarPrefix(t *testing.T) {
	runner := &fakeRunner{run: func(ctx context.Context, cmd Command) (ExecOutput, error) {
		return ExecOutput{Stdout: []byte(`{"items":[{"name":"x","current":"1.0.0","latest":"2.0.0"}]}`)}, nil
	}}
	set, _, _ := newTestSet(t, withRunner(runner))
	entry := cmdEntry("item", "Item", &registry.CmdSpec{
		Probe: &registry.CmdProbeSpec{
			Command:      "tool",
			Parser:       "json",
			JSONPath:     "$.items",
			NameField:    "name",
			CurrentField: "current",
			LatestField:  "latest",
		},
	})
	res, err := set.cmd.Scan(context.Background(), entry)
	if err != nil {
		t.Fatalf("Scan: %v", err)
	}
	if len(res.Items) != 1 || res.Items[0].ID != "x" || res.Items[0].LatestVersion != "2.0.0" {
		t.Fatalf("items = %+v", res.Items)
	}
}

func TestCmdScanJSONObjectMapAndAllowNonZeroExit(t *testing.T) {
	runner := &fakeRunner{run: func(ctx context.Context, cmd Command) (ExecOutput, error) {
		return ExecOutput{Stdout: []byte(`{"eslint":{"current":"8.0.0","latest":"9.0.0"},"typescript":{"current":"5.0.0","latest":"5.4.0"}}`)}, exitErr(1, "", "")
	}}
	set, _, _ := newTestSet(t, withRunner(runner))
	entry := cmdEntry("npm-global", "npm Global Packages", &registry.CmdSpec{
		Probe: &registry.CmdProbeSpec{
			Command:          "npm",
			Args:             []string{"outdated", "-g", "--json"},
			Parser:           "json",
			NameField:        "name",
			CurrentField:     "current",
			LatestField:      "latest",
			AllowNonZeroExit: true,
		},
	})
	res, err := set.cmd.Scan(context.Background(), entry)
	if err != nil {
		t.Fatalf("Scan: %v", err)
	}
	if res.Skipped {
		t.Fatalf("scan skipped: %s", res.SkipReason)
	}
	if len(res.Items) != 2 {
		t.Fatalf("items = %+v, want 2", res.Items)
	}
	eslint, ok := itemByID(res.Items, "eslint")
	if !ok || eslint.CurrentVersion != "8.0.0" || eslint.LatestVersion != "9.0.0" {
		t.Errorf("eslint item = %+v ok=%v", eslint, ok)
	}
	if len(res.Diagnostics) != 0 {
		t.Errorf("diagnostics = %+v, want none", res.Diagnostics)
	}
}

func TestCmdScanJSONNestedMapAndNDJSON(t *testing.T) {
	t.Run("nested map", func(t *testing.T) {
		runner := &fakeRunner{run: func(ctx context.Context, cmd Command) (ExecOutput, error) {
			return ExecOutput{Stdout: []byte(`{"venvs":{"black":{"current_version":"23.1.0","latest_version":"24.1.0"}}}`)}, nil
		}}
		set, _, _ := newTestSet(t, withRunner(runner))
		entry := cmdEntry("pipx-packages", "pipx Packages", &registry.CmdSpec{
			Probe: &registry.CmdProbeSpec{
				Command:      "pipx",
				Args:         []string{"list", "--json"},
				Parser:       "json",
				JSONPath:     "venvs",
				NameField:    "name",
				CurrentField: "current_version",
				LatestField:  "latest_version",
			},
		})
		res, err := set.cmd.Scan(context.Background(), entry)
		if err != nil {
			t.Fatalf("Scan: %v", err)
		}
		if len(res.Items) != 1 {
			t.Fatalf("items = %+v", res.Items)
		}
		it := res.Items[0]
		if it.ID != "black" || it.CurrentVersion != "23.1.0" || it.LatestVersion != "24.1.0" {
			t.Errorf("item = %+v", it)
		}
	})

	t.Run("ndjson", func(t *testing.T) {
		runner := &fakeRunner{run: func(ctx context.Context, cmd Command) (ExecOutput, error) {
			return ExecOutput{Stdout: []byte("{\"ID\":\"abc123\",\"Repository\":\"<none>\",\"Size\":\"12.5MB\"}\n{\"ID\":\"def456\",\"Repository\":\"<none>\",\"Size\":\"1GB\"}\n")}, nil
		}}
		set, _, _ := newTestSet(t, withRunner(runner))
		entry := cmdEntry("docker-dangling-images", "Docker Dangling Images", &registry.CmdSpec{
			Probe: &registry.CmdProbeSpec{
				Command: "docker",
				Args:    []string{"images", "-f", "dangling=true", "--format", "{{json .}}"},
				Parser:  "json",
			},
		})
		res, err := set.cmd.Scan(context.Background(), entry)
		if err != nil {
			t.Fatalf("Scan: %v", err)
		}
		if len(res.Items) != 2 {
			t.Fatalf("items = %+v", res.Items)
		}
		abc, ok := itemByID(res.Items, "abc123")
		if !ok {
			t.Fatalf("missing abc123: %+v", res.Items)
		}
		if abc.Bytes != 12_500_000 {
			t.Errorf("abc123 Bytes = %d, want 12500000", abc.Bytes)
		}
		def, ok := itemByID(res.Items, "def456")
		if !ok || def.Bytes != 1_000_000_000 {
			t.Errorf("def456 = %+v ok=%v", def, ok)
		}
	})
}

func TestCmdScanLinesParser(t *testing.T) {
	t.Run("pattern with named groups", func(t *testing.T) {
		runner := &fakeRunner{run: func(ctx context.Context, cmd Command) (ExecOutput, error) {
			return ExecOutput{Stdout: []byte("pkg-a 1.0.0 1.2.0\nnot a package line\npkg-b 2.0.0 2.1.0\n")}, nil
		}}
		set, _, _ := newTestSet(t, withRunner(runner))
		entry := cmdEntry("mise-tools", "mise Tools", &registry.CmdSpec{
			Probe: &registry.CmdProbeSpec{
				Command:      "mise",
				Args:         []string{"outdated"},
				Parser:       "lines",
				Pattern:      `^(?P<name>\S+)\s+(?P<current>\S+)\s+(?P<latest>\S+)$`,
				NameField:    "name",
				CurrentField: "current",
				LatestField:  "latest",
			},
		})
		res, err := set.cmd.Scan(context.Background(), entry)
		if err != nil {
			t.Fatalf("Scan: %v", err)
		}
		if len(res.Items) != 2 {
			t.Fatalf("items = %+v", res.Items)
		}
		a, _ := itemByID(res.Items, "pkg-a")
		if a.CurrentVersion != "1.0.0" || a.LatestVersion != "1.2.0" {
			t.Errorf("pkg-a = %+v", a)
		}
		if _, ok := itemByID(res.Items, "pkg-b"); !ok {
			t.Errorf("missing pkg-b: %+v", res.Items)
		}
	})

	t.Run("plain lines", func(t *testing.T) {
		runner := &fakeRunner{run: func(ctx context.Context, cmd Command) (ExecOutput, error) {
			return ExecOutput{Stdout: []byte("alpha\n\nbeta\n")}, nil
		}}
		set, _, _ := newTestSet(t, withRunner(runner))
		entry := cmdEntry("lines", "Lines", &registry.CmdSpec{
			Probe: &registry.CmdProbeSpec{Command: "tool", Parser: "lines"},
		})
		res, err := set.cmd.Scan(context.Background(), entry)
		if err != nil {
			t.Fatalf("Scan: %v", err)
		}
		if len(res.Items) != 2 || res.Items[0].ID != "alpha" || res.Items[1].ID != "beta" {
			t.Fatalf("items = %+v", res.Items)
		}
	})
}

func TestCmdScanRegexParser(t *testing.T) {
	t.Run("named groups", func(t *testing.T) {
		runner := &fakeRunner{run: func(ctx context.Context, cmd Command) (ExecOutput, error) {
			return ExecOutput{Stdout: []byte("Xcode (14.2) -> 15.0\nWhatsApp (2.2326) -> 2.24.1\nignored line\n")}, nil
		}}
		set, _, _ := newTestSet(t, withRunner(runner))
		entry := cmdEntry("mas-apps", "Mac App Store Apps", &registry.CmdSpec{
			Probe: &registry.CmdProbeSpec{
				Command:      "mas",
				Args:         []string{"outdated"},
				Parser:       "regex",
				Pattern:      `^(?P<name>.+?)\s+\(?(?P<current>[0-9][^)\s]*)\)?\s+->\s+(?P<latest>\S+)$`,
				NameField:    "name",
				CurrentField: "current",
				LatestField:  "latest",
			},
		})
		res, err := set.cmd.Scan(context.Background(), entry)
		if err != nil {
			t.Fatalf("Scan: %v", err)
		}
		if len(res.Items) != 2 {
			t.Fatalf("items = %+v", res.Items)
		}
		xcode, ok := itemByID(res.Items, "Xcode")
		if !ok || xcode.CurrentVersion != "14.2" || xcode.LatestVersion != "15.0" {
			t.Errorf("Xcode item = %+v ok=%v", xcode, ok)
		}
	})

	t.Run("positional submatches", func(t *testing.T) {
		runner := &fakeRunner{run: func(ctx context.Context, cmd Command) (ExecOutput, error) {
			return ExecOutput{Stdout: []byte("toolA 1.0.0 1.1.0\n")}, nil
		}}
		set, _, _ := newTestSet(t, withRunner(runner))
		entry := cmdEntry("pos", "Positional", &registry.CmdSpec{
			Probe: &registry.CmdProbeSpec{Command: "tool", Parser: "regex", Pattern: `^(\S+)\s+(\S+)\s+(\S+)$`},
		})
		res, err := set.cmd.Scan(context.Background(), entry)
		if err != nil {
			t.Fatalf("Scan: %v", err)
		}
		if len(res.Items) != 1 {
			t.Fatalf("items = %+v", res.Items)
		}
		it := res.Items[0]
		if it.ID != "toolA" || it.CurrentVersion != "1.0.0" || it.LatestVersion != "1.1.0" {
			t.Errorf("item = %+v", it)
		}
	})

	t.Run("multiline mode", func(t *testing.T) {
		runner := &fakeRunner{run: func(ctx context.Context, cmd Command) (ExecOutput, error) {
			return ExecOutput{Stdout: []byte("a 1\nb 2\n")}, nil
		}}
		set, _, _ := newTestSet(t, withRunner(runner))
		entry := cmdEntry("multi", "Multi", &registry.CmdSpec{
			Probe: &registry.CmdProbeSpec{Command: "tool", Parser: "regex", Pattern: `(?m)^(\S+)\s+(\S+)$`},
		})
		res, err := set.cmd.Scan(context.Background(), entry)
		if err != nil {
			t.Fatalf("Scan: %v", err)
		}
		if len(res.Items) != 2 || res.Items[0].ID != "a" || res.Items[0].CurrentVersion != "1" {
			t.Fatalf("items = %+v", res.Items)
		}
	})
}

func TestCmdScanSemverParser(t *testing.T) {
	t.Run("default regex", func(t *testing.T) {
		runner := &fakeRunner{run: func(ctx context.Context, cmd Command) (ExecOutput, error) {
			return ExecOutput{Stdout: []byte("claude 2.1.353 (Claude Code)\n")}, nil
		}}
		set, _, _ := newTestSet(t, withRunner(runner))
		entry := cmdEntry("claude-cli", "Claude Code CLI", &registry.CmdSpec{
			Probe: &registry.CmdProbeSpec{Command: "claude", Args: []string{"--version"}, Parser: "semver"},
		})
		res, err := set.cmd.Scan(context.Background(), entry)
		if err != nil {
			t.Fatalf("Scan: %v", err)
		}
		if len(res.Items) != 1 {
			t.Fatalf("items = %+v", res.Items)
		}
		it := res.Items[0]
		if it.CurrentVersion != "2.1.353" || it.Title != "Claude Code CLI" {
			t.Errorf("item = %+v", it)
		}
	})

	t.Run("pattern extracted", func(t *testing.T) {
		runner := &fakeRunner{run: func(ctx context.Context, cmd Command) (ExecOutput, error) {
			return ExecOutput{Stdout: []byte("notes\nVersion: v1.4.2\n")}, nil
		}}
		set, _, _ := newTestSet(t, withRunner(runner))
		entry := cmdEntry("tool", "Tool", &registry.CmdSpec{
			Probe: &registry.CmdProbeSpec{Command: "tool", Parser: "semver", Pattern: `(?m)^Version:\s+(v\d+\.\d+\.\d+)$`},
		})
		res, err := set.cmd.Scan(context.Background(), entry)
		if err != nil {
			t.Fatalf("Scan: %v", err)
		}
		if len(res.Items) != 1 || res.Items[0].CurrentVersion != "1.4.2" {
			t.Fatalf("items = %+v", res.Items)
		}
	})
}

func TestCmdScanNonZeroExitWithoutAllow(t *testing.T) {
	runner := &fakeRunner{run: func(ctx context.Context, cmd Command) (ExecOutput, error) {
		return ExecOutput{Stdout: []byte(`{"name":"x"}`)}, exitErr(1, "", "some error")
	}}
	set, _, _ := newTestSet(t, withRunner(runner))
	entry := cmdEntry("strict", "Strict", &registry.CmdSpec{
		Probe: &registry.CmdProbeSpec{Command: "tool", Parser: "json"},
	})
	res, err := set.cmd.Scan(context.Background(), entry)
	if err != nil {
		t.Fatalf("Scan: %v", err)
	}
	if !res.Skipped || len(res.Items) != 0 {
		t.Fatalf("result = %+v, want skipped with no items", res)
	}
	diag, ok := diagnosticByCode(res.Diagnostics, CodeProbeFailed)
	if !ok || !strings.Contains(diag.Message, "status 1") {
		t.Errorf("diagnostics = %+v", res.Diagnostics)
	}
}

func TestCmdScanProbeFailures(t *testing.T) {
	t.Run("command error", func(t *testing.T) {
		runner := &fakeRunner{run: func(ctx context.Context, cmd Command) (ExecOutput, error) {
			return ExecOutput{}, errBoom
		}}
		set, _, _ := newTestSet(t, withRunner(runner))
		entry := cmdEntry("fail", "Fail", &registry.CmdSpec{Probe: &registry.CmdProbeSpec{Command: "tool", Parser: "lines"}})
		res, err := set.cmd.Scan(context.Background(), entry)
		if err != nil {
			t.Fatalf("Scan: %v", err)
		}
		if !res.Skipped || !hasDiagnostic(res.Diagnostics, CodeProbeFailed) {
			t.Fatalf("result = %+v", res)
		}
	})

	t.Run("timeout", func(t *testing.T) {
		deadlineSeen := false
		runner := &fakeRunner{run: func(ctx context.Context, cmd Command) (ExecOutput, error) {
			_, deadlineSeen = ctx.Deadline()
			return ExecOutput{}, context.DeadlineExceeded
		}}
		set, _, _ := newTestSet(t, withRunner(runner))
		entry := cmdEntry("slow", "Slow", &registry.CmdSpec{Probe: &registry.CmdProbeSpec{Command: "tool", Parser: "lines", TimeoutSeconds: 5}})
		res, err := set.cmd.Scan(context.Background(), entry)
		if err != nil {
			t.Fatalf("Scan: %v", err)
		}
		if !deadlineSeen {
			t.Error("probe did not receive a timeout-bounded context")
		}
		if !res.Skipped || !hasDiagnostic(res.Diagnostics, CodeTimeout) {
			t.Fatalf("result = %+v", res)
		}
	})

	t.Run("parse error", func(t *testing.T) {
		runner := &fakeRunner{run: func(ctx context.Context, cmd Command) (ExecOutput, error) {
			return ExecOutput{Stdout: []byte("not json")}, nil
		}}
		set, _, _ := newTestSet(t, withRunner(runner))
		entry := cmdEntry("badjson", "Bad JSON", &registry.CmdSpec{Probe: &registry.CmdProbeSpec{Command: "tool", Parser: "json"}})
		res, err := set.cmd.Scan(context.Background(), entry)
		if err != nil {
			t.Fatalf("Scan: %v", err)
		}
		if !res.Skipped || !hasDiagnostic(res.Diagnostics, CodeParseFailed) {
			t.Fatalf("result = %+v", res)
		}
	})
}

func TestCmdScanWorkingDirProtected(t *testing.T) {
	runner := &fakeRunner{}
	set, _, _ := newTestSet(t, withRunner(runner))
	entry := cmdEntry("guarded", "Guarded", &registry.CmdSpec{
		Probe: &registry.CmdProbeSpec{Command: "tool", Parser: "lines", WorkingDir: "~/Documents/work"},
	})
	res, err := set.cmd.Scan(context.Background(), entry)
	if err != nil {
		t.Fatalf("Scan: %v", err)
	}
	if !res.Skipped || !hasDiagnostic(res.Diagnostics, CodePathProtected) {
		t.Fatalf("result = %+v", res)
	}
	if runner.CallCount() != 0 {
		t.Errorf("probe ran despite protected working dir: %+v", runner.Calls())
	}
}

func TestCmdScanPlannedWithoutProbe(t *testing.T) {
	runner := &fakeRunner{}
	set, _, _ := newTestSet(t, withRunner(runner))
	entry := cmdEntry("planned", "Planned", &registry.CmdSpec{Command: "tool", Args: []string{"refresh"}})
	res, err := set.cmd.Scan(context.Background(), entry)
	if err != nil {
		t.Fatalf("Scan: %v", err)
	}
	if runner.CallCount() != 0 {
		t.Fatalf("planned scan executed a command: %+v", runner.Calls())
	}
	if len(res.Items) != 1 {
		t.Fatalf("items = %+v", res.Items)
	}
	it := res.Items[0]
	if it.ID != "planned" || it.Target != "tool" || it.Reason != "planned" {
		t.Errorf("item = %+v", it)
	}
}

func TestCmdShellRejectedAtRuntime(t *testing.T) {
	cases := []struct {
		name      string
		spec      *registry.CmdSpec
		checkExec bool
	}{
		{"planned sh", &registry.CmdSpec{Command: "sh", Args: []string{"-c", "echo hi"}}, true},
		{"probe absolute bash", &registry.CmdSpec{Probe: &registry.CmdProbeSpec{Command: "/bin/bash", Args: []string{"-c", "echo hi"}}}, false},
		{"run zsh", &registry.CmdSpec{Run: &registry.CmdRunSpec{Command: "zsh", Args: []string{"-c", "echo hi"}}}, true},
		{"env wrapper", &registry.CmdSpec{Run: &registry.CmdRunSpec{Command: "env", Args: []string{"bash", "-c", "echo hi"}}}, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			runner := &fakeRunner{}
			set, _, _ := newTestSet(t, withRunner(runner))
			entry := cmdEntry("shell", "Shell", tc.spec)
			if _, err := set.cmd.Scan(context.Background(), entry); err == nil || !errors.Is(err, ErrShellExecution) {
				t.Errorf("Scan err = %v, want ErrShellExecution", err)
			}
			if tc.checkExec {
				if _, err := set.cmd.Execute(context.Background(), entry, []Item{{ID: "x"}}, ExecuteOptions{}); err == nil || !errors.Is(err, ErrShellExecution) {
					t.Errorf("Execute err = %v, want ErrShellExecution", err)
				}
			}
			if runner.CallCount() != 0 {
				t.Errorf("shell command was executed: %+v", runner.Calls())
			}
		})
	}

	// A legitimate -c flag that is not a shell wrapper must still be allowed.
	set, _, _ := newTestSet(t, withRunner(&fakeRunner{}))
	entry := cmdEntry("gitc", "Git C", &registry.CmdSpec{Run: &registry.CmdRunSpec{Command: "git", Args: []string{"-c", "user.name=x", "status"}}})
	if _, err := set.cmd.Execute(context.Background(), entry, []Item{{ID: "x"}}, ExecuteOptions{DryRun: true}); err != nil {
		t.Errorf("legitimate -c flag rejected: %v", err)
	}
}

func TestCmdExecutePerItemSubstitution(t *testing.T) {
	runner := &fakeRunner{run: func(ctx context.Context, cmd Command) (ExecOutput, error) {
		return ExecOutput{Stdout: []byte("updated " + cmd.Args[1])}, nil
	}}
	set, _, _ := newTestSet(t, withRunner(runner))
	entry := cmdEntry("upgrade", "Upgrade", &registry.CmdSpec{
		Run: &registry.CmdRunSpec{
			Command:        "mytool",
			Args:           []string{"upgrade", "{{name}}", "--from", "{{current_version}}", "--channel", "{{channel}}"},
			TimeoutSeconds: 5,
			PerItem:        true,
		},
	})
	items := []Item{
		{ID: "pkg-a", Title: "Package A", Target: "pkg-a", Metadata: map[string]string{"name": "pkg-a", "channel": "stable"}, CurrentVersion: "1.0.0"},
		{ID: "pkg-b", Title: "Package B", Target: "pkg-b", Metadata: map[string]string{"name": "pkg-b", "channel": "beta"}, CurrentVersion: "2.0.0"},
	}
	res, err := set.cmd.Execute(context.Background(), entry, items, ExecuteOptions{})
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if len(res.Results) != 2 {
		t.Fatalf("results = %+v", res.Results)
	}
	calls := runner.Calls()
	if len(calls) != 2 {
		t.Fatalf("calls = %+v, want 2", calls)
	}
	if got := strings.Join(calls[0].Args, " "); got != "upgrade pkg-a --from 1.0.0 --channel stable" {
		t.Errorf("call 0 args = %q", got)
	}
	if got := strings.Join(calls[1].Args, " "); got != "upgrade pkg-b --from 2.0.0 --channel beta" {
		t.Errorf("call 1 args = %q", got)
	}
	if res.Results[0].Status != StatusOK || res.Results[0].Output != "updated pkg-a" {
		t.Errorf("result 0 = %+v", res.Results[0])
	}
	if res.Results[1].Status != StatusOK || res.Results[1].Output != "updated pkg-b" {
		t.Errorf("result 1 = %+v", res.Results[1])
	}
}

func TestCmdExecuteSubstitutesAllVariables(t *testing.T) {
	runner := &fakeRunner{}
	set, _, _ := newTestSet(t, withRunner(runner))
	entry := cmdEntry("vars", "Vars", &registry.CmdSpec{
		Run: &registry.CmdRunSpec{
			Command: "tool",
			Args:    []string{"{{name}}", "{{title}}", "{{id}}", "{{target}}", "{{current_version}}", "{{latest_version}}", "{{extra}}"},
			PerItem: true,
		},
	})
	item := Item{
		ID:             "id-1",
		Title:          "The Title",
		Target:         "/some/target",
		CurrentVersion: "1.0.0",
		LatestVersion:  "2.0.0",
		Metadata:       map[string]string{"name": "the-name", "extra": "meta-value"},
	}
	res, err := set.cmd.Execute(context.Background(), entry, []Item{item}, ExecuteOptions{})
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if res.Results[0].Status != StatusOK {
		t.Fatalf("result = %+v", res.Results[0])
	}
	calls := runner.Calls()
	if len(calls) != 1 {
		t.Fatalf("calls = %+v", calls)
	}
	want := []string{"the-name", "The Title", "id-1", "/some/target", "1.0.0", "2.0.0", "meta-value"}
	if strings.Join(calls[0].Args, "|") != strings.Join(want, "|") {
		t.Errorf("args = %v, want %v", calls[0].Args, want)
	}
}

func TestCmdExecuteRejectsUnsafeSubstitutions(t *testing.T) {
	cases := []struct {
		name string
		arg  string
		item Item
		want string
	}{
		{
			name: "flag injection",
			arg:  "{{name}}",
			item: Item{ID: "a", Metadata: map[string]string{"name": "-rf"}},
			want: "must not start",
		},
		{
			name: "flag injection with whitespace",
			arg:  "{{name}}",
			item: Item{ID: "a", Metadata: map[string]string{"name": " -rf"}},
			want: "must not start",
		},
		{
			name: "unresolved placeholder",
			arg:  "{{unknown}}",
			item: Item{ID: "a"},
			want: "unresolved placeholder",
		},
		{
			name: "embedded placeholder",
			arg:  "--pkg={{name}}",
			item: Item{ID: "a", Metadata: map[string]string{"name": "pkg"}},
			want: "unresolved placeholder",
		},
		{
			name: "malformed placeholder",
			arg:  "{{name",
			item: Item{ID: "a", Metadata: map[string]string{"name": "pkg"}},
			want: "unresolved placeholder",
		},
		{
			name: "empty value",
			arg:  "{{current_version}}",
			item: Item{ID: "a"},
			want: "empty value",
		},
		{
			name: "control character",
			arg:  "{{name}}",
			item: Item{ID: "a", Metadata: map[string]string{"name": "bad\nname"}},
			want: "control character",
		},
		{
			name: "NUL byte",
			arg:  "{{name}}",
			item: Item{ID: "a", Metadata: map[string]string{"name": "bad\x00name"}},
			want: "control character",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			runner := &fakeRunner{}
			set, _, _ := newTestSet(t, withRunner(runner))
			entry := cmdEntry("unsafe", "Unsafe", &registry.CmdSpec{
				Run: &registry.CmdRunSpec{Command: "mytool", Args: []string{"run", tc.arg}, PerItem: true},
			})
			res, err := set.cmd.Execute(context.Background(), entry, []Item{tc.item}, ExecuteOptions{})
			if err != nil {
				t.Fatalf("Execute: %v", err)
			}
			if len(res.Results) != 1 {
				t.Fatalf("results = %+v", res.Results)
			}
			r := res.Results[0]
			if r.Status != StatusBlocked {
				t.Errorf("status = %q, want blocked (error=%q)", r.Status, r.Error)
			}
			if !strings.Contains(r.Error, tc.want) {
				t.Errorf("error = %q, want it to contain %q", r.Error, tc.want)
			}
			if !hasDiagnostic(res.Diagnostics, CodeUnsafeArgument) {
				t.Errorf("diagnostics = %+v, want %s", res.Diagnostics, CodeUnsafeArgument)
			}
			if runner.CallCount() != 0 {
				t.Errorf("unsafe item was executed: %+v", runner.Calls())
			}
		})
	}

	// One unsafe item must not prevent another safe item from running.
	runner := &fakeRunner{}
	set, _, _ := newTestSet(t, withRunner(runner))
	entry := cmdEntry("partial", "Partial", &registry.CmdSpec{
		Run: &registry.CmdRunSpec{Command: "mytool", Args: []string{"upgrade", "{{name}}"}, PerItem: true},
	})
	items := []Item{
		{ID: "bad", Metadata: map[string]string{"name": "-evil"}},
		{ID: "good", Metadata: map[string]string{"name": "safe"}},
	}
	res, err := set.cmd.Execute(context.Background(), entry, items, ExecuteOptions{})
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	bad, _ := resultByID(res.Results, "bad")
	good, _ := resultByID(res.Results, "good")
	if bad.Status != StatusBlocked || good.Status != StatusOK {
		t.Errorf("results = %+v", res.Results)
	}
	if runner.CallCount() != 1 {
		t.Errorf("calls = %d, want 1", runner.CallCount())
	}
}

func TestCmdExecuteBatch(t *testing.T) {
	runner := &fakeRunner{run: func(ctx context.Context, cmd Command) (ExecOutput, error) {
		return ExecOutput{Stdout: []byte("done")}, nil
	}}
	set, _, _ := newTestSet(t, withRunner(runner))
	entry := cmdEntry("batch", "Batch", &registry.CmdSpec{
		Run: &registry.CmdRunSpec{Command: "tool", Args: []string{"update", "--all"}, TimeoutSeconds: 5},
	})
	items := []Item{{ID: "a"}, {ID: "b"}}
	res, err := set.cmd.Execute(context.Background(), entry, items, ExecuteOptions{})
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if runner.CallCount() != 1 {
		t.Fatalf("calls = %d, want 1", runner.CallCount())
	}
	if got := strings.Join(runner.Calls()[0].Args, " "); got != "update --all" {
		t.Errorf("args = %q", got)
	}
	for _, r := range res.Results {
		if r.Status != StatusOK || r.Output != "done" {
			t.Errorf("result = %+v", r)
		}
	}

	// Selection runs the batch once and skips unselected items.
	runner2 := &fakeRunner{}
	set2, _, _ := newTestSet(t, withRunner(runner2))
	res, err = set2.cmd.Execute(context.Background(), entry, items, ExecuteOptions{SelectedItemIDs: map[string]bool{"a": true}})
	if err != nil {
		t.Fatalf("Execute selected: %v", err)
	}
	if runner2.CallCount() != 1 {
		t.Errorf("selected batch calls = %d, want 1", runner2.CallCount())
	}
	ra, _ := resultByID(res.Results, "a")
	rb, _ := resultByID(res.Results, "b")
	if ra.Status != StatusOK || rb.Status != StatusSkipped {
		t.Errorf("results = %+v", res.Results)
	}

	// Batch args cannot contain placeholders.
	badEntry := cmdEntry("badbatch", "Bad Batch", &registry.CmdSpec{
		Run: &registry.CmdRunSpec{Command: "tool", Args: []string{"update", "{{name}}"}},
	})
	if _, err := set2.cmd.Execute(context.Background(), badEntry, items, ExecuteOptions{}); !errors.Is(err, ErrUnresolvedPlaceholder) {
		t.Errorf("err = %v, want ErrUnresolvedPlaceholder", err)
	}
}

func TestCmdExecuteBatchFailure(t *testing.T) {
	runner := &fakeRunner{run: func(ctx context.Context, cmd Command) (ExecOutput, error) {
		return ExecOutput{Stderr: []byte("nope")}, exitErr(3, "", "nope")
	}}
	set, _, _ := newTestSet(t, withRunner(runner))
	entry := cmdEntry("batch", "Batch", &registry.CmdSpec{Run: &registry.CmdRunSpec{Command: "tool", Args: []string{"update"}}})
	res, err := set.cmd.Execute(context.Background(), entry, []Item{{ID: "a"}}, ExecuteOptions{})
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	r := res.Results[0]
	if r.Status != StatusFailed || !strings.Contains(r.Error, "status 3") {
		t.Errorf("result = %+v", r)
	}
	if !hasDiagnostic(res.Diagnostics, CodeCommandFailed) {
		t.Errorf("diagnostics = %+v", res.Diagnostics)
	}
}

func TestCmdExecuteDryRunReturnsResolvedArgv(t *testing.T) {
	runner := &fakeRunner{}
	set, _, _ := newTestSet(t, withRunner(runner))
	entry := cmdEntry("dry", "Dry", &registry.CmdSpec{
		Run: &registry.CmdRunSpec{
			Command: "mytool",
			Args:    []string{"upgrade", "{{name}}", "--from", "{{current_version}}"},
			PerItem: true,
		},
	})
	item := Item{ID: "pkg", Metadata: map[string]string{"name": "pkg"}, CurrentVersion: "1.2.3"}
	res, err := set.cmd.Execute(context.Background(), entry, []Item{item}, ExecuteOptions{DryRun: true})
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if runner.CallCount() != 0 {
		t.Fatalf("dry run executed a command: %+v", runner.Calls())
	}
	r := res.Results[0]
	if r.Status != StatusDryRun {
		t.Fatalf("status = %q, want %q", r.Status, StatusDryRun)
	}
	if r.Output != "mytool upgrade pkg --from 1.2.3" {
		t.Errorf("Output = %q", r.Output)
	}
}

func TestCmdExecuteDryRunBatch(t *testing.T) {
	runner := &fakeRunner{}
	set, _, _ := newTestSet(t, withRunner(runner))
	entry := cmdEntry("drybatch", "Dry Batch", &registry.CmdSpec{
		Run: &registry.CmdRunSpec{Command: "tool", Args: []string{"update", "--all"}},
	})
	res, err := set.cmd.Execute(context.Background(), entry, []Item{{ID: "a"}}, ExecuteOptions{DryRun: true})
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if runner.CallCount() != 0 {
		t.Fatalf("dry run executed: %+v", runner.Calls())
	}
	if res.Results[0].Status != StatusDryRun || res.Results[0].Output != "tool update --all" {
		t.Errorf("result = %+v", res.Results[0])
	}
}

func TestCmdExecuteTimeoutAndShellGuard(t *testing.T) {
	t.Run("timeout", func(t *testing.T) {
		deadlineSeen := false
		runner := &fakeRunner{run: func(ctx context.Context, cmd Command) (ExecOutput, error) {
			_, deadlineSeen = ctx.Deadline()
			return ExecOutput{}, context.DeadlineExceeded
		}}
		set, _, _ := newTestSet(t, withRunner(runner))
		entry := cmdEntry("slowrun", "Slow Run", &registry.CmdSpec{
			Run: &registry.CmdRunSpec{Command: "tool", Args: []string{"{{name}}"}, PerItem: true, TimeoutSeconds: 5},
		})
		res, err := set.cmd.Execute(context.Background(), entry, []Item{{ID: "a", Metadata: map[string]string{"name": "pkg"}}}, ExecuteOptions{})
		if err != nil {
			t.Fatalf("Execute: %v", err)
		}
		if !deadlineSeen {
			t.Error("run did not receive a timeout-bounded context")
		}
		r := res.Results[0]
		if r.Status != StatusFailed || !strings.Contains(r.Error, "timed out") {
			t.Errorf("result = %+v", r)
		}
		if !hasDiagnostic(res.Diagnostics, CodeTimeout) {
			t.Errorf("diagnostics = %+v", res.Diagnostics)
		}
	})

	t.Run("working dir protected", func(t *testing.T) {
		runner := &fakeRunner{}
		set, _, _ := newTestSet(t, withRunner(runner))
		entry := cmdEntry("wd", "Work Dir", &registry.CmdSpec{
			Run: &registry.CmdRunSpec{Command: "tool", Args: []string{"update"}, WorkingDir: "~/Documents/work"},
		})
		res, err := set.cmd.Execute(context.Background(), entry, []Item{{ID: "a"}}, ExecuteOptions{})
		if err != nil {
			t.Fatalf("Execute: %v", err)
		}
		if res.Results[0].Status != StatusBlocked {
			t.Errorf("result = %+v, want blocked", res.Results[0])
		}
		if !hasDiagnostic(res.Diagnostics, CodePathProtected) {
			t.Errorf("diagnostics = %+v", res.Diagnostics)
		}
		if runner.CallCount() != 0 {
			t.Errorf("command ran in protected working dir: %+v", runner.Calls())
		}
	})
}

func TestCmdLegacyCommandScanAndExecute(t *testing.T) {
	runner := &fakeRunner{run: func(ctx context.Context, cmd Command) (ExecOutput, error) {
		return ExecOutput{Stdout: []byte("refreshed")}, nil
	}}
	set, _, _ := newTestSet(t, withRunner(runner))
	entry := cmdEntry("legacy", "Legacy", &registry.CmdSpec{Command: "tool", Args: []string{"refresh"}, TimeoutSeconds: 5})
	scan, err := set.cmd.Scan(context.Background(), entry)
	if err != nil {
		t.Fatalf("Scan: %v", err)
	}
	if runner.CallCount() != 0 {
		t.Fatalf("scan executed legacy command: %+v", runner.Calls())
	}
	res, err := set.cmd.Execute(context.Background(), entry, scan.Items, ExecuteOptions{})
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if runner.CallCount() != 1 || strings.Join(runner.Calls()[0].Args, " ") != "refresh" {
		t.Fatalf("calls = %+v", runner.Calls())
	}
	if res.Results[0].Status != StatusOK || res.Results[0].Output != "refreshed" {
		t.Errorf("result = %+v", res.Results[0])
	}
}

func TestTokenizeCommandLine(t *testing.T) {
	got, err := tokenizeCommandLine(`tool --version --name "hello world" --json`)
	if err != nil {
		t.Fatalf("tokenizeCommandLine: %v", err)
	}
	want := []string{"tool", "--version", "--name", "hello world", "--json"}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Errorf("tokens = %v, want %v", got, want)
	}
	if _, err := tokenizeCommandLine(`tool "unterminated`); err == nil {
		t.Error("expected error for unterminated quote")
	}
}

func TestParseByteSize(t *testing.T) {
	cases := map[string]int64{
		"":            0,
		"123":         123,
		"1KB":         1_000,
		"1.5 MB":      1_500_000,
		"2GiB":        2 * 1024 * 1024 * 1024,
		"500MB (40%)": 500_000_000,
		"bogus":       0,
	}
	for in, want := range cases {
		if got := parseByteSize(in); got != want {
			t.Errorf("parseByteSize(%q) = %d, want %d", in, got, want)
		}
	}
}

func TestCmdExecuteCancellationReturnsCompletedResults(t *testing.T) {
	home := t.TempDir()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	var calls int32
	runner := &fakeRunner{run: func(ctx context.Context, cmd Command) (ExecOutput, error) {
		if atomic.AddInt32(&calls, 1) == 1 {
			cancel()
			return ExecOutput{Stdout: []byte("done\n")}, nil
		}
		return ExecOutput{}, ctx.Err()
	}}
	set := newTestSetAt(t, home, withRunner(runner))
	entry := cmdEntry("per-item", "Per Item", &registry.CmdSpec{
		Run: &registry.CmdRunSpec{Command: "tool", Args: []string{"--item"}, PerItem: true},
	})
	items := []Item{{ID: "one", Target: "one"}, {ID: "two", Target: "two"}}

	res, err := set.cmd.Execute(ctx, entry, items, ExecuteOptions{})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want context.Canceled", err)
	}
	if res == nil {
		t.Fatal("completed results were discarded on cancellation")
	}
	if len(res.Results) != 1 || res.Results[0].Item.ID != "one" || res.Results[0].Status != StatusOK {
		t.Fatalf("partial results = %+v, want the completed first item", res.Results)
	}
	if got := atomic.LoadInt32(&calls); got != 1 {
		t.Errorf("runner calls = %d, want 1", got)
	}
}

func TestCmdProbeFilterFieldAndSkipZeroSize(t *testing.T) {
	ndjson := strings.Join([]string{
		`{"Type":"Images","Size":"5.781GB","Reclaimable":"5.756GB (99%)"}`,
		`{"Type":"Containers","Size":"98.86MB","Reclaimable":"0B"}`,
		`{"Type":"Local Volumes","Size":"98.17GB","Reclaimable":"37.14GB (37%)"}`,
		`{"Type":"Build Cache","Size":"8.009GB","Reclaimable":"8.009GB"}`,
	}, "\n")

	runner := &fakeRunner{
		run: func(_ context.Context, _ Command) (ExecOutput, error) {
			return ExecOutput{Stdout: []byte(ndjson)}, nil
		},
	}
	set, err := NewSet(Dependencies{HomeDir: t.TempDir(), ExecRunner: runner})
	if err != nil {
		t.Fatalf("NewSet: %v", err)
	}
	prim, err := set.Get(registry.PrimitiveCmd)
	if err != nil {
		t.Fatal(err)
	}

	buildEntry := registry.Entry{
		ID:   "docker-build-cache",
		Name: "Docker Build Cache",
		Kind: registry.KindCleanup,
		Primitive: registry.PrimitiveSpec{
			Type: registry.PrimitiveCmd,
			Cmd: &registry.CmdSpec{
				Probe: &registry.CmdProbeSpec{
					Command:      "docker",
					Args:         []string{"system", "df", "--format", "{{json .}}"},
					Parser:       "json",
					SizeField:    "Reclaimable",
					FilterField:  "Type",
					FilterValue:  "Build Cache",
					SkipZeroSize: true,
				},
				Run: &registry.CmdRunSpec{
					Command: "docker",
					Args:    []string{"builder", "prune", "-f"},
				},
			},
		},
	}
	res, err := prim.Scan(context.Background(), buildEntry)
	if err != nil {
		t.Fatalf("Scan(build-cache): %v", err)
	}
	if len(res.Items) != 1 || res.Items[0].ID != "Build Cache" || res.TotalBytes != 8_009_000_000 {
		t.Fatalf("unexpected build-cache scan: %+v", res)
	}

	// Containers row has Reclaimable "0B" and SkipZeroSize=true -> 0 items.
	zeroEntry := buildEntry
	zeroEntry.ID = "docker-stopped-containers"
	zeroProbe := *buildEntry.Primitive.Cmd.Probe
	zeroProbe.FilterValue = "Containers"
	zeroEntry.Primitive.Cmd = &registry.CmdSpec{Probe: &zeroProbe, Run: buildEntry.Primitive.Cmd.Run}
	zeroRes, err := prim.Scan(context.Background(), zeroEntry)
	if err != nil {
		t.Fatalf("Scan(containers): %v", err)
	}
	if len(zeroRes.Items) != 0 || zeroRes.TotalBytes != 0 {
		t.Fatalf("expected 0 items when Reclaimable is 0B, got %+v", zeroRes)
	}
}

func TestCmdProbeEmptyJSONObjectProducesNoItems(t *testing.T) {
	runner := &fakeRunner{
		run: func(_ context.Context, _ Command) (ExecOutput, error) {
			return ExecOutput{Stdout: []byte("{}\n")}, nil
		},
	}
	set, _, _ := newTestSet(t, withRunner(runner))
	entry := cmdEntry("npm-global", "npm Global Packages", &registry.CmdSpec{
		Probe: &registry.CmdProbeSpec{
			Command:          "npm",
			Args:             []string{"outdated", "-g", "--json"},
			Parser:           "json",
			NameField:        "name",
			CurrentField:     "current",
			LatestField:      "latest",
			AllowNonZeroExit: true,
		},
		Run: &registry.CmdRunSpec{
			Command: "npm",
			Args:    []string{"install", "-g", "{{name}}"},
			PerItem: true,
		},
	})
	res, err := set.cmd.Scan(context.Background(), entry)
	if err != nil {
		t.Fatalf("Scan: %v", err)
	}
	if len(res.Items) != 0 {
		t.Fatalf("empty JSON object {} should produce 0 items, got %+v", res.Items)
	}
}
