package remote

import (
	"strings"
	"testing"

	"github.com/charmbracelet/lipgloss"
)

func TestRenderBar(t *testing.T) {
	got := renderBar("sending", 1, 4, "brasa/static/x.png", 80)
	want := "  sending   1/4 ━━━━━─────────────── brasa/static/x.png"
	if got != want {
		t.Errorf("got  %q\nwant %q", got, want)
	}
}

func TestRenderBarFull(t *testing.T) {
	got := renderBar("hashing", 4, 4, "", 80)
	if !strings.Contains(got, strings.Repeat("━", barWidth)) || strings.Contains(got, "─") {
		t.Errorf("a finished bar should be all filled: %q", got)
	}
}

// A redrawn line that wraps can't be redrawn: \r only returns to the start of
// the last row, so every update would leave a copy behind.
func TestRenderBarNeverWraps(t *testing.T) {
	long := strings.Repeat("deep/", 40) + "file.txt"
	for _, width := range []int{20, 40, 80} {
		if got := renderBar("receiving", 12, 3400, long, width); lipgloss.Width(got) >= width {
			t.Errorf("width %d: line is %d wide: %q", width, lipgloss.Width(got), got)
		}
	}
}
