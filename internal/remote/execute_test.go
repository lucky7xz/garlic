package remote

import (
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/lucky7xz/garlic/internal/domain"
)

func TestSSHArgs(t *testing.T) {
	cases := []struct {
		name   string
		remote domain.Remote
		want   []string
	}{
		{
			"bare destination",
			domain.Remote{Host: "you@1.2.3.4"},
			append(slices.Clone(shared), "you@1.2.3.4"),
		},
		{
			"port only",
			domain.Remote{Host: "you@1.2.3.4", Port: 2222},
			append(slices.Clone(shared), "-p", "2222", "you@1.2.3.4"),
		},
		{
			"identity only",
			domain.Remote{Host: "you@1.2.3.4", IdentityFile: "/home/you/.ssh/k"},
			append(slices.Clone(shared), "-i", "/home/you/.ssh/k", "you@1.2.3.4"),
		},
		{
			"both",
			domain.Remote{Host: "you@1.2.3.4", Port: 2222, IdentityFile: "/home/you/.ssh/k"},
			append(slices.Clone(shared), "-p", "2222", "-i", "/home/you/.ssh/k", "you@1.2.3.4"),
		},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := sshArgs(c.remote); !slices.Equal(got, c.want) {
				t.Errorf("got %v, want %v", got, c.want)
			}
		})
	}
}

func TestRsyncTransport(t *testing.T) {
	base := "ssh -o ControlMaster=auto -o ControlPath=~/.ssh/garlic-%C -o ControlPersist=60"
	if got := rsyncTransport(domain.Remote{Host: "you@1.2.3.4"}); got != base {
		t.Errorf("got %q, want %q", got, base)
	}

	got := rsyncTransport(domain.Remote{Host: "you@1.2.3.4", Port: 2222, IdentityFile: "/home/you/.ssh/k"})
	want := base + " -p 2222 -i /home/you/.ssh/k"
	if got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}

// root is the remote's path, so ~ must expand against the remote's home,
// never this machine's.
func TestExpandRemoteRoot(t *testing.T) {
	cases := []struct{ root, home, want string }{
		{"~/shara", "/home/agent", "/home/agent/shara"},
		{"~", "/home/agent", "/home/agent"},
		{"/srv/work", "/home/agent", "/srv/work"},
		{"~/shara/", "/home/agent", "/home/agent/shara"},
		{"~notauser/x", "/home/agent", "~notauser/x"},
	}

	for _, c := range cases {
		if got := expandRemoteRoot(c.root, c.home); got != c.want {
			t.Errorf("expandRemoteRoot(%q, %q) = %q, want %q", c.root, c.home, got, c.want)
		}
	}
}

func TestLocalCensus(t *testing.T) {
	dir := t.TempDir()
	write := func(name, content string) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte(content), 0644); err != nil {
			t.Fatal(err)
		}
		return p
	}

	files := []File{
		{Rel: "epics/a.md", Local: write("a.md", "hello")},
		{Rel: "epics/b.md", Local: write("b.md", "")},
	}

	got, err := localCensus(files)
	if err != nil {
		t.Fatalf("localCensus failed: %v", err)
	}

	want := Census{
		// sha256 of "hello" and of the empty string
		"epics/a.md": "2cf24dba5fb0a30e26e83b2ac5b9e29e1b161e5c1fa7425e73043362938b9824",
		"epics/b.md": "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855",
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
}

func TestLocalCensusReportsMissingFiles(t *testing.T) {
	files := []File{{Rel: "epics/gone.md", Local: filepath.Join(t.TempDir(), "gone.md")}}
	if _, err := localCensus(files); err == nil {
		t.Error("localCensus accepted a missing file, want error")
	}
}

// Pruning must run deepest-first, so an inner directory is gone before its
// parent is tried.
func TestParentDirs(t *testing.T) {
	got := parentDirs([]string{
		"epics/fitness/running.md",
		"epics/fitness/running/logs/day1.txt",
		"epics/fitness/running/plan.pdf",
		"toplevel.md",
	})

	want := []string{
		"epics/fitness/running/logs",
		"epics/fitness/running",
		"epics/fitness",
	}
	if !slices.Equal(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
}

// The destination may rely on POSIX ACLs to give two identities write access.
// rsync's -a implies --perms, and setting a mode recalculates the ACL mask,
// which silently revokes what was granted. Garlic compares content hashes and
// never times, so preserving modes buys nothing here.
func TestRsyncArgsDoNotPreservePerms(t *testing.T) {
	args := rsyncArgs(domain.Remote{Host: "you@host"})

	if !slices.Contains(args, "--no-perms") {
		t.Errorf("expected --no-perms, got %v", args)
	}
	if !slices.Contains(args, "--protect-args") {
		t.Errorf("expected --protect-args, got %v", args)
	}
}

func TestRsyncArgsCarryTransport(t *testing.T) {
	args := rsyncArgs(domain.Remote{Host: "you@host", Port: 2222})

	i := slices.Index(args, "-e")
	if i < 0 || i+1 >= len(args) {
		t.Fatalf("expected -e with a value, got %v", args)
	}
	if !strings.HasSuffix(args[i+1], " -p 2222") {
		t.Errorf("got %q, want it to end with -p 2222", args[i+1])
	}
}

// The census script runs on the remote; run it here against a temp root to see
// that it reaches only the named folders, never enters an ignored one, and
// reports a .git without hashing it.
func TestCensusScript(t *testing.T) {
	root := t.TempDir()
	for _, rel := range []string{
		"scripts/app/main.go",
		"scripts/app/venv/bin/python",
		"scripts/nixconf/.git/HEAD",
		"scripts/nixconf/flake.nix",
		"epics/cook/cook.md",
	} {
		full := filepath.Join(root, rel)
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(rel), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	run := func(dirs []string, skipGit bool) []string {
		out, err := exec.Command("sh", "-c", censusScript(root, dirs, []string{"venv"}, skipGit)).Output()
		if err != nil {
			t.Fatal(err)
		}
		census, err := parseSums(out)
		if err != nil {
			t.Fatal(err)
		}
		var got []string
		for rel := range census {
			got = append(got, rel)
		}
		slices.Sort(got)
		return got
	}

	got := run([]string{"scripts", "missing"}, true)
	want := []string{"scripts/app/main.go", "scripts/nixconf/.git", "scripts/nixconf/flake.nix"}
	if !slices.Equal(got, want) {
		t.Errorf("census = %v, want %v", got, want)
	}

	got = run([]string{"scripts/nixconf"}, false)
	want = []string{"scripts/nixconf/.git/HEAD", "scripts/nixconf/flake.nix"}
	if !slices.Equal(got, want) {
		t.Errorf("census without skipGit = %v, want %v", got, want)
	}

	if got := run(nil, true); !slices.Contains(got, "epics/cook/cook.md") {
		t.Errorf("no dirs should mean the whole root, got %v", got)
	}
}

// A remote with no host must never be taken for this machine.
func TestDialNeedsAHost(t *testing.T) {
	if _, err := dial(domain.Remote{Name: "box", Root: "/srv"}); err == nil || !strings.Contains(err.Error(), "no host") {
		t.Errorf("dial without a host = %v, want a no-host error", err)
	}
}
