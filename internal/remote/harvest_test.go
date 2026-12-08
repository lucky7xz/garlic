package remote

import (
	"bytes"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/lucky7xz/garlic/internal/domain"
)

// world is a local bulb and a temp directory standing in for the remote. The
// far side's scripts run under sh, and rsync and git work on local paths, so
// plant, status and harvest run end to end without ssh.
type world struct {
	t      *testing.T
	local  string // the bulb's parent: local/scripts is the bulb
	remote string // the remote's root
	cfg    domain.Config
	c      *conn
}

func newWorld(t *testing.T) *world {
	t.Helper()
	dir := t.TempDir()
	w := &world{
		t:      t,
		local:  filepath.Join(dir, "local"),
		remote: filepath.Join(dir, "remote"),
	}
	w.cfg = domain.Config{SemiBulbs: []domain.BulbConfig{{
		Path:     filepath.Join(w.local, "scripts"),
		Statuses: []string{"inProgress"},
	}}}
	w.c = &conn{
		remote: domain.Remote{Name: "box", Root: w.remote},
		root:   w.remote,
		shell: func(script string, stdin io.Reader) ([]byte, error) {
			cmd := exec.Command("sh", "-c", script)
			cmd.Stdin = stdin
			var errs bytes.Buffer
			cmd.Stderr = &errs
			out, err := cmd.Output()
			if err != nil {
				t.Fatalf("sh: %v: %s\n%s", err, errs.String(), script)
			}
			return out, nil
		},
	}

	w.writeLocal("scripts/app/app.clove.md", "#statustag-inProgress\n")
	w.writeLocal("scripts/app/main.go", "package main\n")
	w.writeLocal("scripts/app/notes.md", "notes\n")
	w.writeLocal("scripts/app/.gitignore", "build/\n")
	w.writeLocal("scripts/app/build/out.bin", "elf\n")
	if err := os.MkdirAll(w.remote, 0755); err != nil {
		t.Fatal(err)
	}
	return w
}

func write(t *testing.T, p, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), 0644); err != nil {
		t.Fatal(err)
	}
}

func (w *world) writeLocal(rel, content string)  { write(w.t, filepath.Join(w.local, rel), content) }
func (w *world) writeRemote(rel, content string) { write(w.t, filepath.Join(w.remote, rel), content) }

func (w *world) readLocal(rel string) string {
	w.t.Helper()
	data, err := os.ReadFile(filepath.Join(w.local, rel))
	if err != nil {
		w.t.Fatal(err)
	}
	return string(data)
}

func (w *world) remoteHas(rel string) bool {
	_, err := os.Stat(filepath.Join(w.remote, rel))
	return err == nil
}

// capture runs one verb the way Run does and returns what it printed.
func (w *world) capture(fn func() error) string {
	w.t.Helper()
	clear(gitignores)

	r, pw, err := os.Pipe()
	if err != nil {
		w.t.Fatal(err)
	}
	stdout := os.Stdout
	os.Stdout = pw
	done := make(chan string)
	go func() {
		data, _ := io.ReadAll(r)
		done <- string(data)
	}()
	runErr := fn()
	os.Stdout = stdout
	pw.Close()
	out := <-done
	if runErr != nil {
		w.t.Fatalf("%v\n%s", runErr, out)
	}
	return out
}

func (w *world) plant(addr Address, git bool) string {
	return w.capture(func() error { return plant(w.cfg, w.c, addr, git) })
}

func (w *world) status(addr Address, overview bool) string {
	return w.capture(func() error { return harvest(w.cfg, w.c, addr, false, overview) })
}

func (w *world) harvest(addr Address) string {
	return w.capture(func() error { return harvest(w.cfg, w.c, addr, true, false) })
}

var app = Address{Bulb: "scripts", Area: "app"}

func mustContain(t *testing.T, got string, wants ...string) {
	t.Helper()
	for _, want := range wants {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in:\n%s", want, got)
		}
	}
}

func TestHarvestPlantedAndUntouchedIsInSync(t *testing.T) {
	w := newWorld(t)
	w.plant(app, false)

	if !w.remoteHas("scripts/app/main.go") {
		t.Fatal("plant sent nothing")
	}
	if w.remoteHas("scripts/app/build/out.bin") {
		t.Error("the .gitignore'd build travelled")
	}

	got := w.status(Address{}, true)
	mustContain(t, got, "✓ in sync (1 area)", "scripts/app")
	if strings.Contains(got, "┌") {
		t.Errorf("nothing moved, so there should be no grid:\n%s", got)
	}
}

