package remote

import (
	"fmt"
	"maps"
	"os"
	"path"
	"slices"
	"sort"
	"strings"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/lipgloss/table"
	"golang.org/x/term"
)

// labels name each bucket in the voice of the verb that produced it. status
// reckons exactly as harvest does, so it shares the buckets but not the tense.
var labels = map[string]map[string]string{
	"plant": {
		"Push":      "pushed",
		"Blocked":   "left alone (the agent has changed these — harvest first)",
		"Gone":      "removed on remote (not re-sent)",
		"LocalGone": "gone from your side (the remote copy is untouched)",
	},
	"harvest": {
		"Take": "collected",
		"Park": "parked (changed on both sides — your file is untouched)",
		"Left": "left on remote (nothing here was planted)",
		"Gone": "removed on remote (nothing deleted here)",
	},
	"status": {
		"Take":      "waiting to be collected",
		"Park":      "changed on both sides",
		"Left":      "on remote, in nothing you planted",
		"Gone":      "removed on remote",
		"Push":      "changed here (plant sends these)",
		"Blocked":   "changed by the agent",
		"LocalGone": "gone from your side",
	},
}

// headingStyles colour the bucket headings, and only those: a file name has to
// survive being copied out of the terminal, and a report that is being read by
// something other than a person should read the same either way. lipgloss drops
// the styling by itself when stdout is not a terminal.
var headingStyles = map[string]lipgloss.Style{
	// The ordinary flow, in whichever direction the verb runs.
	"Take": lipgloss.NewStyle().Foreground(lipgloss.Color("2")),
	"Push": lipgloss.NewStyle().Foreground(lipgloss.Color("2")),

	// Both sides moved, so something is owed a decision.
	"Park":    lipgloss.NewStyle().Foreground(lipgloss.Color("3")),
	"Blocked": lipgloss.NewStyle().Foreground(lipgloss.Color("3")),

	// Nothing to do, said out loud so it cannot be mistaken for silence.
	"Left":      lipgloss.NewStyle().Faint(true),
	"Gone":      lipgloss.NewStyle().Faint(true),
	"LocalGone": lipgloss.NewStyle().Faint(true),
}

// marks give each bucket a shape to find it by. The report is read by someone
// scanning for one of them -- what came back, what is contested -- rather than
// front to back, and a glyph is found faster than a sentence.
var marks = map[string]string{
	"Take":      "📥",
	"Push":      "📤",
	"Park":      "⚠️",
	"Blocked":   "✋",
	"Left":      "🧳",
	"Gone":      "🗑️",
	"LocalGone": "🕳️",
}

const (
	// garlicMark heads a report the way it heads the board.
	garlicMark = "🧄"

	// reportIndent is how far the file names sit from the margin, deepening by
	// bulbIndent when a report spans more than one bulb. gutter is the space
	// between two columns of names.
	reportIndent = 5
	bulbIndent   = 2
	gutter       = 2

	// fallbackWidth is what a report assumes when nobody is watching -- piped
	// into a file or a pager, it still has to wrap somewhere.
	fallbackWidth = 80

	// ruleFloor keeps the rules from shrinking to a dash beside a short header,
	// and ruleCeiling keeps them from crossing a very wide terminal end to end.
	ruleFloor   = 40
	ruleCeiling = 80
)

var (
	ruleStyle = lipgloss.NewStyle().Faint(true)
	bulbStyle = lipgloss.NewStyle().Bold(true)
)

// rule is the line that frames the report, as wide as the header it sits under
// and never wider than the terminal.
func rule(header, width int) string {
	length := max(header, ruleFloor)
	length = min(length, min(width, ruleCeiling))
	return ruleStyle.Render(strings.Repeat("─", length))
}

func report(verb, target, where string, p Plan) {
	fmt.Print(renderReport(verb, target, where, p))
}

func renderReport(verb, target, where string, p Plan) string {
	return renderReportAt(verb, target, where, p, terminalWidth())
}

func reportHeader(verb, target, where string) string {
	if target == "" {
		target = "(everything)"
	}
	return fmt.Sprintf("%s %s @ %s", garlicMark+" "+verb, target, where)
}

// terminalWidth is the room the report has to lay names out in.
func terminalWidth() int {
	w, _, err := term.GetSize(int(os.Stdout.Fd()))
	if err != nil || w <= 0 {
		return fallbackWidth
	}
	return w
}

