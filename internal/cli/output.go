package cli

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"os"
	"slices"
	"strings"
	"text/tabwriter"
	"unicode"

	"github.com/mattn/go-colorable"
	"github.com/mattn/go-isatty"
	"github.com/spf13/cobra"
)

const outputFlag = "output"

func configureOutput(root *cobra.Command) {
	root.PersistentFlags().String(outputFlag, "text", "Result format: text or json")
	_ = root.RegisterFlagCompletionFunc(outputFlag, cobra.FixedCompletions([]string{"text", "json"}, cobra.ShellCompDirectiveNoFileComp))
	root.PersistentPreRunE = func(cmd *cobra.Command, _ []string) error { return validateOutput(cmd) }
}

func validateOutput(cmd *cobra.Command) error {
	switch outputFormat(cmd) {
	case "text", "json":
		return nil
	default:
		return fmt.Errorf("unknown output format %q (choose text or json)", outputFormat(cmd))
	}
}

func outputFormat(cmd *cobra.Command) string {
	format, err := cmd.Flags().GetString(outputFlag)
	if err != nil {
		return "text"
	}
	return format
}

func jsonOutput(cmd *cobra.Command, data any) error {
	encoder := json.NewEncoder(cmd.OutOrStdout())
	encoder.SetIndent("", "  ")
	return encoder.Encode(data)
}

type outputStyle struct {
	io.Writer
	color bool
}

func isTerminal(out io.Writer) bool {
	file, ok := out.(*os.File)
	return ok && (isatty.IsTerminal(file.Fd()) || isatty.IsCygwinTerminal(file.Fd()))
}

func styledOutput(out io.Writer) outputStyle {
	if !isTerminal(out) || os.Getenv("TERM") == "dumb" || os.Getenv("NO_COLOR") != "" {
		return outputStyle{Writer: out}
	}
	return outputStyle{Writer: colorable.NewColorable(out.(*os.File)), color: true}
}

func (s outputStyle) paint(code, value string) string {
	if s.color {
		return "\x1b[" + code + "m" + value + "\x1b[0m"
	}
	return value
}

func (s outputStyle) heading(symbol, color, title, detail string) {
	fmt.Fprintf(s, "  %s  %s", s.paint(color, symbol), s.paint("1", title))
	if detail != "" {
		fmt.Fprintf(s, "  %s", s.paint("2", detail))
	}
	fmt.Fprintln(s)
}

// Keep existing bare values usable in shell substitutions and by callers
// that capture stdout. Explicit text can also be used for a readable report.
func valueResult(cmd *cobra.Command, title, key, value string) error {
	if outputFormat(cmd) == "json" {
		return jsonOutput(cmd, map[string]string{key: value})
	}
	if !isTerminal(cmd.OutOrStdout()) && !cmd.Flags().Changed(outputFlag) {
		_, err := fmt.Fprintln(cmd.OutOrStdout(), value)
		return err
	}
	return resultReport(cmd, title, map[string]any{key: value})
}

func successResult(cmd *cobra.Command, title string, fields map[string]any) error {
	if outputFormat(cmd) == "json" {
		return jsonOutput(cmd, fields)
	}
	return resultReport(cmd, title, fields)
}

func resultReport(cmd *cobra.Command, title string, fields map[string]any) error {
	out := cmd.OutOrStdout()
	var buffer bytes.Buffer
	s := styledOutput(out)
	// Render into a buffer so write failures are returned to Cobra.
	terminalWriter := s.Writer
	s.Writer = &buffer
	s.heading("✓", "32", title, "")
	if len(fields) > 0 {
		fmt.Fprintln(s)
		s.fields(fields, "     ")
	}
	_, err := buffer.WriteTo(terminalWriter)
	return err
}

type tableColumn struct {
	header string
	key    string
}

type responseView struct {
	title   string
	columns []tableColumn
}

func (v responseView) write(cmd *cobra.Command, body []byte) error {
	if outputFormat(cmd) == "json" {
		var buffer bytes.Buffer
		if err := json.Indent(&buffer, bytes.TrimSpace(body), "", "  "); err != nil {
			return fmt.Errorf("invalid JSON from API: %w", err)
		}
		buffer.WriteByte('\n')
		_, err := buffer.WriteTo(cmd.OutOrStdout())
		return err
	}
	var data any
	decoder := json.NewDecoder(bytes.NewReader(body))
	decoder.UseNumber()
	if err := decoder.Decode(&data); err != nil {
		return fmt.Errorf("invalid JSON from API: %w", err)
	}
	if err := decoder.Decode(new(json.RawMessage)); err != io.EOF {
		return fmt.Errorf("invalid JSON from API: unexpected data after result")
	}

	s := styledOutput(cmd.OutOrStdout())
	var buffer bytes.Buffer
	out := s.Writer
	s.Writer = &buffer
	detail := terminalText(resourceID(cmd))
	if entries, ok := data.([]any); ok {
		count := fmt.Sprintf("%d results", len(entries))
		if len(entries) == 1 {
			count = "1 result"
		}
		if detail != "" {
			count = detail + "  ·  " + count
		}
		detail = count
	}
	s.heading("◆", "36", v.title, detail)
	fmt.Fprintln(s)
	if entries, ok := data.([]any); !ok || !s.table(entries, v.columns) {
		s.value(data, "     ")
	}
	_, err := buffer.WriteTo(out)
	return err
}

