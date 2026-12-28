package tui

import (
	"fmt"
	"image"
	"strings"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/yasn77/gobag/internal/store"
	"github.com/yasn77/gobag/internal/ui"
)

// Options controls TUI startup behaviour.
type Options struct {
	NoSplash bool
}

type tabKind int

const (
	tabPackages tabKind = iota
	tabStorage
	tabMisses
)

var ecosystemFilters = []string{"", "pypi", "npm", "terraform", "terraform_module", "helm", "oci", "git", "github_release", "url"}

// Model is the Bubble Tea interactive model for exploring and managing a gobag store.
type Model struct {
	store        *store.Store
	bagLabel     string
	readOnly     bool
	tab          tabKind
	width        int
	height       int
	items        []store.Artifact
	stats        store.Stats
	misses       []store.Miss
	cursor       int
	ecoIdx       int
	searching    bool
	searchTerm   string
	detailOpen   bool
	confirmDel   bool
	statusMsg    string
	splashActive bool
	splashFrame  int
	splashImg    image.Image
}

// New creates a new interactive TUI model backed by st with default options (no splash in direct unit construction).
func New(st *store.Store, bagLabel string, readOnly bool) Model {
	return NewWithOptions(st, bagLabel, readOnly, Options{NoSplash: true})
}

// NewWithOptions creates a TUI model honouring opts (including animated logo splash screen).
func NewWithOptions(st *store.Store, bagLabel string, readOnly bool, opts Options) Model {
	m := Model{
		store:    st,
		bagLabel: bagLabel,
		readOnly: readOnly,
		width:    100,
		height:   30,
	}
	if !opts.NoSplash {
		if img, err := decodeEmbeddedLogo(); err == nil {
			m.splashActive = true
			m.splashImg = img
		}
	}
	m.reload()
	return m
}

// Run launches the interactive Bubble Tea TUI program with the animated logo splash enabled.
func Run(st *store.Store, bagLabel string, readOnly bool) error {
	return RunWithOptions(st, bagLabel, readOnly, Options{})
}

// RunWithOptions launches the interactive Bubble Tea TUI program with custom Options.
func RunWithOptions(st *store.Store, bagLabel string, readOnly bool, opts Options) error {
	p := tea.NewProgram(NewWithOptions(st, bagLabel, readOnly, opts))
	_, err := p.Run()
	return err
}

func (m *Model) reload() {
	eco := ecosystemFilters[m.ecoIdx]
	items, err := m.store.List(store.ListFilter{
		Ecosystem: eco,
		Search:    m.searchTerm,
	})
	if err == nil {
		m.items = items
	}
	if m.cursor >= len(m.items) {
		m.cursor = max(0, len(m.items)-1)
	}
	if st, err := m.store.Stats(8); err == nil {
		m.stats = st
	}
	if ms, err := m.store.ListMisses(); err == nil {
		m.misses = ms
	}
}

func (m Model) Init() tea.Cmd {
	if m.splashActive {
		return nextSplashTick()
	}
	return nil
}