// renderReportAt is renderReport with the width handed in, which is the only
// way to test a layout that otherwise depends on whoever is looking at it.
func renderReportAt(verb, target, where string, p Plan, width int) string {
	var b strings.Builder

	header := reportHeader(verb, target, where)
	fmt.Fprintf(&b, "%s\n%s\n", header, rule(lipgloss.Width(header), width))

	// Each bucket is the names it shows and the count its heading gives. What
	// nobody planted is folded per folder, so those two differ.
	buckets := []struct {
		key   string
		paths []string
		count int
	}{
		{"Take", p.Take, len(p.Take)},
		{"Push", p.Push, len(p.Push)},
		{"Park", p.Park, len(p.Park)},
		{"Blocked", p.Blocked, len(p.Blocked)},
		{"Left", foldLeft(p.Left, p.Repos, target), len(p.Left) + len(p.Repos)},
		{"Gone", p.Gone, len(p.Gone)},
		{"LocalGone", p.LocalGone, len(p.LocalGone)},
	}

	// Whether to split by bulb is decided once, for the whole report: a shape
	// that changed from bucket to bucket would read as a distinction rather
	// than as the absence of one.
	split := false
	seen := map[string]bool{}
	for _, bucket := range buckets {
		for _, rel := range bucket.paths {
			bulb, _, _ := strings.Cut(rel, "/")
			seen[bulb] = true
		}
	}
	if len(seen) > 1 {
		split = true
	}

	empty := true
	for _, bucket := range buckets {
		label, named := labels[verb][bucket.key]
		if len(bucket.paths) == 0 || !named {
			continue
		}
		empty = false

		heading := fmt.Sprintf("%s %s (%d)", marks[bucket.key], label, bucket.count)
		fmt.Fprintf(&b, "\n  %s\n", headingStyles[bucket.key].Render(heading))
		if split {
			b.WriteString(byBulb(bucket.paths, width))
			continue
		}
		b.WriteString(columns(shorten(bucket.paths, target), reportIndent, width))
	}

	if synced := syncedAreas(p); len(synced) > 0 {
		empty = false
		b.WriteString("\n" + renderSynced(shorten(synced, target), width))
	}
	if empty {
		b.WriteString("\n  nothing to do\n")
	}

	b.WriteString(rule(lipgloss.Width(header), width) + "\n")
	return b.String()
}

// syncedAreas is the planted areas where nothing moved on either side. An area
// with even one changed file is not in sync, whatever its other files say.
func syncedAreas(p Plan) []string {
	moved := map[string]bool{}
	for _, rels := range [][]string{p.Take, p.Park, p.Push, p.Gone, p.Blocked, p.LocalGone} {
		for _, rel := range rels {
			moved[areaOf(rel)] = true
		}
	}
	seen := map[string]bool{}
	var out []string
	for _, rel := range p.Still {
		if area := areaOf(rel); !moved[area] && !seen[area] {
			seen[area] = true
			out = append(out, area)
		}
	}
	slices.Sort(out)
	return out
}

// renderSynced names the areas in sync, wrapped under their heading. A count
// alone left you guessing which areas it meant.
func renderSynced(areas []string, width int) string {
	var b strings.Builder
	heading := fmt.Sprintf("✓ in sync (%s)", plural(len(areas), "area"))
	fmt.Fprintf(&b, "  %s\n", ruleStyle.Render(heading))

	const indent = 4
	limit := min(width, ruleCeiling)
	line := strings.Repeat(" ", indent)
	for i, area := range areas {
		if i < len(areas)-1 {
			area += ","
		}
		if len(line) > indent && len(line)+1+len(area) > limit {
			b.WriteString(ruleStyle.Render(line) + "\n")
			line = strings.Repeat(" ", indent)
		}
		if len(line) > indent {
			line += " "
		}
		line += area
	}
	b.WriteString(ruleStyle.Render(line) + "\n")
	return b.String()
}

