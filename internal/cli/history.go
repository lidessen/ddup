package cli

import (
	"fmt"
	"io"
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
	cmd := &cobra.Command{
		Use:   "history",
		Short: "Read the append-only execution audit log from the local state store",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if limit < 1 {
				return fmt.Errorf("cli: --limit must be >= 1, got %d", limit)
			}
			stHandle, storePath, err := st.openExistingStore()
			if err != nil {
				return err
			}
			records := make([]store.AuditRecord, 0)
			if stHandle != nil {
				defer stHandle.Close()
				records, err = stHandle.QueryAudit(cmd.Context(), store.AuditFilter{Limit: limit})
				if err != nil {
					return err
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
	return cmd
}

func writeHistoryHuman(out io.Writer, res historyOutput) {
	writeLine(out, "history: %d record(s) from %s", res.Count, res.StorePath)
	if res.Count == 0 {
		return
	}
	tw := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
	_, _ = fmt.Fprintln(tw, "CREATED\tENTRY\tKIND\tACTION\tRISK\tSTATUS\tDRY-RUN\tBYTES\tTARGET")
	for _, r := range res.Records {
		_, _ = fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\t%t\t%d\t%s\n",
			r.CreatedAt.Format("2006-01-02T15:04:05Z07:00"), r.EntryID, r.Kind, r.Action,
			r.Risk, r.Status, r.DryRun, r.BytesReclaimed, r.Target)
	}
	_ = tw.Flush()
}