func (m Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width = msg.Width
		m.height = msg.Height
		return m, nil

	case splashTickMsg:
		if !m.splashActive {
			return m, nil
		}
		m.splashFrame++
		if m.splashFrame >= splashTotalFrames {
			m.splashActive = false
			return m, nil
		}
		return m, nextSplashTick()

	case tea.KeyPressMsg:
		key := msg.String()

		if m.splashActive {
			if key == "q" || key == "ctrl+c" {
				return m, tea.Quit
			}
			m.splashActive = false
			return m, nil
		}

		if m.searching {
			switch key {
			case "enter", "esc":
				m.searching = false
			case "backspace":
				if len(m.searchTerm) > 0 {
					m.searchTerm = m.searchTerm[:len(m.searchTerm)-1]
					m.reload()
				}
			default:
				if len(key) == 1 {
					m.searchTerm += key
					m.reload()
				}
			}
			return m, nil
		}

		if m.confirmDel {
			switch key {
			case "y", "Y":
				m.confirmDel = false
				if m.cursor < len(m.items) {
					target := m.items[m.cursor]
					n, rec, err := m.store.Delete(store.DeleteFilter{IDOrPattern: target.ID})
					if err != nil {
						m.statusMsg = fmt.Sprintf("Delete error: %v", err)
					} else {
						m.statusMsg = fmt.Sprintf("Removed %d artefact (%s), reclaimed %s", n, target.Name, ui.HumanBytes(rec))
						m.detailOpen = false
						m.reload()
					}
				}
			default:
				m.confirmDel = false
				m.statusMsg = "Delete cancelled"
			}
			return m, nil
		}

		switch key {
		case "q", "ctrl+c":
			return m, tea.Quit
		case "tab":
			m.tab = (m.tab + 1) % 3
		case "1":
			m.tab = tabPackages
		case "2":
			m.tab = tabStorage
		case "3":
			m.tab = tabMisses
		case "j", "down":
			if m.tab == tabPackages && m.cursor < len(m.items)-1 {
				m.cursor++
			}
		case "k", "up":
			if m.tab == tabPackages && m.cursor > 0 {
				m.cursor--
			}
		case "enter":
			if m.tab == tabPackages && len(m.items) > 0 {
				m.detailOpen = !m.detailOpen
			}
		case "/":
			if m.tab == tabPackages {
				m.searching = true
			}
		case "f":
			if m.tab == tabPackages {
				m.ecoIdx = (m.ecoIdx + 1) % len(ecosystemFilters)
				m.cursor = 0
				m.reload()
			}
		case "d":
			if m.tab == tabPackages && len(m.items) > 0 {
				if m.readOnly {
					m.statusMsg = "Bag is opened read-only (packed archive); unpack first to delete"
				} else {
					m.confirmDel = true
				}
			}
		case "g":
			if m.readOnly {
				m.statusMsg = "Bag is read-only; unpack first to run GC"
			} else {
				n, rec, err := m.store.GC()
				if err != nil {
					m.statusMsg = fmt.Sprintf("GC error: %v", err)
				} else {
					m.statusMsg = fmt.Sprintf("GC removed %d orphaned blob(s), reclaimed %s", n, ui.HumanBytes(rec))
					m.reload()
				}
			}
		case "v":
			res, err := m.store.Verify(nil)
			if err != nil {
				m.statusMsg = fmt.Sprintf("Verify error: %v", err)
			} else if res.OK() {
				m.statusMsg = fmt.Sprintf("Verified %d blob(s) across %d artefacts — all OK", res.CheckedBlobs, res.CheckedArtifacts)
			} else {
				m.statusMsg = fmt.Sprintf("Integrity issue: %d missing, %d corrupt blobs", len(res.MissingBlobs), len(res.CorruptBlobs))
			}
		case "c":
			if m.tab == tabMisses && !m.readOnly {
				_ = m.store.ClearMisses()
				m.statusMsg = "Cleared recorded misses"
				m.reload()
			}
		case "r":
			m.reload()
			m.statusMsg = "Refreshed bag view"
		}
	}
	return m, nil
}

