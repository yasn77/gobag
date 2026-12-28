package ui

import (
	"fmt"
	"io"
	"os"
	"strings"

	"charm.land/lipgloss/v2"
	"charm.land/lipgloss/v2/table"
)

// Theme defines the visual palette and styles for gobag CLI output.
type Theme struct {
	NoColor bool
	IsTTY   bool
	Out     io.Writer
	Err     io.Writer

	Brand     lipgloss.Style
	Subtitle  lipgloss.Style
	Success   lipgloss.Style
	Warn      lipgloss.Style
	Error     lipgloss.Style
	Muted     lipgloss.Style
	Bold      lipgloss.Style
	Key       lipgloss.Style
	Value     lipgloss.Style
	Panel     lipgloss.Style
	BadgePass lipgloss.Style
	BadgeWarn lipgloss.Style
	BadgeFail lipgloss.Style
}

// Default returns a Theme configured for os.Stdout/os.Stderr with automatic TTY and NO_COLOR detection.
func Default(noColor bool) *Theme {
	return New(os.Stdout, os.Stderr, noColor || os.Getenv("NO_COLOR") != "")
}

// New constructs a Theme writing to out/err.
func New(out, errOut io.Writer, noColor bool) *Theme {
	isTTY := isTerminal(out)
	if !isTTY {
		noColor = true
	}

	t := &Theme{
		NoColor: noColor,
		IsTTY:   isTTY,
		Out:     out,
		Err:     errOut,
	}

	if noColor {
		plain := lipgloss.NewStyle()
		t.Brand = plain
		t.Subtitle = plain
		t.Success = plain
		t.Warn = plain
		t.Error = plain
		t.Muted = plain
		t.Bold = plain
		t.Key = plain
		t.Value = plain
		t.Panel = plain
		t.BadgePass = plain
		t.BadgeWarn = plain
		t.BadgeFail = plain
		return t
	}

	t.Brand = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("#38BDF8"))
	t.Subtitle = lipgloss.NewStyle().Foreground(lipgloss.Color("#94A3B8"))
	t.Success = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("#10B981"))
	t.Warn = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("#F59E0B"))
	t.Error = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("#EF4444"))
	t.Muted = lipgloss.NewStyle().Foreground(lipgloss.Color("#64748B"))
	t.Bold = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("#F8FAFC"))
	t.Key = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("#7DD3FC"))
	t.Value = lipgloss.NewStyle().Foreground(lipgloss.Color("#E2E8F0"))
	t.Panel = lipgloss.NewStyle().
		Border(lipgloss.RoundedBorder()).
		BorderForeground(lipgloss.Color("#334155")).
		Padding(0, 1)
	t.BadgePass = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("#022C22")).Background(lipgloss.Color("#34D399")).Padding(0, 1)
	t.BadgeWarn = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("#451A03")).Background(lipgloss.Color("#FBBF24")).Padding(0, 1)
	t.BadgeFail = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("#450A0A")).Background(lipgloss.Color("#F87171")).Padding(0, 1)
	return t
}

func isTerminal(w io.Writer) bool {
	f, ok := w.(*os.File)
	if !ok {
		return false
	}
	fi, err := f.Stat()
	if err != nil {
		return false
	}
	return (fi.Mode() & os.ModeCharDevice) != 0
}

// Header prints a styled section title and optional subtitle.
func (t *Theme) Header(title, subtitle string) {
	line := t.Brand.Render(title)
	if subtitle != "" {
		line += "  " + t.Subtitle.Render(subtitle)
	}
	if t.NoColor {
		_, _ = lipgloss.Fprintln(t.Out, line)
		return
	}
	_, _ = lipgloss.Fprintln(t.Out, t.Panel.Render(line))
}

// PrintSuccess prints a styled success line.
func (t *Theme) PrintSuccess(format string, args ...any) {
	msg := fmt.Sprintf(format, args...)
	_, _ = lipgloss.Fprintf(t.Out, "%s %s\n", t.Success.Render("✓"), msg)
}

// PrintWarn prints a styled warning line.
func (t *Theme) PrintWarn(format string, args ...any) {
	msg := fmt.Sprintf(format, args...)
	_, _ = lipgloss.Fprintf(t.Out, "%s %s\n", t.Warn.Render("!"), msg)
}

// PrintInfo prints an informational line.
func (t *Theme) PrintInfo(format string, args ...any) {
	msg := fmt.Sprintf(format, args...)
	_, _ = lipgloss.Fprintf(t.Out, "%s %s\n", t.Brand.Render("•"), msg)
}

// PrintError prints a styled error line with an optional actionable hint.
func (t *Theme) PrintError(msg, hint string) {
	_, _ = lipgloss.Fprintf(t.Err, "%s %s\n", t.Error.Render("✗"), msg)
	if hint != "" {
		_, _ = lipgloss.Fprintf(t.Err, "  %s %s\n", t.Muted.Render("Hint:"), hint)
	}
}

