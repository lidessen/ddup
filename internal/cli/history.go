package cli

import (
	"fmt"
	"io"
	"strings"
	"text/tabwriter"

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
			writeHistoryHuman(st.out(), out)
			return nil
		},
	}
	cmd.Flags().IntVar(&limit, "limit", store.DefaultLimit, "Maximum number of audit records to return (newest first)")
	cmd.Flags().StringVar(&kindFilter, "kind", "", "Filter by record kind (cleanup|upgrade)")
	cmd.Flags().StringVar(&actionFilter, "action", "", "Filter by action (trash|remove|run|uninstall|upgrade)")
	cmd.Flags().StringVar(&entryFilter, "entry", "", "Filter by exact entry ID")
	return cmd
}

func writeHistoryHuman(out io.Writer, res historyOutput) {
	var totalBytes int64
	for _, r := range res.Records {
		if !r.DryRun && r.BytesReclaimed > 0 {
			totalBytes += r.BytesReclaimed
		}
	}
	if totalBytes > 0 {
		writeLine(out, "history: %d record(s), %s reclaimed (from %s)", res.Count, formatBytes(totalBytes), res.StorePath)
	} else {
		writeLine(out, "history: %d record(s) from %s", res.Count, res.StorePath)
	}
	if res.Count == 0 {
		return
	}
	tw := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
	_, _ = fmt.Fprintln(tw, "CREATED\tENTRY\tKIND\tACTION\tRISK\tSTATUS\tDRY-RUN\tSIZE\tTARGET")
	for _, r := range res.Records {
		_, _ = fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\t%t\t%s\t%s\n",
			r.CreatedAt.Format("2006-01-02 15:04:05"), r.EntryID, r.Kind, r.Action,
			r.Risk, r.Status, r.DryRun, formatBytes(r.BytesReclaimed), r.Target)
	}
	_ = tw.Flush()
}