func (m Model) View() tea.View {
	if m.splashActive {
		return altScreenView(m.renderSplash())
	}
	titleStyle := lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("#38BDF8"))
	mutedStyle := lipgloss.NewStyle().Foreground(lipgloss.Color("#94A3B8"))
	activeTab := lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("#022C22")).Background(lipgloss.Color("#38BDF8")).Padding(0, 1)
	inactiveTab := lipgloss.NewStyle().Foreground(lipgloss.Color("#CBD5E1")).Background(lipgloss.Color("#1E293B")).Padding(0, 1)
	selectedRow := lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("#0F172A")).Background(lipgloss.Color("#38BDF8"))
	boxStyle := lipgloss.NewStyle().Border(lipgloss.RoundedBorder()).BorderForeground(lipgloss.Color("#334155")).Padding(0, 1)

	var b strings.Builder
	modeTag := "rw"
	if m.readOnly {
		modeTag = "read-only archive"
	}
	fmt.Fprintf(&b, "%s  %s\n", titleStyle.Render("gobag explorer"), mutedStyle.Render(fmt.Sprintf("%s (%s · %d artefacts · %s)", m.bagLabel, modeTag, m.stats.ArtifactCount, ui.HumanBytes(m.stats.DiskBytes))))

	tabs := []struct {
		kind  tabKind
		label string
	}{
		{tabPackages, "1 Packages"},
		{tabStorage, "2 Storage"},
		{tabMisses, fmt.Sprintf("3 Misses (%d)", len(m.misses))},
	}
	var tabBar []string
	for _, tb := range tabs {
		if m.tab == tb.kind {
			tabBar = append(tabBar, activeTab.Render(tb.label))
		} else {
			tabBar = append(tabBar, inactiveTab.Render(tb.label))
		}
	}
	b.WriteString(strings.Join(tabBar, " "))
	b.WriteString("\n\n")

	switch m.tab {
	case tabPackages:
		ecoLabel := ecosystemFilters[m.ecoIdx]
		if ecoLabel == "" {
			ecoLabel = "all"
		}
		filterLine := fmt.Sprintf("Ecosystem: %s   Search: %q", ecoLabel, m.searchTerm)
		if m.searching {
			filterLine += "  (typing... Enter/Esc to finish)"
		}
		b.WriteString(mutedStyle.Render(filterLine) + "\n\n")

		if len(m.items) == 0 {
			b.WriteString(mutedStyle.Render("No matching artefacts in bag.\n"))
		} else {
			maxRows := max(5, m.height-14)
			start := 0
			if m.cursor >= maxRows {
				start = m.cursor - maxRows + 1
			}
			end := min(len(m.items), start+maxRows)
			for i := start; i < end; i++ {
				it := m.items[i]
				line := fmt.Sprintf(" %-12s %-15s %-28s %-12s %-13s %9s ",
					it.ID, truncate(it.Ecosystem, 15), truncate(it.Name, 28), truncate(it.Version, 12), truncate(it.Platform, 13), ui.HumanBytes(it.SizeBytes))
				if i == m.cursor {
					b.WriteString(selectedRow.Render(line) + "\n")
				} else {
					b.WriteString(line + "\n")
				}
			}
		}

		if m.detailOpen && m.cursor < len(m.items) {
			it := m.items[m.cursor]
			detail := fmt.Sprintf(
				"ID:         %s\nEcosystem:  %s\nName:       %s (%s)\nPlatform:   %s\nFilename:   %s\nSHA-256:    %s\nServe Path: %s\nSource URL: %s",
				it.ID, it.Ecosystem, it.Name, it.Version, it.Platform, it.Filename, it.BlobSHA256, it.ServePath, it.SourceURL,
			)
			b.WriteString("\n" + boxStyle.Render(detail) + "\n")
		}

		if m.confirmDel && m.cursor < len(m.items) {
			b.WriteString("\n" + lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("#F87171")).Render(
				fmt.Sprintf("Delete %s (%s)? Press [y] to confirm or any key to cancel.", m.items[m.cursor].Name, m.items[m.cursor].ID),
			) + "\n")
		}

	case tabStorage:
		summary := fmt.Sprintf("Artefacts: %d   Unique Blobs: %d   Logical: %s   On Disk: %s   Dedup Saved: %s",
			m.stats.ArtifactCount, m.stats.UniqueBlobs, ui.HumanBytes(m.stats.LogicalBytes), ui.HumanBytes(m.stats.DiskBytes), ui.HumanBytes(m.stats.DedupSavedBytes))
		b.WriteString(boxStyle.Render(summary) + "\n\n")
		var maxBytes int64
		for _, es := range m.stats.ByEcosystem {
			if es.TotalBytes > maxBytes {
				maxBytes = es.TotalBytes
			}
		}
		for _, es := range m.stats.ByEcosystem {
			filled := 0
			if maxBytes > 0 {
				filled = int(float64(es.TotalBytes) / float64(maxBytes) * 28)
				if filled == 0 && es.TotalBytes > 0 {
					filled = 1
				}
			}
			bar := strings.Repeat("█", filled) + strings.Repeat("░", 28-filled)
			fmt.Fprintf(&b, " %-16s %s  %9s  (%d items)\n", es.Ecosystem, bar, ui.HumanBytes(es.TotalBytes), es.Count)
		}

	case tabMisses:
		if len(m.misses) == 0 {
			b.WriteString(mutedStyle.Render("No offline cache misses recorded.\n"))
		} else {
			for _, ms := range m.misses {
				fmt.Fprintf(&b, " %-14s %-6s %-48s (x%d)\n", ms.Ecosystem, ms.Method, truncate(ms.Path, 48), ms.Count)
			}
		}
	}

	b.WriteString("\n")
	if m.statusMsg != "" {
		b.WriteString(lipgloss.NewStyle().Foreground(lipgloss.Color("#34D399")).Render("→ "+m.statusMsg) + "\n")
	}
	b.WriteString(mutedStyle.Render("Keys: Tab/1-3 switch views · j/k move · Enter details · / search · f filter · d delete · v verify · g gc · c clear misses · r refresh · q quit"))
	return altScreenView(b.String())
}

func altScreenView(content string) tea.View {
	v := tea.NewView(content)
	v.AltScreen = true
	return v
}

func truncate(s string, maxLen int) string {
	if len(s) <= maxLen || maxLen <= 1 {
		return s
	}
	return s[:maxLen-1] + "…"
}
