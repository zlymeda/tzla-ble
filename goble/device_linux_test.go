package goble

import (
	"os"
	"path/filepath"
	"testing"
)

func TestResolveIDAutoPicksHostAdapter(t *testing.T) {
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "hci1"), 0o755); err != nil {
		t.Fatal(err)
	}
	if got := resolveID("auto", dir); got != "hci1" {
		t.Fatalf("got %q, want hci1", got)
	}
}

func TestResolveIDAutoWithoutAdapterLeavesChoiceToLibrary(t *testing.T) {
	if got := resolveID("auto", t.TempDir()); got != "" {
		t.Fatalf("got %q, want empty", got)
	}
}

func TestResolveIDKeepsExplicitName(t *testing.T) {
	if got := resolveID("hci2", t.TempDir()); got != "hci2" {
		t.Fatalf("got %q, want hci2", got)
	}
}
