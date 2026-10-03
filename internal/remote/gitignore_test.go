package remote

import (
	"os"
	"path/filepath"
	"testing"
)

func TestGitignoreExcludes(t *testing.T) {
	g := parseGitignore("scripts/chronyx/brasa", `
# Emulator artifacts
static/emu/
.emu-build/
*.pyc
/data.json
docs/**/draft.md
build
!build/keep.txt
\#hash.md
`)
	cases := []struct {
		rel  string
		want bool
	}{
		{"scripts/chronyx/brasa/.emu-build/rootfs-flat/05d8.bin", true},
		{"scripts/chronyx/brasa/static/emu/disk.img", true},
		{"scripts/chronyx/brasa/static/site.css", false},
		{"scripts/chronyx/brasa/app/__init__.pyc", true},
		{"scripts/chronyx/brasa/data.json", true},
		{"scripts/chronyx/brasa/app/data.json", false}, // anchored to the .gitignore's folder
		{"scripts/chronyx/brasa/docs/a/b/draft.md", true},
		{"scripts/chronyx/brasa/docs/draft.md", true},
		{"scripts/chronyx/brasa/build/keep.txt", true}, // an ignored folder cannot be re-included
		{"scripts/chronyx/brasa/#hash.md", true},
		{"scripts/chronyx/brasa/main.go", false},
		{"scripts/chronyx/todo.clove.md", false}, // outside the .gitignore's folder
		{"scripts/chronyx/.emu-build/x", false},
	}
	for _, c := range cases {
		if got := g.excludes(c.rel); got != c.want {
			t.Errorf("excludes(%q) = %v, want %v", c.rel, got, c.want)
		}
	}
}

func TestGitignoreNegationAndDepth(t *testing.T) {
	g := append(parseGitignore("s/p", "*.log\n"), parseGitignore("s/p/keep", "!*.log\n")...)
	if !g.excludes("s/p/a.log") {
		t.Error("the shallow .gitignore should apply")
	}
	if g.excludes("s/p/keep/a.log") {
		t.Error("the deeper .gitignore should win")
	}
	if !parseGitignore("s", "logs/\n").excludes("s/logs/x") {
		t.Error("a folder-only pattern should cover what is inside the folder")
	}
	if parseGitignore("s", "logs/\n").excludes("s/logs") {
		t.Error("a folder-only pattern should not match a file of that name")
	}
}

// What a project's .gitignore names never travels, and its folders are never walked.
func TestBulbFilesHonourGitignore(t *testing.T) {
	bulb := semiBulb(t)
	write := func(rel, content string) {
		p := filepath.Join(bulb.Path, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0644); err != nil {
			t.Fatal(err)
		}
	}
	write("garlic/.gitignore", ".emu-build/\n*.log\n")
	write("garlic/.emu-build/rootfs/a.bin", "x")
	write("garlic/run.log", "x")

	files, err := BulbFiles(bulb, false)
	if err != nil {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	for _, f := range files {
		seen[f.Rel] = true
	}
	for _, rel := range []string{"scripts/garlic/.emu-build/rootfs/a.bin", "scripts/garlic/run.log"} {
		if seen[rel] {
			t.Errorf("%s travelled despite the .gitignore", rel)
		}
	}
	for _, rel := range []string{"scripts/garlic/main.go", "scripts/garlic/.gitignore"} {
		if !seen[rel] {
			t.Errorf("%s should still travel", rel)
		}
	}

	// The remote side is filtered by the same rules.
	got := scope(Census{"scripts/garlic/.emu-build/rootfs/a.bin": "A", "scripts/garlic/main.go": "B"},
		Address{Bulb: "scripts"}, bulb)
	if _, ok := got["scripts/garlic/.emu-build/rootfs/a.bin"]; ok || len(got) != 1 {
		t.Errorf("scope = %v, want only main.go", got)
	}
}
