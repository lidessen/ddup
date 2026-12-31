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

			pal := st.palette()
			dispHome := st.displayHome()
			if len(args) == 0 {
				includeSys := !noSystem && runtime.GOOS == "darwin" && st.opts.HomeDir == ""
				prog := startCLIProgress(st.errOut(), st.useProgress(), st.useColor(), "Analyzing disk usage")
				rep, err := analyze.AnalyzeOverview(cmd.Context(), opts, includeSys)
				prog.Stop()
				if err != nil {
					return err
				}
				if st.jsonOutput {
					return writeJSON(st.out(), rep)
				}
				writeAnalyzeHuman(st.out(), rep, pal, dispHome)
				return nil
			}

			if len(args) == 1 {
				prog := startCLIProgress(st.errOut(), st.useProgress(), st.useColor(), "Analyzing "+args[0])
				rep, err := analyze.AnalyzePath(cmd.Context(), args[0], opts)
				prog.Stop()
				if err != nil {
					return err
				}
				if st.jsonOutput {
					return writeJSON(st.out(), rep)
				}
				writeAnalyzeHuman(st.out(), rep, pal, dispHome)
				return nil
			}

			reports := make([]*analyze.Report, 0, len(args))
			prog := startCLIProgress(st.errOut(), st.useProgress(), st.useColor(), "Analyzing paths")
			for _, p := range args {
				rep, err := analyze.AnalyzePath(cmd.Context(), p, opts)
				if err != nil {
					prog.Stop()
					return err
				}
				reports = append(reports, rep)
			}
			prog.Stop()
			if st.jsonOutput {
				return writeJSON(st.out(), analyzeMultiOutput{Reports: reports})
			}
			for i, rep := range reports {
				if i > 0 {
					writeLine(st.out(), "")
				}
				writeAnalyzeHuman(st.out(), rep, pal, dispHome)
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

func writeAnalyzeHuman(out io.Writer, rep *analyze.Report, pal cliPalette, home string) {
	if rep.Volume != nil && rep.Volume.TotalBytes > 0 {
		meter := ""
		if pal.enabled {
			meter = pal.Meter(rep.Volume.UsedPercent, 10) + " "
		}
		writeLine(out, "%s %s%s / %s used (%.1f%%) | %s free",
			pal.Muted(fmt.Sprintf("Volume (%s):", rep.Volume.MountPoint)),
			meter,
			pal.Bold(formatBytes(int64(rep.Volume.UsedBytes))),
			formatBytes(int64(rep.Volume.TotalBytes)),
			rep.Volume.UsedPercent,
			pal.Ok(formatBytes(int64(rep.Volume.FreeBytes))),
		)
	}
	mode := "Analyze"
	if rep.Overview {
		mode = "Disk Overview"
	}
	statusNote := ""
	if rep.ScanStatus != analyze.StatusComplete {
		statusNote = " " + pal.Warn("["+rep.ScanStatus+"]")
	}
	writeLine(out, "%s %s: %s across %d files (%dms)%s",
		pal.Title(mode), shortenHome(rep.Path, home), pal.Bold(formatBytes(rep.TotalBytes)), rep.TotalFiles, rep.DurationMS, statusNote)

	if len(rep.Entries) > 0 {
		writeLine(out, "")
		if rep.Overview {
			writeLine(out, "%s", pal.Heading("Top Locations:"))
		} else {
			writeLine(out, "%s", pal.Heading("Largest Entries:"))
		}
		for _, e := range rep.Entries {
			writeAnalyzeEntryLine(out, e, rep.TotalBytes, pal, home)
		}
	}

	if len(rep.Insights) > 0 {
		writeLine(out, "")
		writeLine(out, "%s", pal.Heading("Developer / System Hotspots (not additive with Top Locations):"))
		for _, ins := range rep.Insights {
			writeAnalyzeEntryLine(out, ins, 0, pal, home)
		}
	}

	if len(rep.LargeFiles) > 0 {
		writeLine(out, "")
		writeLine(out, "%s", pal.Heading("Largest Files:"))
		for _, lf := range rep.LargeFiles {
			writeLine(out, "  %s  %s", pal.Bold(fmt.Sprintf("%10s", formatBytes(lf.Size))), shortenHome(lf.Path, home))
		}
	}
}

func writeAnalyzeEntryLine(out io.Writer, e analyze.Entry, totalBytes int64, pal cliPalette, home string) {
	pct := ""
	if totalBytes > 0 && e.Size > 0 {
		pct = pal.Muted(fmt.Sprintf(" %5.1f%%", float64(e.Size)*100/float64(totalBytes)))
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
		suffix = "  " + pal.Accent("["+strings.Join(tags, "; ")+"]")
	}
	label := e.Name
	sizeStr := pal.Bold(fmt.Sprintf("%10s", formatBytes(e.Size)))
	if e.Insight {
		writeLine(out, "  %s  %-28s  %s%s", sizeStr, label, pal.Muted(shortenHome(e.Path, home)), suffix)
	} else {
		writeLine(out, "  %s%s  %s  %s%s", sizeStr, pct, pal.Muted(fmt.Sprintf("%8d files", e.Files)), label, suffix)
	}
	if e.Hint != "" {
		writeLine(out, "    %s", pal.Muted(e.Hint))
	}
}
