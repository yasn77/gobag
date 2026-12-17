package tui

import (
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/yasn77/gobag/internal/store"
)

func TestSplashAlphaCurveAndRenderer(t *testing.T) {
	if splashAlpha(-1) != 0 || splashAlpha(splashTotalFrames) != 0 {
		t.Fatal("expected 0 alpha outside [0, splashTotalFrames)")
	}
	inStart := splashAlpha(0)
	hold := splashAlpha(splashFadeInFrames)
	outEnd := splashAlpha(splashTotalFrames - 1)
	if !(inStart > 0 && inStart < 1.0 && hold == 1.0 && outEnd < 0.2) {
		t.Fatalf("unexpected alpha curve: start=%f hold=%f end=%f", inStart, hold, outEnd)
	}

	img, err := decodeEmbeddedLogo()
	if err != nil || img == nil {
		t.Fatalf("decodeEmbeddedLogo failed: %v", err)
	}
	rendered := renderHalfBlockLogo(img, 24, 12, 1.0)
	if !strings.Contains(rendered, "▀") || !strings.Contains(rendered, "\x1b[38;2;") {
		t.Fatalf("expected ANSI true-colour half-block art, got len=%d", len(rendered))
	}
	if renderHalfBlockLogo(nil, 10, 5, 1.0) != "" || renderHalfBlockLogo(img, 0, 5, 1.0) != "" {
		t.Fatal("expected empty string for invalid inputs")
	}
	// Clamping alpha out of bounds
	if renderHalfBlockLogo(img, 8, 4, -0.5) == "" || renderHalfBlockLogo(img, 8, 4, 2.0) == "" {
		t.Fatal("expected non-empty clamped render")
	}
}

func TestSplashLifecycleAndSkip(t *testing.T) {
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st.Close() }()

	// Splash enabled by default via Options{NoSplash: false}
	m := NewWithOptions(st, "demo-bag", false, Options{NoSplash: false})
	if !m.splashActive {
		t.Fatal("expected splashActive=true when NoSplash=false")
	}
	if cmd := m.Init(); cmd == nil {
		t.Fatal("expected non-nil tick cmd from Init during splash")
	}
	splashView := m.View()
	if !strings.Contains(splashView, "gobag") || !strings.Contains(splashView, "press any key") {
		t.Fatalf("expected splash banner in view")
	}

	// Step through every animation frame until fade-out finishes automatically
	for i := 0; i < splashTotalFrames; i++ {
		next, _ := m.Update(splashTickMsg(time.Now()))
		m = next.(Model)
	}
	if m.splashActive {
		t.Fatal("expected splashActive=false after completing all fade-in/hold/fade-out frames")
	}
	// Extra tick after splash completes is a clean no-op
	next, cmd := m.Update(splashTickMsg(time.Now()))
	m = next.(Model)
	if cmd != nil || m.splashActive {
		t.Fatal("expected no-op on post-splash tick")
	}

	// Keypress skips splash immediately
	m2 := NewWithOptions(st, "demo-bag", false, Options{NoSplash: false})
	m2 = sendKey(m2, " ")
	if m2.splashActive {
		t.Fatal("expected spacebar to skip splash")
	}

	// 'q' during splash quits cleanly
	m3 := NewWithOptions(st, "demo-bag", false, Options{NoSplash: false})
	_, quitCmd := m3.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("q")})
	if quitCmd == nil {
		t.Fatal("expected tea.Quit on 'q' during splash")
	}
}
