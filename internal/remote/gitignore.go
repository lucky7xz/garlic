package remote

import (
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"

	"github.com/lucky7xz/garlic/internal/domain"
)

// A project's .gitignore already says what is not source: build output, caches,
// generated images. Garlic reads it rather than asking you to say it twice, so a
// 600MB emulator build never rides along with the code that makes it.
//
// This is the part of gitignore that matters here: comments, ! negation, a
// trailing / for folders only, a / anywhere else anchoring the pattern to its
// .gitignore's folder, globs per segment, and **. A deeper .gitignore wins over
// a shallower one, and the last matching line wins within a file.

type ignoreRule struct {
	base     string   // the folder holding the .gitignore, as a rel
	segs     []string // the pattern, split on /
	negate   bool
	dirOnly  bool
	anchored bool
}

type gitignore []ignoreRule

func parseGitignore(base, text string) gitignore {
	var rules gitignore
	for line := range strings.SplitSeq(text, "\n") {
		line = strings.TrimRight(line, " \r")
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		r := ignoreRule{base: base}
		if strings.HasPrefix(line, "!") {
			r.negate = true
			line = line[1:]
		} else if strings.HasPrefix(line, `\`) {
			line = line[1:]
		}
		if strings.HasSuffix(line, "/") {
			r.dirOnly = true
			line = strings.TrimRight(line, "/")
		}
		r.anchored = strings.Contains(line, "/")
		line = strings.TrimPrefix(line, "/")
		if line == "" {
			continue
		}
		r.segs = strings.Split(line, "/")
		rules = append(rules, r)
	}
	return rules
}

// excludes reports whether rel, or any folder holding it, is ignored. Git never
// looks inside an ignored folder, so nothing in it can be brought back with !.
func (g gitignore) excludes(rel string) bool {
	segs := strings.Split(rel, "/")
	for k := 1; k <= len(segs); k++ {
		if g.decide(strings.Join(segs[:k], "/"), k < len(segs)) {
			return true
		}
	}
	return false
}

// decide is the verdict for one path on its own: the last rule that matches.
func (g gitignore) decide(rel string, isDir bool) bool {
	out := false
	for _, r := range g {
		under, ok := strings.CutPrefix(rel, r.base+"/")
		if !ok || (r.dirOnly && !isDir) {
			continue
		}
		segs := strings.Split(under, "/")
		var hit bool
		if r.anchored {
			hit = matchSegs(r.segs, segs)
		} else {
			hit = matchSeg(r.segs[0], segs[len(segs)-1])
		}
		if hit {
			out = !r.negate
		}
	}
	return out
}

// matchSegs matches a whole path against an anchored pattern, ** standing for
// any number of folders.
func matchSegs(pat, segs []string) bool {
	if len(pat) == 0 {
		return len(segs) == 0
	}
	if pat[0] == "**" {
		for i := 0; i <= len(segs); i++ {
			if matchSegs(pat[1:], segs[i:]) {
				return true
			}
		}
		return false
	}
	return len(segs) > 0 && matchSeg(pat[0], segs[0]) && matchSegs(pat[1:], segs[1:])
}

func matchSeg(pat, name string) bool {
	ok, err := path.Match(pat, name)
	return err == nil && ok
}

// gitignores holds each bulb's rules for the length of a run, read once.
var gitignores = map[string]gitignore{}

// gitignoreOf reads every .gitignore in a bulb, top down. Folders already
// ignored are not entered, so their own .gitignore files cost nothing.
func gitignoreOf(bulb domain.BoardOptions) gitignore {
	if g, ok := gitignores[bulb.Path]; ok {
		return g
	}
	var g gitignore
	_ = filepath.WalkDir(bulb.Path, func(p string, d fs.DirEntry, err error) error {
		if err != nil || !d.IsDir() {
			return nil
		}
		rel := Rel(bulb, p)
		if p != bulb.Path && (ignored(rel, bulb.Ignore, false) || g.excludes(rel)) {
			return fs.SkipDir
		}
		if text, err := os.ReadFile(filepath.Join(p, ".gitignore")); err == nil {
			g = append(g, parseGitignore(rel, string(text))...)
		}
		return nil
	})
	gitignores[bulb.Path] = g
	return g
}

// stays is whether a path never travels: garlic's own rules, or the project's
// .gitignore.
func stays(bulb domain.BoardOptions, rel string, keepGit bool) bool {
	return ignored(rel, bulb.Ignore, keepGit) || gitignoreOf(bulb).excludes(rel)
}