func TestHarvestStatusSeesBothSidesMove(t *testing.T) {
	w := newWorld(t)
	w.plant(app, false)
	w.writeRemote("scripts/app/main.go", "package main // agent\n")
	w.writeLocal("scripts/app/notes.md", "notes, mine\n")

	overview := w.status(Address{}, true)
	mustContain(t, overview, "scripts/app", "changed there", "changed here")
	if strings.Contains(overview, "in sync") {
		t.Errorf("an area that moved is not in sync:\n%s", overview)
	}
	row := ""
	for line := range strings.SplitSeq(overview, "\n") {
		if strings.Contains(line, "scripts/app") {
			row = line
		}
	}
	if fields := strings.Fields(strings.ReplaceAll(row, "│", " ")); len(fields) != 4 || fields[2] != "1" || fields[3] != "1" {
		t.Errorf("want one change each side, got row %q", row)
	}

	named := w.status(app, false)
	mustContain(t, named, "waiting to be collected (1)", "main.go", "changed here (plant sends these) (1)", "notes.md")
}

func TestHarvestStatusAllIsOneReport(t *testing.T) {
	w := newWorld(t)
	w.plant(app, false)
	w.writeRemote("scripts/app/main.go", "package main // agent\n")

	got := w.status(Address{}, false)
	if n := strings.Count(got, garlicMark); n != 1 {
		t.Errorf("want one report, got %d headers:\n%s", n, got)
	}
	mustContain(t, got, "(everything)", "waiting to be collected (1)", "app/main.go")
}

func TestHarvestCollectsAndParks(t *testing.T) {
	w := newWorld(t)
	w.plant(app, false)
	w.writeRemote("scripts/app/main.go", "package main // agent\n")
	w.writeRemote("scripts/app/notes.md", "notes, agent\n")
	w.writeLocal("scripts/app/notes.md", "notes, mine\n")

	got := w.harvest(app)
	mustContain(t, got, "collected (1)", "parked")

	if s := w.readLocal("scripts/app/main.go"); s != "package main // agent\n" {
		t.Errorf("main.go = %q, want the agent's version", s)
	}
	if s := w.readLocal("scripts/app/notes.md"); s != "notes, mine\n" {
		t.Errorf("your notes.md was overwritten: %q", s)
	}
	if s := w.readLocal("scripts/app/notes.remote.md"); s != "notes, agent\n" {
		t.Errorf("the agent's notes.md should be parked beside yours, got %q", s)
	}

	// The baseline moved with what was collected and parked: nothing waits, and
	// your notes.md is now simply yours to plant, no longer contested.
	after := w.status(app, false)
	mustContain(t, after, "changed here (plant sends these) (1)", "notes.md")
	for _, stale := range []string{"waiting to be collected", "changed on both sides"} {
		if strings.Contains(after, stale) {
			t.Errorf("after harvest, status still says %q:\n%s", stale, after)
		}
	}
}

func TestHarvestWhatYouNeverPlanted(t *testing.T) {
	w := newWorld(t)
	w.plant(app, false)
	w.writeRemote("scripts/tests/a.txt", "x\n")
	w.writeRemote("scripts/nixconf/.git/HEAD", "ref: refs/heads/main\n")
	w.writeRemote("scripts/nixconf/flake.nix", "{}\n")

	overview := w.status(Address{}, true)
	mustContain(t, overview, "only on box, never planted", "scripts/tests", "1 file",
		"scripts/nixconf", "git repository", "✓ in sync (1 area)")

	// No local folder means no fetch: harvest names the repo and moves on.
	got := w.harvest(Address{Bulb: "scripts"})
	mustContain(t, got, "nixconf/ (git repository)", "tests/ (1 file)")
	if _, err := os.Stat(filepath.Join(w.local, "scripts", "nixconf")); err == nil {
		t.Error("harvest created a folder for a repo you never planted")
	}
}

func TestHarvestFetchesAPlantedRepo(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	w := newWorld(t)
	appDir := filepath.Join(w.local, "scripts", "app")
	git := func(dir string, args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", dir,
			"-c", "user.name=t", "-c", "user.email=t@t", "-c", "commit.gpgsign=false"}, args...)...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	git(appDir, "init", "-q")
	git(appDir, "add", ".")
	git(appDir, "commit", "-q", "-m", "init")

	w.plant(app, true)

	// The repo's files are git's: status never calls the area in sync.
	if all := w.status(Address{}, false); strings.Contains(all, "in sync") {
		t.Errorf("a planted repo was called in sync:\n%s", all)
	}

	agentDir := filepath.Join(w.remote, "scripts", "app")
	write(t, filepath.Join(agentDir, "main.go"), "package main // agent\n")
	git(agentDir, "commit", "-q", "-am", "agent work")

	got := w.harvest(app)
	mustContain(t, got, "a git repository", "1 commit\n", "agent work")
	git(appDir, "rev-parse", "--verify", "-q", "refs/remotes/box/garlic")
	if s := w.readLocal("scripts/app/main.go"); s != "package main\n" {
		t.Errorf("a fetch must not touch your files, main.go = %q", s)
	}
}