// foldLeft counts what nobody planted per folder rather than naming every file:
// none of it is owed a decision, and a folder of test data would otherwise
// bury the rest of the report. Naming the folder lists its files. A repository
// is always one line.
func foldLeft(rels, repos []string, target string) []string {
	areaNamed := strings.Contains(target, "/")
	counts := map[string]int{}
	isRepo := map[string]bool{}
	for _, area := range repos {
		isRepo[area] = true
	}
	var out []string
	for _, rel := range rels {
		parts := strings.Split(rel, "/")
		switch {
		case len(parts) < 3 || areaNamed:
			out = append(out, rel)
		default:
			counts[parts[0]+"/"+parts[1]]++
		}
	}
	areas := slices.Sorted(maps.Keys(counts))
	for _, area := range repos {
		if counts[area] == 0 {
			areas = append(areas, area)
		}
	}
	slices.Sort(areas)
	for _, area := range areas {
		what := plural(counts[area], "file")
		if isRepo[area] {
			what = "git repository"
		}
		out = append(out, fmt.Sprintf("%s/ (%s)", area, what))
	}
	return out
}

// byBulb lays one bucket out under a heading per bulb. Only a report of the
// whole remote reaches here -- an address names one bulb by construction -- so
// there is nothing else to trim off the paths.
func byBulb(rels []string, width int) string {
	groups, order := group(rels)

	var b strings.Builder
	for _, bulb := range order {
		fmt.Fprintf(&b, "\n%s%s\n", strings.Repeat(" ", reportIndent), bulbStyle.Render(bulb))
		// The heading carries the bulb, so the names below it need not.
		b.WriteString(columns(shorten(groups[bulb], bulb), reportIndent+bulbIndent, width))
	}
	return b.String()
}

// group sorts paths into their bulbs, keeping the order the buckets arrived in
// so that two reports of the same remote read the same way.
func group(rels []string) (map[string][]string, []string) {
	groups := map[string][]string{}
	var order []string

	for _, rel := range rels {
		bulb, _, _ := strings.Cut(rel, "/")
		if _, seen := groups[bulb]; !seen {
			order = append(order, bulb)
		}
		groups[bulb] = append(groups[bulb], rel)
	}
	return groups, order
}

// shorten drops the address you asked about off the front of each path. The
// header line already names it, and repeating it down the left margin of every
// row is what turns a bulb-wide report into a wall.
//
// Both the address and its parent are tried, because a project address names a
// file without its extension: `epics/bioz/mealprep` is the prefix of everything
// in the resource folder, while the project file itself sits one level up.
// A path under neither is printed whole rather than mangled.
func shorten(rels []string, target string) []string {
	if target == "" || target == "(everything)" {
		return rels
	}

	prefixes := []string{target + "/"}
	if dir := path.Dir(target); dir != "." && dir != "/" {
		prefixes = append(prefixes, dir+"/")
	}

	out := make([]string, 0, len(rels))
	for _, rel := range rels {
		short := rel
		for _, prefix := range prefixes {
			if trimmed, ok := strings.CutPrefix(rel, prefix); ok && trimmed != "" {
				short = trimmed
				break
			}
		}
		out = append(out, short)
	}
	return out
}

// columns lays names out in as many columns as the terminal allows, filling
// each column top to bottom so that a sorted list still reads downwards.
//
// Each column is measured on its own contents rather than on the longest name
// in the bucket. One `internal/remote/report.go` among a dozen short names
// would otherwise set the cell width for all of them and collapse the layout to
// a single column — which is the case worth laying out in the first place.
//
// One column is always possible: a name wider than the terminal overflows its
// row rather than being truncated, because a path you cannot read in full is a
// path you cannot act on.
func columns(names []string, indent, width int) string {
	if len(names) == 0 {
		return ""
	}

	avail := width - indent
	for cols := len(names); cols > 1; cols-- {
		rows := (len(names) + cols - 1) / cols
		// Dropping a column can leave the last one empty (7 names in 4 columns
		// is 2 rows, which 3 columns already covered); that layout was tried.
		if (cols-1)*rows >= len(names) {
			continue
		}
		if widths, total := layout(names, cols, rows); total <= avail {
			return draw(names, widths, rows, indent)
		}
	}

	widths, _ := layout(names, 1, len(names))
	return draw(names, widths, len(names), indent)
}

