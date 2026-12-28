package cli

import (
	"fmt"
	"io"
	"runtime"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/lidessen/ddup/internal/analyze"
	"github.com/lidessen/ddup/internal/registry"
)

type analyzeMultiOutput struct {
	Reports []*analyze.Report `json:"reports"`
}

func newAnalyzeCommand(st *cliState) *cobra.Command {
	var topN int
	var largeN int
	var minSizeRaw string
	var timeout time.Duration
	var noSystem bool

	cmd := &cobra.Command{
		Use:   "analyze [path...]",
		Short: "Read-only disk usage analyzer with cleanup registry hints",
		Long: `Analyze performs a strictly read-only, mount-safe, sparse-aware disk usage scan.

With no path arguments it runs an overview across your home directory, system
roots, and curated developer/AI/container hotspots. Pass one or more paths to
drill down into specific directories and list their largest children and files.
Matched cleanup entries from DDUP's registry are surfaced directly.`,
		RunE: func(cmd *cobra.Command, args []string) error {
			if topN < 0 {
				return fmt.Errorf("cli: --top must be >= 0")
			}
			if largeN < 0 {
				return fmt.Errorf("cli: --large must be >= 0")
			}
			minBytes, err := parseSizeFlag(minSizeRaw)
			if err != nil {
				return fmt.Errorf("cli: --min-size: %w", err)
			}
			home, err := st.homeDir()
			if err != nil {
				return err
			}

			// Best-effort registry resolution so analyze can annotate paths
			// with exact `ddup clean --id <id>` hints.
			var entries []registry.Entry
			if cfg, _, cfgErr := st.loadConfig(); cfgErr == nil {
				if resolved, resErr := resolveEntries(cfg); resErr == nil {
					entries = resolved
				}
			}

			effTop := topN
			if cmd.Flags().Changed("top") && topN == 0 {
				effTop = -1
			}
			effLarge := largeN
			if cmd.Flags().Changed("large") && largeN == 0 {
				effLarge = -1
			}
			opts := analyze.Options{
				HomeDir:         home,
				TopN:            effTop,
				LargeFileLimit:  effLarge,
				MinBytes:        minBytes,
				Timeout:         timeout,
				RegistryEntries: entries,
			}

			if len(args) == 0 {
				includeSys := !noSystem && runtime.GOOS == "darwin" && st.opts.HomeDir == ""
				rep, err := analyze.AnalyzeOverview(cmd.Context(), opts, includeSys)
				if err != nil {
					return err
				}
				if st.jsonOutput {
					return writeJSON(st.out(), rep)
				}
				writeAnalyzeHuman(st.out(), rep)
				return nil
			}

			if len(args) == 1 {
				rep, err := analyze.AnalyzePath(cmd.Context(), args[0], opts)
				if err != nil {
					return err
				}
				if st.jsonOutput {
					return writeJSON(st.out(), rep)
				}
				writeAnalyzeHuman(st.out(), rep)
				return nil
			}

			reports := make([]*analyze.Report, 0, len(args))
			for _, p := range args {
				rep, err := analyze.AnalyzePath(cmd.Context(), p, opts)
				if err != nil {
					return err
				}
				reports = append(reports, rep)
			}
			if st.jsonOutput {
				return writeJSON(st.out(), analyzeMultiOutput{Reports: reports})
			}
			for i, rep := range reports {
				if i > 0 {
					writeLine(st.out(), "")
				}
				writeAnalyzeHuman(st.out(), rep)
			}
			return nil
		},
	}

	cmd.Flags().IntVar(&topN, "top", 20, "Maximum number of entries to display (0 for all)")
	cmd.Flags().IntVar(&largeN, "large", 10, "Maximum number of large files to display in path mode (0 to hide)")
	cmd.Flags().StringVar(&minSizeRaw, "min-size", "", "Only show entries at least this large (e.g. 50MB, 1GB)")
	cmd.Flags().DurationVar(&timeout, "timeout", 30*time.Second, "Maximum time allowed per analyzed target")
	cmd.Flags().BoolVar(&noSystem, "no-system", false, "Skip top-level system roots (/Applications, /opt, /Library) in overview mode")
	return cmd
}

func writeAnalyzeHuman(out io.Writer, rep *analyze.Report) {
	if rep.Volume != nil && rep.Volume.TotalBytes > 0 {
		writeLine(out, "Volume (%s): %s / %s used (%.1f%%) | %s free",
			rep.Volume.MountPoint,
			formatBytes(int64(rep.Volume.UsedBytes)),
			formatBytes(int64(rep.Volume.TotalBytes)),
			rep.Volume.UsedPercent,
			formatBytes(int64(rep.Volume.FreeBytes)),
		)
	}
	mode := "Analyze"
	if rep.Overview {
		mode = "Disk Overview"
	}
	statusNote := ""
	if rep.ScanStatus != analyze.StatusComplete {
		statusNote = " [" + rep.ScanStatus + "]"
	}
	writeLine(out, "%s %s: %s across %d files (%dms)%s",
		mode, rep.Path, formatBytes(rep.TotalBytes), rep.TotalFiles, rep.DurationMS, statusNote)

	if len(rep.Entries) > 0 {
		writeLine(out, "")
		if rep.Overview {
			writeLine(out, "Top Locations:")
		} else {
			writeLine(out, "Largest Entries:")
		}
		for _, e := range rep.Entries {
			writeAnalyzeEntryLine(out, e, rep.TotalBytes)
		}
	}

	if len(rep.Insights) > 0 {
		writeLine(out, "")
		writeLine(out, "Developer / System Hotspots (not additive with Top Locations):")
		for _, ins := range rep.Insights {
			writeAnalyzeEntryLine(out, ins, 0)
		}
	}

	if len(rep.LargeFiles) > 0 {
		writeLine(out, "")
		writeLine(out, "Largest Files:")
		for _, lf := range rep.LargeFiles {
			writeLine(out, "  %10s  %s", formatBytes(lf.Size), lf.Path)
		}
	}
}

func writeAnalyzeEntryLine(out io.Writer, e analyze.Entry, totalBytes int64) {
	pct := ""
	if totalBytes > 0 && e.Size > 0 {
		pct = fmt.Sprintf(" %5.1f%%", float64(e.Size)*100/float64(totalBytes))
	}
	var tags []string
	if e.Status != analyze.StatusComplete {
		tags = append(tags, e.Status)
	}
	if len(e.MatchedEntries) > 0 {
		tags = append(tags, "ddup clean --id "+strings.Join(e.MatchedEntries, ","))
	} else if e.ArtifactKind != "" {
		tags = append(tags, e.ArtifactKind)
	}
	suffix := ""
	if len(tags) > 0 {
		suffix = "  [" + strings.Join(tags, "; ") + "]"
	}
	label := e.Name
	if !e.Insight && e.Path != "" && e.Name != e.Path && !strings.HasPrefix(e.Name, "~/") {
		label = e.Name
	}
	if e.Insight {
		writeLine(out, "  %10s  %-28s  %s%s", formatBytes(e.Size), label, e.Path, suffix)
	} else {
		writeLine(out, "  %10s%s  %8d files  %s%s", formatBytes(e.Size), pct, e.Files, label, suffix)
	}
}
