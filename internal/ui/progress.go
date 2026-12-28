package ui

import (
	"fmt"
	"io"
	"sync"
	"time"

	"charm.land/bubbles/v2/progress"
	"charm.land/lipgloss/v2"
)

// ProgressBar renders rich visual progress for transfers, sync, pack/unpack, and verification.
type ProgressBar struct {
	mu      sync.Mutex
	theme   *Theme
	label   string
	total   int64
	current int64
	isBytes bool
	started time.Time
	bar     progress.Model
	done    bool
}

// NewProgressBar creates a progress bar for item counts or byte transfers.
func (t *Theme) NewProgressBar(label string, total int64, isBytes bool) *ProgressBar {
	opts := []progress.Option{
		progress.WithWidth(32),
	}
	if t.NoColor {
		opts = append(opts, progress.WithoutPercentage())
	} else {
		opts = append(opts, progress.WithColors(lipgloss.Color("#38BDF8"), lipgloss.Color("#10B981")))
	}
	return &ProgressBar{
		theme:   t,
		label:   label,
		total:   total,
		isBytes: isBytes,
		started: time.Now(),
		bar:     progress.New(opts...),
	}
}

// Set updates the current progress value and redraws on TTYs.
func (p *ProgressBar) Set(current int64, detail string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.done {
		return
	}
	p.current = current
	p.renderLocked(detail, false)
}

// Add increments progress by delta.
func (p *ProgressBar) Add(delta int64, detail string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.done {
		return
	}
	p.current += delta
	p.renderLocked(detail, false)
}

// Finish completes the progress bar and writes the final summary line.
func (p *ProgressBar) Finish(detail string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.done {
		return
	}
	if p.total > 0 && p.current < p.total {
		p.current = p.total
	}
	p.done = true
	p.renderLocked(detail, true)
}

func (p *ProgressBar) renderLocked(detail string, final bool) {
	var pct float64
	if p.total > 0 {
		pct = float64(p.current) / float64(p.total)
		if pct > 1 {
			pct = 1
		}
		if pct < 0 {
			pct = 0
		}
	} else if final {
		pct = 1
	}

	var countStr string
	if p.isBytes {
		if p.total > 0 {
			countStr = fmt.Sprintf("%s / %s", HumanBytes(p.current), HumanBytes(p.total))
		} else {
			countStr = HumanBytes(p.current)
		}
	} else {
		if p.total > 0 {
			countStr = fmt.Sprintf("%d/%d", p.current, p.total)
		} else {
			countStr = fmt.Sprintf("%d", p.current)
		}
	}

	elapsed := time.Since(p.started)
	speed := ""
	if p.isBytes && elapsed > 100*time.Millisecond && p.current > 0 {
		bps := int64(float64(p.current) / elapsed.Seconds())
		speed = " · " + HumanBytes(bps) + "/s"
	}

	if !p.theme.IsTTY {
		if final {
			_, _ = lipgloss.Fprintf(p.theme.Out, "✓ %s (%s%s) %s\n", p.label, countStr, speed, detail)
		}
		return
	}

	barView := p.bar.ViewAs(pct)
	suffix := countStr + speed
	if detail != "" {
		suffix += "  " + p.theme.Muted.Render(detail)
	}
	if final {
		_, _ = lipgloss.Fprintf(p.theme.Out, "\r\033[K%s %s  %s  %s\n",
			p.theme.Success.Render("✓"), p.theme.Bold.Render(p.label), barView, suffix)
		return
	}
	_, _ = lipgloss.Fprintf(p.theme.Out, "\r\033[K  %s  %s  %s",
		p.theme.Bold.Render(p.label), barView, suffix)
}

// ProgressReader wraps an io.Reader to report bytes read into a ProgressBar.
type ProgressReader struct {
	r      io.Reader
	bar    *ProgressBar
	detail string
}

// NewProgressReader wraps r so every Read increments bar.
func NewProgressReader(r io.Reader, bar *ProgressBar, detail string) io.Reader {
	if bar == nil {
		return r
	}
	return &ProgressReader{r: r, bar: bar, detail: detail}
}

func (pr *ProgressReader) Read(p []byte) (int, error) {
	n, err := pr.r.Read(p)
	if n > 0 {
		pr.bar.Add(int64(n), pr.detail)
	}
	return n, err
}