// layout measures each column of a candidate arrangement, and what the whole
// thing would cost. The last column carries no gutter: nothing follows it.
func layout(names []string, cols, rows int) (widths []int, total int) {
	widths = make([]int, cols)
	for c := range cols {
		for r := range rows {
			if i := c*rows + r; i < len(names) {
				if w := lipgloss.Width(names[i]); w > widths[c] {
					widths[c] = w
				}
			}
		}
		if c < cols-1 {
			widths[c] += gutter
		}
		total += widths[c]
	}
	return widths, total
}

func draw(names []string, widths []int, rows, indent int) string {
	var b strings.Builder
	pad := strings.Repeat(" ", indent)

	for r := range rows {
		line := pad
		for c := range widths {
			i := c*rows + r
			if i >= len(names) {
				continue
			}
			line += names[i]
			if next := (c+1)*rows + r; next < len(names) {
				line += strings.Repeat(" ", widths[c]-lipgloss.Width(names[i]))
			}
		}
		b.WriteString(strings.TrimRight(line, " ") + "\n")
	}
	return b.String()
}

// Row is one area in the overview: how much of it was planted, how much has
// moved on either side, and what sits over there that you never planted. A
// repository carries no file counts -- git moves its commits.
type Row struct {
	Name    string
	Planted int
	Agent   int // changed or removed over there
	Yours   int // changed here, not yet planted
	Left    int // over there, in nothing you planted
	Repo    bool
	// RemoteRepo is a repository over there that you never planted.
	RemoteRepo bool
}

// planted is whether the row belongs in the grid: you sent something there.
func (r Row) planted() bool { return r.Repo || r.Planted+r.Agent+r.Yours > 0 }

// attention is whether a planted row has something to look at.
func (r Row) attention() bool { return r.Repo || r.Agent+r.Yours > 0 }

// onlyThere is whether the remote holds something here you never planted.
func (r Row) onlyThere() bool { return r.RemoteRepo || r.Left > 0 }

// areaOf is the unit the overview counts in: bulb/area, or the bulb alone for a
// file that sits at its root.
func areaOf(rel string) string {
	parts := strings.Split(rel, "/")
	if len(parts) < 3 {
		return parts[0]
	}
	return parts[0] + "/" + parts[1]
}

