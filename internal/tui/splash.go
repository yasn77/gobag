package tui

import (
	"bytes"
	_ "embed"
	"fmt"
	"image"
	_ "image/png"
	"math"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/yasn77/gobag/internal/version"
)

//go:embed assets/logo.png
var embeddedLogoPNG []byte

const (
	splashFadeInFrames  = 12
	splashHoldFrames    = 12
	splashFadeOutFrames = 12
	splashTotalFrames   = splashFadeInFrames + splashHoldFrames + splashFadeOutFrames
	splashFrameInterval = 35 * time.Millisecond
)

type splashTickMsg time.Time

func nextSplashTick() tea.Cmd {
	return tea.Tick(splashFrameInterval, func(t time.Time) tea.Msg {
		return splashTickMsg(t)
	})
}

// splashAlpha computes a smooth [0, 1] fade-in -> hold -> fade-out envelope for frame.
func splashAlpha(frame int) float64 {
	if frame < 0 || frame >= splashTotalFrames {
		return 0
	}
	if frame < splashFadeInFrames {
		t := float64(frame+1) / float64(splashFadeInFrames)
		inv := 1 - t
		// Smooth cubic ease-out fade-in.
		return 1 - inv*inv*inv
	}
	if frame < splashFadeInFrames+splashHoldFrames {
		return 1.0
	}
	outFrame := frame - (splashFadeInFrames + splashHoldFrames)
	t := float64(outFrame+1) / float64(splashFadeOutFrames)
	// Smooth cubic ease-in fade-out.
	return 1 - t*t*t
}

func decodeEmbeddedLogo() (image.Image, error) {
	img, _, err := image.Decode(bytes.NewReader(embeddedLogoPNG))
	return img, err
}

// renderHalfBlockLogo renders img using Unicode half-blocks (▀/▄) with 24-bit ANSI colours
// scaled by alpha in [0, 1] for smooth terminal fade-in / fade-out transitions.
func renderHalfBlockLogo(img image.Image, cols, rows int, alpha float64) string {
	if img == nil || cols <= 0 || rows <= 0 {
		return ""
	}
	if alpha < 0 {
		alpha = 0
	}
	if alpha > 1 {
		alpha = 1
	}

	bounds := img.Bounds()
	srcW := bounds.Dx()
	srcH := bounds.Dy()
	if srcW <= 0 || srcH <= 0 {
		return ""
	}

	pxH := rows * 2
	sample := func(x, y int) (r, g, b uint8, opaque bool) {
		sx := bounds.Min.X + (x*srcW)/cols
		sy := bounds.Min.Y + (y*srcH)/pxH
		cr, cg, cb, ca := img.At(sx, sy).RGBA()
		if ca < 0x4000 {
			return 0, 0, 0, false
		}
		// Un-premultiply and scale by splash alpha.
		fa := float64(ca) / 65535.0
		fr := math.Min(255, (float64(cr)/257.0)/fa) * alpha
		fg := math.Min(255, (float64(cg)/257.0)/fa) * alpha
		fb := math.Min(255, (float64(cb)/257.0)/fa) * alpha
		return uint8(fr), uint8(fg), uint8(fb), true
	}

	var out strings.Builder
	for row := 0; row < rows; row++ {
		yTop := row * 2
		yBot := yTop + 1
		for col := 0; col < cols; col++ {
			tr, tg, tb, topOK := sample(col, yTop)
			br, bg, bb, botOK := sample(col, yBot)
			switch {
			case topOK && botOK:
				fmt.Fprintf(&out, "\x1b[38;2;%d;%d;%dm\x1b[48;2;%d;%d;%dm▀", tr, tg, tb, br, bg, bb)
			case topOK:
				fmt.Fprintf(&out, "\x1b[0m\x1b[38;2;%d;%d;%dm▀", tr, tg, tb)
			case botOK:
				fmt.Fprintf(&out, "\x1b[0m\x1b[38;2;%d;%d;%dm▄", br, bg, bb)
			default:
				out.WriteString("\x1b[0m ")
			}
		}
		out.WriteString("\x1b[0m")
		if row < rows-1 {
			out.WriteByte('\n')
		}
	}
	return out.String()
}

func (m Model) renderSplash() string {
	alpha := splashAlpha(m.splashFrame)

	// Fit logo nicely to current terminal dimensions while preserving square aspect ratio
	// (each terminal cell is ~2px tall via half-blocks, so cols == rows*2 is square!).
	maxRows := min(18, max(8, m.height-8))
	maxCols := min(maxRows*2, max(16, m.width-6))
	rows := maxCols / 2
	cols := rows * 2

	art := renderHalfBlockLogo(m.splashImg, cols, rows, alpha)

	brandHex := scaledHex(56, 189, 248, alpha)
	subHex := scaledHex(148, 163, 184, alpha)
	hintHex := scaledHex(100, 116, 139, alpha)

	title := lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color(brandHex)).Render("gobag")
	ver := lipgloss.NewStyle().Foreground(lipgloss.Color(subHex)).Render(" · " + version.Version + " · portable offline dependency registry")
	hint := lipgloss.NewStyle().Foreground(lipgloss.Color(hintHex)).Render("press any key to continue")

	block := lipgloss.JoinVertical(lipgloss.Center, art, "", title+ver, hint)
	return lipgloss.Place(m.width, m.height, lipgloss.Center, lipgloss.Center, block)
}

func scaledHex(r, g, b uint8, alpha float64) string {
	return fmt.Sprintf("#%02x%02x%02x",
		uint8(float64(r)*alpha),
		uint8(float64(g)*alpha),
		uint8(float64(b)*alpha),
	)
}
