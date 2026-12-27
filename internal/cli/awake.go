package cli

import (
	"context"
	"fmt"
	"io"
	"time"

	"github.com/spf13/cobra"

	"github.com/lidessen/ddup/internal/awake"
)

// awakePollInterval is how often `awake on` notices that the backend
// assertion exited on its own. It is a watch cadence, not a timeout.
const awakePollInterval = 100 * time.Millisecond

// awakeOutput flattens the core keep-awake Status fields into the result so
// `--json` consumers see active/supported/diagnostic at the top level.
type awakeOutput struct {
	Action string `json:"action"`
	awake.Status
	Released      bool          `json:"released,omitempty"`
	Reason        string        `json:"reason,omitempty"`
	ReleaseError  string        `json:"release_error,omitempty"`
	InitialStatus *awake.Status `json:"initial_status,omitempty"`
}

func newAwakeCommand(st *cliState) *cobra.Command {
	var holdFor time.Duration
	var display bool

	cmd := &cobra.Command{
		Use:   "awake [on|off|status]",
		Short: "Hold or release a reversible macOS Keep Awake power assertion",
		Long: `Awake controls internal/awake (C5) power assertions.

  status  Show the current assertion state (default)
  on      Foreground-hold an assertion until --for elapses or SIGINT/SIGTERM
  off     Release the assertion held by this process, if any

On macOS the default backend uses /usr/bin/caffeinate tied to the host
process; unsupported platforms degrade honestly with a diagnostic.`,
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			action := "status"
			if len(args) == 1 {
				action = args[0]
			}
			if action != "on" && action != "off" && action != "status" {
				return fmt.Errorf("cli: awake action must be on, off, or status, got %q", action)
			}
			mgr := st.opts.Awake
			if mgr == nil {
				mgr = awake.New()
			}

			switch action {
			case "status":
				return writeAwakeOutput(st, awakeOutput{Action: "status", Status: mgr.Status()})

			case "off":
				before := mgr.Status()
				if err := mgr.Stop(); err != nil {
					return fmt.Errorf("cli: stop keep-awake assertion: %w", err)
				}
				after := mgr.Status()
				return writeAwakeOutput(st, awakeOutput{
					Action:   "off",
					Status:   after,
					Released: before.Active && !after.Active,
				})

			default: // on
				if holdFor < 0 {
					return fmt.Errorf("cli: --for must not be negative: %w", awake.ErrInvalidDuration)
				}
				expired := make(chan awake.Status, 1)
				initial, err := mgr.Start(cmd.Context(), awake.Options{
					PreventDisplay: display,
					Duration:       holdFor,
					OnExpire: func(status awake.Status) {
						select {
						case expired <- status:
						default:
						}
					},
				})
				if err != nil {
					return err
				}
				out := awakeOutput{Action: "on", InitialStatus: &initial}
				status, reason, released, stopErr := waitAwakeRelease(cmd.Context(), mgr, expired, initial, holdFor)
				out.Status = status
				out.Released = released
				out.Reason = reason
				if stopErr != nil {
					out.ReleaseError = stopErr.Error()
				}
				if err := writeAwakeOutput(st, out); err != nil {
					return err
				}
				if stopErr != nil {
					return reportErr(fmt.Errorf("cli: release keep-awake assertion: %w", stopErr))
				}
				return nil
			}
		},
	}
	cmd.Flags().DurationVar(&holdFor, "for", 0, "Hold duration for `awake on` (e.g. 1h); 0 holds until interrupted")
	cmd.Flags().BoolVar(&display, "display", false, "Also prevent display sleep")
	return cmd
}

// waitAwakeRelease blocks until the assertion expires, the context is
// cancelled, or the backend exits. It always attempts a clean Stop before
// returning the final status and reports whether the assertion is gone.
func waitAwakeRelease(ctx context.Context, mgr *awake.Manager, expired <-chan awake.Status, initial awake.Status, holdFor time.Duration) (awake.Status, string, bool, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if !initial.Active {
		status := mgr.Status()
		return status, "exited", !status.Active, nil
	}
	var deadline <-chan time.Time
	var timer *time.Timer
	if holdFor > 0 {
		timer = time.NewTimer(holdFor)
		defer timer.Stop()
		deadline = timer.C
	}
	ticker := time.NewTicker(awakePollInterval)
	defer ticker.Stop()
	release := func(reason string) (awake.Status, string, bool, error) {
		stopErr := mgr.Stop()
		status := mgr.Status()
		return status, reason, !status.Active, stopErr
	}
	for {
		select {
		case <-expired:
			return release("expired")
		case <-deadline:
			// The manager's own expiry callback may be delayed or blocked by
			// an assertion teardown failure; enforce our foreground deadline.
			return release("expired")
		case <-ctx.Done():
			return release("interrupted")
		case <-ticker.C:
			if status := mgr.Status(); !status.Active {
				return status, "exited", true, nil
			}
		}
	}
}

func writeAwakeOutput(st *cliState, out awakeOutput) error {
	if st.jsonOutput {
		return writeJSON(st.out(), out)
	}
	writeAwakeHuman(st.out(), out)
	return nil
}

func writeAwakeHuman(w io.Writer, out awakeOutput) {
	switch out.Action {
	case "on":
		if out.InitialStatus != nil {
			writeLine(w, "Keep awake active: platform=%s backend=%s display=%t",
				out.InitialStatus.Platform, out.InitialStatus.Backend, out.InitialStatus.PreventDisplay)
			if !out.InitialStatus.ExpiresAt.IsZero() {
				writeLine(w, "expires at: %s", out.InitialStatus.ExpiresAt.Format(time.RFC3339))
			}
		}
		writeLine(w, "Keep awake released (%s); active=%t", out.Reason, out.Active)
	case "off":
		if out.Released {
			writeLine(w, "Keep awake assertion released; active=false")
		} else if !out.Supported && out.Diagnostic != "" {
			writeLine(w, "Keep awake unsupported: %s", out.Diagnostic)
		} else {
			writeLine(w, "Keep awake assertion was not active; active=false")
		}
	default:
		if !out.Supported {
			writeLine(w, "Keep awake unsupported on %s: %s", out.Platform, out.Diagnostic)
			return
		}
		writeLine(w, "Keep awake: active=%t display=%t platform=%s backend=%s",
			out.Active, out.PreventDisplay, out.Platform, out.Backend)
		if out.Active {
			writeLine(w, "started at: %s", out.StartedAt.Format(time.RFC3339))
			if !out.ExpiresAt.IsZero() {
				writeLine(w, "expires at: %s (remaining %s)", out.ExpiresAt.Format(time.RFC3339), out.Remaining.Round(time.Second))
			}
		}
		if out.Diagnostic != "" {
			writeLine(w, "diagnostic: %s", out.Diagnostic)
		}
	}
}
