package cli

import (
	"fmt"
	"io"
	"strings"

	"github.com/spf13/cobra"

	"github.com/lidessen/ddup/internal/store"
)

type historyOutput struct {
	StorePath string              `json:"store_path"`
	Limit     int                 `json:"limit"`
	Count     int                 `json:"count"`
	Records   []store.AuditRecord `json:"records"`
}

func newHistoryCommand(st *cliState) *cobra.Command {
	var limit int
	var kindFilter, actionFilter, entryFilter string
	cmd := &cobra.Command{
		Use:   "history",
		Short: "Read the append-only execution audit log from the local state store",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if limit < 1 {
				return fmt.Errorf("cli: --limit must be >= 1, got %d", limit)
			}
			if kindFilter != "" && kindFilter != "cleanup" && kindFilter != "upgrade" {
				return fmt.Errorf("cli: --kind must be cleanup or upgrade (got %q)", kindFilter)
			}
			stHandle, storePath, err := st.openExistingStore()
			if err != nil {
				return err
			}
			records := make([]store.AuditRecord, 0)
			if stHandle != nil {
				defer stHandle.Close()
				queryLimit := limit
				if actionFilter != "" {
					// Fetch extra rows so client-side action filtering still fills limit.
					queryLimit = limit * 5
				}
				records, err = stHandle.QueryAudit(cmd.Context(), store.AuditFilter{
					EntryID: entryFilter,
					Kind:    kindFilter,
					Limit:   queryLimit,
				})
				if err != nil {
					return err
				}
				if actionFilter != "" {
					want := strings.ToLower(strings.TrimSpace(actionFilter))
					filtered := make([]store.AuditRecord, 0, len(records))
					for _, r := range records {
						if strings.ToLower(r.Action) == want {
							filtered = append(filtered, r)
							if len(filtered) >= limit {
								break
							}
						}
					}
					records = filtered
				}
				if records == nil {
					records = make([]store.AuditRecord, 0)
				}
			}
			out := historyOutput{
				StorePath: storePath,
				Limit:     limit,
				Count:     len(records),
				Records:   records,
			}
			if st.jsonOutput {
				return writeJSON(st.out(), out)
			}
			writeHistoryHuman(st.out(), out, st.palette(), st.displayHome())
			return nil
		},
	}
	cmd.Flags().IntVar(&limit, "limit", store.DefaultLimit, "Maximum number of audit records to return (newest first)")
	cmd.Flags().StringVar(&kindFilter, "kind", "", "Filter by record kind (cleanup|upgrade)")
	cmd.Flags().StringVar(&actionFilter, "action", "", "Filter by action (trash|remove|run|uninstall|upgrade)")
	cmd.Flags().StringVar(&entryFilter, "entry", "", "Filter by exact entry ID")
	return cmd
}

func writeHistoryHuman(out io.Writer, res historyOutput, pal cliPalette, home string) {
	var totalBytes int64
	for _, r := range res.Records {
		if !r.DryRun && r.BytesReclaimed > 0 {
			totalBytes += r.BytesReclaimed
		}
	}
	storeDisplay := shortenHome(res.StorePath, home)
	if totalBytes > 0 {
		writeLine(out, "%s", pal.Title(fmt.Sprintf("history: %d record(s), %s reclaimed", res.Count, formatBytes(totalBytes)))+pal.Muted(" (from "+storeDisplay+")"))
	} else {
		writeLine(out, "%s", pal.Title(fmt.Sprintf("history: %d record(s)", res.Count))+pal.Muted(" from "+storeDisplay))
	}
	if res.Count == 0 {
		return
	}
	entryW := 18
	for _, r := range res.Records {
		if n := len([]rune(r.EntryID)); n > entryW {
			entryW = n
		}
	}
	if entryW > 28 {
		entryW = 28
	}
	writeLine(out, "%s", pal.Muted(fmt.Sprintf("%-19s  %-*s  %-7s  %-9s  %-11s  %-9s  %9s  %s",
		"TIME", entryW, "ENTRY", "KIND", "ACTION", "RISK", "STATUS", "SIZE", "TARGET")))
	for _, r := range res.Records {
		ts := r.CreatedAt.Local().Format("2006-01-02 15:04:05")
		entry := truncateRunes(r.EntryID, entryW)
		sizeStr := formatBytes(r.BytesReclaimed)
		if r.Kind == "upgrade" && r.BytesReclaimed == 0 {
			sizeStr = "—"
		}
		statusRaw := r.Status
		if r.DryRun {
			statusRaw = "D " + statusRaw
		}
		statusPadded := fmt.Sprintf("%-9s", statusRaw)
		var statusStyled string
		switch {
		case r.Status == "failed" || r.Status == "error" || r.Error != "":
			statusStyled = pal.Danger(statusPadded)
		case r.DryRun:
			statusStyled = pal.Muted(statusPadded)
		case r.Status == "ok":
			statusStyled = pal.Ok(statusPadded)
		case r.Status == "skipped":
			statusStyled = pal.Warn(statusPadded)
		default:
			statusStyled = statusPadded
		}
		riskPadded := fmt.Sprintf("%-11s", r.Risk)
		var riskStyled string
		switch r.Risk {
		case "destructive":
			riskStyled = pal.Danger(riskPadded)
		case "caution":
			riskStyled = pal.Warn(riskPadded)
		case "safe":
			riskStyled = pal.Ok(riskPadded)
		default:
			riskStyled = pal.Muted(riskPadded)
		}
		target := shortenHome(r.Target, home)
		writeLine(out, "%s  %-*s  %s  %s  %s  %s  %s  %s",
			pal.Muted(ts),
			entryW, entry,
			pal.Muted(fmt.Sprintf("%-7s", r.Kind)),
			pal.Muted(fmt.Sprintf("%-9s", r.Action)),
			riskStyled,
			statusStyled,
			fmt.Sprintf("%9s", sizeStr),
			target,
		)
	}
}
