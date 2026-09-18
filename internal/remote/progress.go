package remote

import (
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"golang.org/x/term"
)

const (
	barWidth = 20
	// redrawEvery keeps a fast run from spending its time on the terminal.
	redrawEvery = 80 * time.Millisecond
)

// live is the one line of "still working" a long plant or harvest shows while
// it runs. It goes to stderr and only to a terminal, so piped output is exactly
// the report and nothing else.
var live = newProgress(os.Stderr)

type progress struct {
	w     io.Writer
	on    bool
	width int
	drawn time.Time
}

func newProgress(f *os.File) *progress {
	width, _, err := term.GetSize(int(f.Fd()))
	return &progress{w: f, on: err == nil && width > 0, width: width}
}

// say replaces the line with a plain message, for steps with nothing to count.
func (p *progress) say(msg string) {
	if p.on {
		fmt.Fprintf(p.w, "\r\033[K  %s", cut(msg, p.width-3))
	}
}

// step redraws the bar, though not more often than the eye can follow; the
// last step always lands, so a finished bar never reads as stalled.
func (p *progress) step(verb string, done, total int, name string) {
	if !p.on || (done < total && time.Since(p.drawn) < redrawEvery) {
		return
	}
	p.drawn = time.Now()
	fmt.Fprint(p.w, "\r\033[K"+renderBar(verb, done, total, name, p.width))
}

// clear leaves the line empty for whatever prints next.
func (p *progress) clear() {
	if p.on {
		fmt.Fprint(p.w, "\r\033[K")
	}
}

// renderBar lays out one line of progress, always narrower than width: a line
// that wraps can't be redrawn in place.
func renderBar(verb string, done, total int, name string, width int) string {
	filled := 0
	if total > 0 {
		filled = barWidth * done / total
	}
	count := fmt.Sprintf("%*d/%d", len(fmt.Sprint(total)), done, total)
	bar := strings.Repeat("━", filled) + strings.Repeat("─", barWidth-filled)
	line := fmt.Sprintf("  %-9s %s %s", verb, count, bar)

	if room := width - 1 - len([]rune(line)) - 1; name != "" && room >= 8 {
		line += " " + tail(name, room)
	}
	return cut(line, width-1)
}

// tail keeps the end of a path, the part that says which file it is.
func tail(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return "…" + string(r[len(r)-n+1:])
}

func cut(s string, n int) string {
	r := []rune(s)
	if n < 0 {
		return ""
	}
	if len(r) <= n {
		return s
	}
	return string(r[:n])
}