// KV represents a key-value pair for detail cards.
type KV struct {
	Key   string
	Value string
}

// PrintCard renders a titled key-value detail card.
func (t *Theme) PrintCard(title string, items []KV) {
	var b strings.Builder
	if title != "" {
		b.WriteString(t.Brand.Render(title))
		b.WriteString("\n")
	}
	maxKey := 0
	for _, item := range items {
		if len(item.Key) > maxKey {
			maxKey = len(item.Key)
		}
	}
	for i, item := range items {
		pad := strings.Repeat(" ", maxKey-len(item.Key))
		b.WriteString(t.Key.Render(item.Key + ":" + pad))
		b.WriteString(" ")
		b.WriteString(t.Value.Render(item.Value))
		if i < len(items)-1 {
			b.WriteString("\n")
		}
	}
	if t.NoColor {
		_, _ = lipgloss.Fprintln(t.Out, b.String())
		return
	}
	_, _ = lipgloss.Fprintln(t.Out, t.Panel.Render(b.String()))
}

// PrintTable renders a styled data table.
func (t *Theme) PrintTable(headers []string, rows [][]string) {
	if len(rows) == 0 {
		_, _ = lipgloss.Fprintln(t.Out, t.Muted.Render("(no items)"))
		return
	}

	tbl := table.New().
		Headers(headers...).
		Rows(rows...)

	if t.NoColor {
		tbl = tbl.Border(lipgloss.ASCIIBorder())
	} else {
		tbl = tbl.
			Border(lipgloss.RoundedBorder()).
			BorderStyle(lipgloss.NewStyle().Foreground(lipgloss.Color("#334155"))).
			StyleFunc(func(row, _ int) lipgloss.Style {
				if row == table.HeaderRow {
					return lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("#38BDF8")).Padding(0, 1)
				}
				if row%2 == 1 {
					return lipgloss.NewStyle().Foreground(lipgloss.Color("#CBD5E1")).Padding(0, 1)
				}
				return lipgloss.NewStyle().Foreground(lipgloss.Color("#F8FAFC")).Padding(0, 1)
			})
	}
	_, _ = lipgloss.Fprintln(t.Out, tbl.Render())
}

// BarItem represents one row in a horizontal visual bar chart.
type BarItem struct {
	Label string
	Value int64
	Extra string
}

// PrintBarChart renders a visual breakdown bar chart (e.g., storage by ecosystem).
func (t *Theme) PrintBarChart(title string, items []BarItem, barWidth int) {
	if barWidth <= 0 {
		barWidth = 28
	}
	var maxVal int64
	var maxLabel int
	for _, it := range items {
		if it.Value > maxVal {
			maxVal = it.Value
		}
		if len(it.Label) > maxLabel {
			maxLabel = len(it.Label)
		}
	}

	var b strings.Builder
	if title != "" {
		b.WriteString(t.Brand.Render(title))
		b.WriteString("\n")
	}
	for i, it := range items {
		filled := 0
		if maxVal > 0 {
			filled = int(float64(it.Value) / float64(maxVal) * float64(barWidth))
			if filled == 0 && it.Value > 0 {
				filled = 1
			}
		}
		empty := barWidth - filled
		barStr := strings.Repeat("█", filled) + strings.Repeat("░", empty)
		if !t.NoColor {
			barStr = t.Brand.Render(strings.Repeat("█", filled)) + t.Muted.Render(strings.Repeat("░", empty))
		}
		pad := strings.Repeat(" ", maxLabel-len(it.Label))
		line := fmt.Sprintf("%s%s  %s  %8s", t.Key.Render(it.Label), pad, barStr, HumanBytes(it.Value))
		if it.Extra != "" {
			line += "  " + t.Muted.Render(it.Extra)
		}
		b.WriteString(line)
		if i < len(items)-1 {
			b.WriteString("\n")
		}
	}
	if t.NoColor {
		_, _ = lipgloss.Fprintln(t.Out, b.String())
		return
	}
	_, _ = lipgloss.Fprintln(t.Out, t.Panel.Render(b.String()))
}

// HumanBytes formats a byte count using IEC units (KiB, MiB, GiB).
func HumanBytes(n int64) string {
	if n < 0 {
		return "0 B"
	}
	const unit = 1024
	if n < unit {
		return fmt.Sprintf("%d B", n)
	}
	div, exp := int64(unit), 0
	for v := n / unit; v >= unit; v /= unit {
		div *= unit
		exp++
	}
	units := []string{"KiB", "MiB", "GiB", "TiB", "PiB"}
	if exp >= len(units) {
		exp = len(units) - 1
	}
	return fmt.Sprintf("%.1f %s", float64(n)/float64(div), units[exp])
}
