package tui

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/yasn77/gobag/internal/store"
)

func sendKey(m Model, k string) Model {
	next, _ := m.Update(tea.KeyPressMsg{Code: []rune(k)[0], Text: k})
	return next.(Model)
}

func sendSpecial(m Model, kt rune) Model {
	next, _ := m.Update(tea.KeyPressMsg{Code: kt})
	return next.(Model)
}

func TestTUINavigationSearchFilterDeleteVerify(t *testing.T) {
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st.Close() }()

	d1, sz1, _ := st.PutBlob(strings.NewReader("payload-one"))
	d2, sz2, _ := st.PutBlob(strings.NewReader("payload-two-bigger"))
	_ = st.UpsertArtifact(&store.Artifact{Ecosystem: "pypi", Name: "requests", Version: "2.32.3", Filename: "requests.whl", BlobSHA256: d1, SizeBytes: sz1, ServePath: "/pypi/files/requests/requests.whl"})
	_ = st.UpsertArtifact(&store.Artifact{Ecosystem: "npm", Name: "lodash", Version: "4.17.21", Filename: "lodash.tgz", BlobSHA256: d2, SizeBytes: sz2, ServePath: "/npm/lodash/-/lodash.tgz"})
	_ = st.RecordMiss("pypi", "GET", "/pypi/simple/missing/", "")

	m := New(st, "test-bag", false)
	if m.Init() != nil {
		t.Fatal("expected nil Init cmd")
	}
	res, _ := m.Update(tea.WindowSizeMsg{Width: 120, Height: 40})
	m = res.(Model)

	view := m.View().Content
	if !strings.Contains(view, "requests") || !strings.Contains(view, "lodash") {
		t.Fatalf("expected packages in initial view:\n%s", view)
	}

	// Move down/up & toggle detail pane
	m = sendKey(m, "j")
	m = sendSpecial(m, tea.KeyEnter)
	if !strings.Contains(m.View().Content, "SHA-256:") {
		t.Fatalf("expected detail pane with SHA-256")
	}
	m = sendKey(m, "k")

	// Live search & backspace
	m = sendKey(m, "/")
	m = sendKey(m, "l")
	m = sendKey(m, "o")
	if len(m.items) != 1 || m.items[0].Name != "lodash" {
		t.Fatalf("expected search filter to match lodash, got %+v", m.items)
	}
	m = sendSpecial(m, tea.KeyBackspace)
	m = sendSpecial(m, tea.KeyBackspace)
	m = sendSpecial(m, tea.KeyEsc)

	// Ecosystem filter cycle
	m = sendKey(m, "f")
	if m.ecoIdx != 1 {
		t.Fatalf("expected ecoIdx=1, got %d", m.ecoIdx)
	}
	for m.ecoIdx != 0 {
		m = sendKey(m, "f")
	}

	// Verify & GC & Refresh
	m = sendKey(m, "v")
	if !strings.Contains(m.statusMsg, "all OK") {
		t.Fatalf("unexpected verify status: %q", m.statusMsg)
	}
	m = sendKey(m, "g")
	m = sendKey(m, "r")

	// Storage tab & Misses tab + clear misses
	m = sendKey(m, "2")
	if !strings.Contains(m.View().Content, "Unique Blobs:") {
		t.Fatalf("expected storage summary in tab 2")
	}
	m = sendKey(m, "3")
	if !strings.Contains(m.View().Content, "/pypi/simple/missing/") {
		t.Fatalf("expected miss in tab 3")
	}
	m = sendKey(m, "c")
	if len(m.misses) != 0 {
		t.Fatalf("expected misses cleared")
	}

	// Tab cycling & delete flow (cancel then confirm)
	m = sendKey(m, "1")
	m = sendSpecial(m, tea.KeyTab)
	m = sendKey(m, "1")
	m = sendKey(m, "d")
	m = sendKey(m, "n")
	if len(m.items) != 2 {
		t.Fatalf("cancel delete should keep 2 items")
	}
	m = sendKey(m, "d")
	m = sendKey(m, "y")
	if len(m.items) != 1 {
		t.Fatalf("confirmed delete should leave 1 item, got %d", len(m.items))
	}

	// Read-only archive guards
	ro := New(st, "arch.tar.zst", true)
	ro = sendKey(ro, "d")
	if !strings.Contains(ro.statusMsg, "read-only") {
		t.Fatalf("expected read-only delete warning, got %q", ro.statusMsg)
	}
	ro = sendKey(ro, "g")
	if !strings.Contains(ro.statusMsg, "read-only") {
		t.Fatalf("expected read-only GC warning, got %q", ro.statusMsg)
	}

	// Quit command & truncate helper
	if got := truncate("a-very-long-package-name", 8); len(got) == 0 || !strings.HasSuffix(got, "…") {
		t.Fatalf("unexpected truncate: %q", got)
	}
	_, cmd := m.Update(tea.KeyPressMsg{Code: 'q', Text: "q"})
	if cmd == nil {
		t.Fatal("expected tea.Quit command on 'q'")
	}
}
