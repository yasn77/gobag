package ui

import (
	"bytes"
	"strings"
	"testing"
)

func TestHumanBytes(t *testing.T) {
	cases := []struct {
		in   int64
		want string
	}{
		{-5, "0 B"},
		{0, "0 B"},
		{512, "512 B"},
		{1024, "1.0 KiB"},
		{1536, "1.5 KiB"},
		{1048576, "1.0 MiB"},
		{1073741824, "1.0 GiB"},
	}
	for _, tc := range cases {
		if got := HumanBytes(tc.in); got != tc.want {
			t.Errorf("HumanBytes(%d) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestThemeRendering(t *testing.T) {
	if Default(true) == nil {
		t.Fatal("Default(true) returned nil")
	}
	var out, errBuf bytes.Buffer
	th := New(&out, &errBuf, true)

	th.Header("gobag", "offline registry")
	th.PrintSuccess("stored %d items", 3)
	th.PrintWarn("cache miss %s", "foo")
	th.PrintInfo("listening on %s", "127.0.0.1:8080")
	th.PrintError("failed to open bag", "check --bag path")
	th.PrintCard("Summary", []KV{{Key: "Total", Value: "3"}, {Key: "Size", Value: "1.0 MiB"}})
	th.PrintTable([]string{"Name", "Version"}, [][]string{{"k9s", "v0.32.5"}})
	th.PrintTable([]string{"Name"}, nil)
	th.PrintBarChart("Storage", []BarItem{
		{Label: "pypi", Value: 2048, Extra: "2 items"},
		{Label: "npm", Value: 1024, Extra: "1 item"},
		{Label: "urls", Value: 10, Extra: "1 item"},
	}, 20)

	gotOut := out.String()
	for _, want := range []string{"gobag", "stored 3 items", "cache miss foo", "listening on 127.0.0.1:8080", "Summary", "k9s", "(no items)", "Storage", "2.0 KiB"} {
		if !strings.Contains(gotOut, want) {
			t.Errorf("expected output to contain %q, got:\n%s", want, gotOut)
		}
	}
	gotErr := errBuf.String()
	if !strings.Contains(gotErr, "failed to open bag") || !strings.Contains(gotErr, "Hint:") {
		t.Errorf("unexpected error output: %q", gotErr)
	}
}

func TestColorThemeAndProgress(t *testing.T) {
	var out, errBuf bytes.Buffer
	th := New(&out, &errBuf, false)
	// Force colour styles on non-TTY buffer to exercise coloured rendering paths.
	th.NoColor = false
	th.IsTTY = true
	th.Header("gobag", "coloured")
	th.PrintCard("Detail", []KV{{Key: "SHA", Value: "abc"}})
	th.PrintTable([]string{"A", "B"}, [][]string{{"1", "2"}, {"3", "4"}})
	th.PrintBarChart("Disk", []BarItem{{Label: "helm", Value: 4096}}, 0)

	pb := th.NewProgressBar("Downloading", 10, true)
	pb.Set(5, "halfway")
	pb.Add(2, "more")
	pr := NewProgressReader(strings.NewReader("abc"), pb, "reading")
	buf := make([]byte, 3)
	if _, err := pr.Read(buf); err != nil {
		t.Fatalf("read failed: %v", err)
	}
	pb.Finish("done")
	pb.Set(10, "ignored after finish")
	pb.Add(1, "ignored")
	pb.Finish("ignored")

	if !strings.Contains(out.String(), "Downloading") {
		t.Errorf("expected progress bar output, got: %s", out.String())
	}

	// Non-TTY progress bar path
	var plainOut bytes.Buffer
	plain := New(&plainOut, &errBuf, true)
	pb2 := plain.NewProgressBar("Packing", 4, false)
	pb2.Set(2, "half")
	pb2.Finish("complete")
	if !strings.Contains(plainOut.String(), "Packing") {
		t.Errorf("expected plain progress output, got: %s", plainOut.String())
	}
	if NewProgressReader(strings.NewReader("x"), nil, "") == nil {
		t.Fatal("expected non-nil reader when bar is nil")
	}
}