// summarize folds a plan into one row per area, by name.
func summarize(p Plan, planted Manifest, repos, remoteOnly []string) []Row {
	rows := map[string]*Row{}
	row := func(rel string) *Row {
		name := areaOf(rel)
		if rows[name] == nil {
			rows[name] = &Row{Name: name}
		}
		return rows[name]
	}

	for rel := range planted {
		row(rel).Planted++
	}
	for _, rel := range p.Take {
		row(rel).Agent++
	}
	for _, rel := range p.Park {
		row(rel).Agent++
	}
	for _, rel := range p.Blocked {
		row(rel).Agent++
	}
	for _, rel := range p.Gone {
		row(rel).Agent++
	}
	for _, rel := range p.Push {
		row(rel).Yours++
	}
	for _, rel := range p.LocalGone {
		row(rel).Yours++
	}
	for _, rel := range p.Left {
		row(rel).Left++
	}
	for _, name := range repos {
		rows[name] = &Row{Name: name, Repo: true}
	}
	for _, name := range remoteOnly {
		rows[name] = &Row{Name: name, RemoteRepo: true}
	}

	out := make([]Row, 0, len(rows))
	for _, r := range rows {
		out = append(out, *r)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// renderSummary is the report for a whole remote: a grid of what you planted
// and what moved, then what sits over there that you never planted. The row's
// name is the address to ask about next, so the way in is said once.
func renderSummary(verb, target, where, remote string, rows []Row, width int) string {
	var b strings.Builder
	header := reportHeader(verb, target, where)
	fmt.Fprintf(&b, "%s\n%s\n", header, rule(lipgloss.Width(header), width))

	rows = slices.Clone(rows)
	sort.Slice(rows, func(i, j int) bool { return rows[i].Name < rows[j].Name })

	var moved, there []Row
	var synced []string
	for _, r := range rows {
		switch {
		case r.attention():
			moved = append(moved, r)
		case r.planted():
			synced = append(synced, r.Name)
		}
		if r.onlyThere() {
			there = append(there, r)
		}
	}

	if len(moved) > 0 {
		b.WriteString("\n" + summaryGrid(moved, width))
	}
	if len(synced) > 0 {
		b.WriteString("\n" + renderSynced(synced, width))
	}
	if len(there) > 0 {
		b.WriteString("\n" + renderOnlyThere(remote, there, width))
	}
	if len(moved)+len(synced)+len(there) == 0 {
		b.WriteString("\n  nothing to do\n")
	}

	fmt.Fprintf(&b, "\n  garlic %s <name> @ %s  names the files\n  --all  lists them everywhere\n", verb, remote)
	b.WriteString(rule(lipgloss.Width(header), width) + "\n")
	return b.String()
}

// summaryGrid is the table of planted areas that moved. It spans the terminal
// up to the same ceiling as the rules, and when that is too little the area
// column gives way, never the numbers.
func summaryGrid(rows []Row, width int) string {
	headers := []string{"area", "planted", "changed there", "changed here"}
	cells := make([][]string, 0, len(rows))
	for _, r := range rows {
		if r.Repo {
			cells = append(cells, []string{r.Name, "repo", "via git", "via git"})
			continue
		}
		cells = append(cells, []string{r.Name, count(r.Planted), count(r.Agent), count(r.Yours)})
	}

	// The numbers keep the width they need and the area name takes what is left,
	// cut short with an ellipsis rather than wrapped into a column of fragments.
	tableW := max(min(width, ruleCeiling), ruleFloor) - 2
	numbers := 0
	for col := 1; col < len(headers); col++ {
		w := len(headers[col])
		for _, c := range cells {
			w = max(w, len(c[col]))
		}
		numbers += w + 2
	}
	// Every column has a space either side of it, and one rule more than columns.
	longest := len("area")
	for _, c := range cells {
		longest = max(longest, len([]rune(c[0])))
	}
	nameW := max(min(tableW-numbers-2-len(headers)-1, longest), len("area"))
	tableW = nameW + numbers + 2 + len(headers) + 1 // never narrower than the numbers need
	for _, c := range cells {
		c[0] = clip(c[0], nameW)
	}

	attention := headingStyles["Park"]
	faint := lipgloss.NewStyle().Faint(true)
	grid := table.New().
		Border(lipgloss.NormalBorder()).
		BorderStyle(ruleStyle).
		Width(tableW).
		Headers(headers...).
		Rows(cells...).
		StyleFunc(func(row, col int) lipgloss.Style {
			style := lipgloss.NewStyle().Padding(0, 1)
			if col > 0 {
				style = style.Align(lipgloss.Right)
			}
			switch {
			case row == table.HeaderRow:
				return style.Inherit(faint)
			case col == 0:
				return style
			case cells[row][col] == "·" || col == 1:
				return style.Inherit(faint)
			}
			return style.Inherit(attention)
		})

	var b strings.Builder
	for line := range strings.SplitSeq(grid.String(), "\n") {
		fmt.Fprintf(&b, "  %s\n", line)
	}
	return b.String()
}

// renderOnlyThere names what the remote holds that you never planted. It is not
// owed a decision -- harvest leaves it alone -- but it is worth knowing about.
func renderOnlyThere(remote string, rows []Row, width int) string {
	nameW := 0
	for _, r := range rows {
		nameW = max(nameW, len([]rune(r.Name)))
	}
	nameW = min(nameW, max(width-24, len("area")))

	var b strings.Builder
	fmt.Fprintf(&b, "  %s\n", ruleStyle.Render("only on "+remote+", never planted"))
	for _, r := range rows {
		what := plural(r.Left, "file")
		if r.RemoteRepo {
			what = "git repository"
		}
		fmt.Fprintf(&b, "    %-*s  %s\n", nameW, clip(r.Name, nameW), what)
	}
	return b.String()
}

// plural is a count with its noun, "1 file" or "2 files".
func plural(n int, noun string) string {
	if n == 1 {
		return "1 " + noun
	}
	return fmt.Sprintf("%d %ss", n, noun)
}

// count is a number in the grid; nothing is a faint dot rather than a zero, so
// the figures that are there stand out.
func count(n int) string {
	if n == 0 {
		return "·"
	}
	return fmt.Sprint(n)
}

// clip cuts a name to fit, marking the cut.
func clip(name string, width int) string {
	runes := []rune(name)
	if len(runes) <= width {
		return name
	}
	return string(runes[:width-1]) + "…"
}
