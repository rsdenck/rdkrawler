package cli

import (
	"bufio"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"
	"unicode/utf8"

	"github.com/rsdenck/rdkrawler/internal/index"
	"github.com/rsdenck/rdkrawler/internal/model"
	"github.com/rsdenck/rdkrawler/internal/search"
)

func validateFormat(format string, allowed ...string) error {
	if format == "" {
		return errors.New("output format must not be empty")
	}
	for _, candidate := range allowed {
		if format == candidate {
			return nil
		}
	}
	return fmt.Errorf("unsupported format %q (supported: %s)", format, strings.Join(allowed, ", "))
}

// writeRecords renders records to stdout or to path using the requested format.
func writeRecords(stdout io.Writer, path, format string, records []model.Record) error {
	writer := stdout
	var file *os.File
	if path != "" {
		f, err := os.Create(path) // #nosec G304 -- the output path is chosen by the user on the command line.
		if err != nil {
			return fmt.Errorf("create output %s: %w", path, err)
		}
		file = f
		writer = f
	}
	if file != nil {
		defer func() { _ = file.Close() }()
	}

	switch format {
	case "jsonl":
		encoder := json.NewEncoder(writer)
		encoder.SetEscapeHTML(false)
		for _, record := range records {
			if err := encoder.Encode(record); err != nil {
				return err
			}
		}
	case "json":
		encoder := json.NewEncoder(writer)
		encoder.SetIndent("", "  ")
		encoder.SetEscapeHTML(false)
		if records == nil {
			records = []model.Record{}
		}
		if err := encoder.Encode(records); err != nil {
			return err
		}
	case "table":
		tw := tabwriter.NewWriter(writer, 0, 4, 2, ' ', 0)
		if _, err := fmt.Fprintln(tw, "STATUS\tDEPTH\tLINKS\tTITLE\tURL"); err != nil {
			return err
		}
		for _, record := range records {
			status := strconv.Itoa(record.StatusCode)
			if record.StatusCode == 0 {
				status = "ERR"
			}
			title := record.Title
			if title == "" && record.Error != "" {
				title = record.Error
			}
			if _, err := fmt.Fprintf(tw, "%s\t%d\t%d\t%s\t%s\n", status, record.Depth, len(record.Links), truncate(title, 60), record.URL); err != nil {
				return err
			}
		}
		return tw.Flush()
	case "csv":
		return writeCSV(writer, records)
	default:
		return fmt.Errorf("unsupported format %q", format)
	}

	if file != nil {
		return file.Sync()
	}
	return nil
}

// writeSearchResults renders search results to stdout or to path.
func writeSearchResults(stdout io.Writer, path, format string, results []search.Result) error {
	writer := stdout
	var file *os.File
	if path != "" {
		f, err := os.Create(path) // #nosec G304 -- the output path is chosen by the user on the command line.
		if err != nil {
			return fmt.Errorf("create output %s: %w", path, err)
		}
		file = f
		writer = f
	}
	if file != nil {
		defer func() { _ = file.Close() }()
	}

	switch format {
	case "jsonl":
		encoder := json.NewEncoder(writer)
		encoder.SetEscapeHTML(false)
		for _, result := range results {
			if err := encoder.Encode(result); err != nil {
				return err
			}
		}
	case "json":
		encoder := json.NewEncoder(writer)
		encoder.SetIndent("", "  ")
		encoder.SetEscapeHTML(false)
		if results == nil {
			results = []search.Result{}
		}
		if err := encoder.Encode(results); err != nil {
			return err
		}
	case "table":
		tw := tabwriter.NewWriter(writer, 0, 4, 2, ' ', 0)
		if _, err := fmt.Fprintln(tw, "RANK\tPROVIDER\tTITLE\tURL"); err != nil {
			return err
		}
		for _, result := range results {
			if _, err := fmt.Fprintf(tw, "%d\t%s\t%s\t%s\n", result.Rank, result.Provider, truncate(result.Title, 60), result.URL); err != nil {
				return err
			}
		}
		return tw.Flush()
	case "csv":
		return writeSearchCSV(writer, results)
	default:
		return fmt.Errorf("unsupported format %q", format)
	}

	if file != nil {
		return file.Sync()
	}
	return nil
}

func writeSearchCSV(w io.Writer, results []search.Result) error {
	writer := csv.NewWriter(w)
	header := []string{"query", "provider", "rank", "title", "url", "snippet", "fetched_at"}
	if err := writer.Write(header); err != nil {
		return err
	}
	for _, result := range results {
		row := []string{
			result.Query,
			result.Provider,
			strconv.Itoa(result.Rank),
			result.Title,
			result.URL,
			result.Snippet,
			result.FetchedAt.Format(time.RFC3339),
		}
		if err := writer.Write(row); err != nil {
			return err
		}
	}
	writer.Flush()
	return writer.Error()
}

