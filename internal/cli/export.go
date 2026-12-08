package cli

import (
	"fmt"

	"github.com/spf13/cobra"
)

func (a *app) newExportCmd() *cobra.Command {
	var (
		input  string
		output string
		format string
		kind   string
	)

	cmd := &cobra.Command{
		Use:   "export",
		Short: "Export stored crawl or search results to CSV, JSON or JSONL",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			cfg, err := a.load()
			if err != nil {
				return err
			}
			if err := validateFormat(format, "csv", "json", "jsonl", "table"); err != nil {
				return err
			}

			switch kind {
			case "crawl":
				source := input
				if source == "" {
					source = defaultStoreFile(cfg.Storage.Path)
				}
				records, err := readJSONL(source)
				if err != nil {
					return err
				}
				if err := writeRecords(cmd.OutOrStdout(), output, format, records); err != nil {
					return err
				}
				_, err = fmt.Fprintf(cmd.ErrOrStderr(), "exported %d crawl record(s) from %s\n", len(records), source)
				return err
			case "search":
				source := input
				if source == "" {
					source = defaultSearchStoreFile(cfg.Storage.Path)
				}
				results, err := readSearchJSONL(source)
				if err != nil {
					return err
				}
				if err := writeSearchResults(cmd.OutOrStdout(), output, format, results); err != nil {
					return err
				}
				_, err = fmt.Fprintf(cmd.ErrOrStderr(), "exported %d search result(s) from %s\n", len(results), source)
				return err
			default:
				return fmt.Errorf("unsupported record type %q (supported: crawl, search)", kind)
			}
		},
	}

	cmd.Flags().StringVarP(&input, "input", "i", "", "JSONL source file (defaults to <storage.path>/<type>.jsonl)")
	cmd.Flags().StringVarP(&output, "output", "o", "", "destination file (defaults to stdout)")
	cmd.Flags().StringVarP(&format, "format", "f", "csv", "output format: csv, json, jsonl, table")
	cmd.Flags().StringVarP(&kind, "type", "t", "crawl", "record type: crawl or search")

	return cmd
}