func (s outputStyle) table(entries []any, columns []tableColumn) bool {
	if len(entries) == 0 || len(columns) == 0 {
		return false
	}
	rows := make([][]string, len(entries))
	for i, entry := range entries {
		object, ok := entry.(map[string]any)
		if !ok {
			return false
		}
		for _, column := range columns {
			cell, ok := scalar(object[column.key])
			if !ok {
				return false
			}
			if column.key == "public" {
				switch {
				case object["forcePrivate"] == true:
					cell = "Private (enforced)"
				case object[column.key] == true:
					cell = "Public"
				case object[column.key] == false:
					cell = "Private"
				}
			}
			rows[i] = append(rows[i], cell)
		}
	}
	var aligned bytes.Buffer
	table := tabwriter.NewWriter(&aligned, 0, 0, 3, ' ', 0)
	headers := make([]string, len(columns))
	for i, column := range columns {
		headers[i] = column.header
	}
	fmt.Fprintln(table, "     "+strings.Join(headers, "\t"))
	for _, row := range rows {
		fmt.Fprintln(table, "     "+strings.Join(row, "\t"))
	}
	table.Flush()
	lines := strings.Split(strings.TrimSuffix(aligned.String(), "\n"), "\n")
	fmt.Fprintln(s, s.paint("1;36", lines[0]))
	fmt.Fprintln(s, "     "+s.paint("2", strings.Repeat("─", len([]rune(lines[0]))-5)))
	for _, line := range lines[1:] {
		fmt.Fprintln(s, line)
	}
	return true
}

func (s outputStyle) fields(object map[string]any, indent string) {
	keys := slices.Sorted(maps.Keys(object))
	width := 0
	for _, key := range keys {
		if _, ok := scalar(object[key]); ok {
			width = max(width, len([]rune(fieldLabel(key))))
		}
	}
	for _, key := range keys {
		label := fieldLabel(key)
		if value, ok := scalar(object[key]); ok {
			fmt.Fprintf(s, "%s%s  %s\n", indent, s.paint("36", fmt.Sprintf("%-*s", width, label)), value)
		} else {
			fmt.Fprintln(s, indent+s.paint("1;36", label))
			s.value(object[key], indent+"  ")
		}
	}
}

func (s outputStyle) value(data any, indent string) {
	switch value := data.(type) {
	case map[string]any:
		if len(value) == 0 {
			fmt.Fprintln(s, indent+s.paint("2", "No details"))
			return
		}
		s.fields(value, indent)
	case []any:
		if len(value) == 0 {
			fmt.Fprintln(s, indent+s.paint("2", "No results"))
			return
		}
		for i, entry := range value {
			if cell, ok := scalar(entry); ok {
				fmt.Fprintln(s, indent+s.paint("36", "•")+"  "+cell)
			} else {
				fmt.Fprintf(s, "%s%s\n", indent, s.paint("2", fmt.Sprintf("Item %d", i+1)))
				s.value(entry, indent+"   ")
			}
		}
	default:
		cell, _ := scalar(value)
		fmt.Fprintln(s, indent+cell)
	}
}

func scalar(value any) (string, bool) {
	switch value := value.(type) {
	case nil:
		return "—", true
	case string:
		if value == "" {
			return "—", true
		}
		return terminalText(value), true
	case bool:
		if value {
			return "Yes", true
		}
		return "No", true
	case json.Number:
		return value.String(), true
	default:
		return "", false
	}
}

func fieldLabel(key string) string {
	key = strings.ReplaceAll(key, "_", " ")
	var label strings.Builder
	var prev rune
	for _, r := range key {
		if unicode.IsLower(prev) && unicode.IsUpper(r) {
			label.WriteByte(' ')
		}
		label.WriteRune(r)
		prev = r
	}
	words := strings.Fields(label.String())
	for i, word := range words {
		switch strings.ToLower(word) {
		case "id", "url", "cpu", "ram", "wasm", "http", "ip", "ui", "oci":
			words[i] = strings.ToUpper(word)
		default:
			if i == 0 {
				runes := []rune(word)
				runes[0] = unicode.ToUpper(runes[0])
				words[i] = string(runes)
			}
		}
	}
	return terminalText(strings.Join(words, " "))
}

// API values may include control characters. Keep them visible without
// letting them move the cursor, introduce new rows, or apply terminal styles.
func terminalText(value string) string {
	return strings.Map(func(r rune) rune {
		switch r {
		case '\n':
			return '↵'
		case '\r':
			return '␍'
		case '\t':
			return '⇥'
		default:
			if unicode.IsControl(r) || unicode.Is(unicode.Bidi_Control, r) || r == '\u2028' || r == '\u2029' {
				return '�'
			}
			return r
		}
	}, value)
}

func showProgress(cmd *cobra.Command, title, detail string) {
	out := cmd.ErrOrStderr()
	if outputFormat(cmd) != "json" && isTerminal(out) {
		styledOutput(out).heading("→", "36", title, terminalText(detail))
	}
}