// readSearchJSONL loads search results from a JSON Lines file, skipping
// malformed lines.
func readSearchJSONL(path string) ([]search.Result, error) {
	file, err := os.Open(path) // #nosec G304 -- the path is provided by the user on the command line.
	if err != nil {
		return nil, fmt.Errorf("open %s: %w", path, err)
	}
	defer func() { _ = file.Close() }()

	var results []search.Result
	scanner := bufio.NewScanner(file)
	scanner.Buffer(make([]byte, 0, 1<<20), 16<<20)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		var result search.Result
		if err := json.Unmarshal([]byte(line), &result); err != nil {
			continue
		}
		results = append(results, result)
	}
	if err := scanner.Err(); err != nil {
		return nil, fmt.Errorf("read %s: %w", path, err)
	}
	return results, nil
}

// writeFindResults renders full-text hits to stdout or to path.
func writeFindResults(stdout io.Writer, path, format string, hits []index.Hit) error {
	writer := stdout
	var file *os.File
	if path != "" {
		f, err := os.Create(path) // #nosec G304 -- the output path is chosen by the user on the command line.
		if err != nil {
			return fmt.Errorf("create output %s: %w", path, err)
		}
		file = f
		writer = f
	}
	if file != nil {
		defer func() { _ = file.Close() }()
	}

	switch format {
	case "jsonl":
		encoder := json.NewEncoder(writer)
		encoder.SetEscapeHTML(false)
		for _, hit := range hits {
			if err := encoder.Encode(hit); err != nil {
				return err
			}
		}
	case "json":
		encoder := json.NewEncoder(writer)
		encoder.SetIndent("", "  ")
		encoder.SetEscapeHTML(false)
		if hits == nil {
			hits = []index.Hit{}
		}
		if err := encoder.Encode(hits); err != nil {
			return err
		}
	case "table":
		tw := tabwriter.NewWriter(writer, 0, 4, 2, ' ', 0)
		if _, err := fmt.Fprintln(tw, "RANK\tSCORE\tTITLE\tURL\tSNIPPET"); err != nil {
			return err
		}
		for _, hit := range hits {
			if _, err := fmt.Fprintf(tw, "%d\t%.3f\t%s\t%s\t%s\n", hit.Rank, hit.Score, truncate(hit.Title, 50), hit.URL, truncate(hit.Snippet, 70)); err != nil {
				return err
			}
		}
		return tw.Flush()
	case "csv":
		return writeFindCSV(writer, hits)
	default:
		return fmt.Errorf("unsupported format %q", format)
	}

	if file != nil {
		return file.Sync()
	}
	return nil
}

func writeFindCSV(w io.Writer, hits []index.Hit) error {
	writer := csv.NewWriter(w)
	header := []string{"rank", "score", "url", "title", "description", "lang", "fetched_at", "snippet"}
	if err := writer.Write(header); err != nil {
		return err
	}
	for _, hit := range hits {
		row := []string{
			strconv.Itoa(hit.Rank),
			strconv.FormatFloat(hit.Score, 'f', 3, 64),
			hit.URL,
			hit.Title,
			hit.Description,
			hit.Lang,
			hit.FetchedAt.Format(time.RFC3339),
			hit.Snippet,
		}
		if err := writer.Write(row); err != nil {
			return err
		}
	}
	writer.Flush()
	return writer.Error()
}

func writeCSV(w io.Writer, records []model.Record) error {
	writer := csv.NewWriter(w)
	header := []string{"url", "final_url", "status_code", "depth", "content_type", "fetched_at", "title", "description", "canonical", "lang", "links", "fingerprint", "error"}
	if err := writer.Write(header); err != nil {
		return err
	}
	for _, record := range records {
		status := ""
		if record.StatusCode != 0 {
			status = strconv.Itoa(record.StatusCode)
		}
		row := []string{
			record.URL,
			record.FinalURL,
			status,
			strconv.Itoa(record.Depth),
			record.ContentType,
			record.FetchedAt.Format(time.RFC3339),
			record.Title,
			record.Description,
			record.Canonical,
			record.Lang,
			strings.Join(record.Links, " "),
			record.Fingerprint,
			record.Error,
		}
		if err := writer.Write(row); err != nil {
			return err
		}
	}
	writer.Flush()
	return writer.Error()
}

// readJSONL loads records from a JSON Lines file, skipping malformed lines.
func readJSONL(path string) ([]model.Record, error) {
	file, err := os.Open(path) // #nosec G304 -- the path is provided by the user on the command line.
	if err != nil {
		return nil, fmt.Errorf("open %s: %w", path, err)
	}
	defer func() { _ = file.Close() }()

	var records []model.Record
	scanner := bufio.NewScanner(file)
	scanner.Buffer(make([]byte, 0, 1<<20), 64<<20)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		var record model.Record
		if err := json.Unmarshal([]byte(line), &record); err != nil {
			continue
		}
		records = append(records, record)
	}
	if err := scanner.Err(); err != nil {
		return nil, fmt.Errorf("read %s: %w", path, err)
	}
	return records, nil
}

func defaultStoreFile(dir string) string {
	return filepath.Join(dir, "crawl.jsonl")
}

func defaultSearchStoreFile(dir string) string {
	return filepath.Join(dir, "search.jsonl")
}

func truncate(s string, limit int) string {
	if utf8.RuneCountInString(s) <= limit {
		return s
	}
	runes := []rune(s)
	return string(runes[:limit-1]) + "…"
}
