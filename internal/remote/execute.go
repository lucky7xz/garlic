package remote

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"slices"
	"sort"
	"strings"

	"github.com/lucky7xz/garlic/internal/domain"
)

// shared lets every ssh and rsync in one run ride a single connection. Each
// fresh connection pays a full handshake, which over a slow link like wireguard
// costs more than the work itself. The socket outlives the run by a minute, so
// a status followed by a harvest reuses it too.
var shared = []string{
	"-o", "ControlMaster=auto",
	"-o", "ControlPath=~/.ssh/garlic-%C",
	"-o", "ControlPersist=60",
}

// sshArgs builds the flags and destination for one ssh invocation.
func sshArgs(r domain.Remote) []string {
	args := slices.Clone(shared)
	if r.Port != 0 {
		args = append(args, "-p", fmt.Sprint(r.Port))
	}
	if r.IdentityFile != "" {
		args = append(args, "-i", r.IdentityFile)
	}
	return append(args, r.Host)
}

// rsyncArgs are the flags every transfer shares.
//
// --no-perms is deliberate: a destination may use POSIX ACLs to give two
// identities write access (say a host user and a container's user sharing a
// mounted volume), and setting a mode recalculates the ACL mask, quietly
// revoking what was granted. Garlic decides by content hash and never by
// timestamp or mode, so there is nothing to preserve.
func rsyncArgs(r domain.Remote) []string {
	args := []string{"-a", "--no-perms", "--protect-args"}
	return append(args, "-e", rsyncTransport(r))
}

// rsyncTransport is rsync's -e argument.
func rsyncTransport(r domain.Remote) string {
	transport := "ssh " + strings.Join(shared, " ")
	if r.Port != 0 {
		transport += fmt.Sprintf(" -p %d", r.Port)
	}
	if r.IdentityFile != "" {
		transport += " -i " + r.IdentityFile
	}
	return transport
}

// expandRemoteRoot resolves a leading ~ against the *remote's* home. The root
// belongs to the other machine, so it is never expanded locally.
func expandRemoteRoot(root, home string) string {
	switch {
	case root == "~":
		return home
	case strings.HasPrefix(root, "~/"):
		return path.Join(home, root[2:])
	}
	return path.Clean(root)
}

// localCensus hashes this side the same way sha256sum hashes the other.
func localCensus(files []File) (Census, error) {
	defer live.clear()

	census := Census{}
	for i, f := range files {
		live.step("hashing", i+1, len(files), f.Rel)
		sum, err := hashFile(f.Local)
		if err != nil {
			return nil, err
		}
		census[f.Rel] = sum
	}
	return census, nil
}

func hashFile(p string) (string, error) {
	file, err := os.Open(p)
	if err != nil {
		return "", err
	}
	defer file.Close()

	h := sha256.New()
	if _, err := io.Copy(h, file); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// conn is a resolved remote: the machine, plus its root as an absolute path.
// The root is expanded by the remote's own shell, never by ours.
type conn struct {
	remote domain.Remote
	root   string
	// shell runs a script on the far side. nil means ssh; tests set sh, so a
	// temp directory can stand in for the remote.
	shell func(script string, stdin io.Reader) ([]byte, error)
}

func dial(r domain.Remote) (*conn, error) {
	if r.Host == "" {
		return nil, fmt.Errorf("remote %q has no host", r.Name)
	}
	if r.Root == "" {
		return nil, fmt.Errorf("remote %q has no root", r.Name)
	}

	root := r.Root
	if strings.HasPrefix(root, "~") {
		home, err := sshRun(r, `printf %s "$HOME"`, nil)
		if err != nil {
			return nil, err
		}
		root = expandRemoteRoot(root, strings.TrimSpace(string(home)))
	}
	return &conn{remote: r, root: path.Clean(root)}, nil
}

// Describe names the remote the way error messages should.
func (c *conn) Describe() string { return c.remote.Host + ":" + c.root }

func sshRun(r domain.Remote, script string, stdin io.Reader) ([]byte, error) {
	cmd := exec.Command("ssh", append(sshArgs(r), script)...)
	cmd.Stdin = stdin

	var out, errs bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &errs
	if err := cmd.Run(); err != nil {
		return nil, fmt.Errorf("ssh %s: %w: %s", r.Host, err, strings.TrimSpace(errs.String()))
	}
	return out.Bytes(), nil
}

func (c *conn) run(script string, stdin io.Reader) ([]byte, error) {
	if c.shell != nil {
		return c.shell(script, stdin)
	}
	return sshRun(c.remote, script, stdin)
}

// far names a path on the remote the way rsync and git want it. An empty host
// is this machine, which only tests use.
func (c *conn) far(p string) string {
	if c.remote.Host == "" {
		return p
	}
	return c.remote.Host + ":" + p
}

// census hashes the remote in one round trip. With no dirs it hashes the whole
// root, which only wipe needs; the other verbs name the folders they ask about.
func (c *conn) census(dirs, ignore []string, skipGit bool) (Census, error) {
	script := censusScript(c.root, dirs, ignore, skipGit)

	live.say("hashing what " + c.remote.Name + " holds")
	defer live.clear()
	out, err := c.run(script, nil)
	if err != nil {
		return nil, err
	}
	return parseSums(out)
}

// censusScript is the find behind census. Ignored folders are never entered,
// so a venv costs nothing. With skipGit a .git is not hashed either: it is
// printed as "git  <path>", enough for repoAreas to see a repository is there.
func censusScript(root string, dirs, ignore []string, skipGit bool) string {
	var b strings.Builder
	fmt.Fprintf(&b, "cd %s 2>/dev/null || exit 0; set --; ", quote(root))
	if len(dirs) == 0 {
		b.WriteString("set -- .; ")
	} else {
		for _, d := range dirs {
			fmt.Fprintf(&b, "[ -e %s ] && set -- \"$@\" %s; ", quote(d), quote(d))
		}
		b.WriteString(`[ $# -gt 0 ] || exit 0; `)
	}
	b.WriteString(`find "$@"`)
	if len(ignore) > 0 {
		b.WriteString(` \(`)
		for i, name := range ignore {
			if i > 0 {
				b.WriteString(" -o")
			}
			fmt.Fprintf(&b, " -name %s", quote(name))
		}
		b.WriteString(` \) -prune -o`)
	}
	if skipGit {
		b.WriteString(` -name .git -prune -exec printf 'git  %s\n' {} + -o`)
	}
	fmt.Fprintf(&b, " -type f ! -name %s -exec sha256sum {} +", quote(ManifestName))
	return b.String()
}

// readManifests fetches every bulb's baseline in one round trip. Each manifest
// lives inside the bulb it describes, so the loop walks the root's directories
// and marks each file with the bulb it came from.
func (c *conn) readManifests() (map[string]Baseline, error) {
	script := fmt.Sprintf(
		`cd %s 2>/dev/null || exit 0; for d in */; do f="$d"%s; `+
			`[ -f "$f" ] && { printf '%s%%s\n' "${d%%/}"; cat "$f"; }; done; exit 0`,
		quote(c.root), quote(ManifestName), manifestMarker)

	out, err := c.run(script, nil)
	if err != nil {
		return nil, err
	}

	found, err := parseManifests(out)
	if err != nil {
		return nil, fmt.Errorf("at %s: %w", c.Describe(), err)
	}
	return found, nil
}

func (c *conn) writeManifest(bulb string, b Baseline) error {
	data, err := b.Encode()
	if err != nil {
		return err
	}
	dir := path.Join(c.root, bulb)
	script := fmt.Sprintf("mkdir -p %s && cat > %s", quote(dir), quote(c.manifestPath(bulb)))
	_, err = c.run(script, bytes.NewReader(data))
	return err
}

// dropManifest removes a bulb's manifest outright, which is what an emptied one
// means: no manifest keeps standing for "nothing was planted here".
func (c *conn) dropManifest(bulb string) error {
	_, err := c.run("rm -f "+quote(c.manifestPath(bulb)), nil)
	return err
}

func (c *conn) manifestPath(bulb string) string {
	return path.Join(c.root, bulb, ManifestName)
}

// removeFiles deletes exactly the paths it is given. They come from a census, so
// no path is ever assembled from an argument and `rm -rf` is never needed --
// the whole path-escape hazard simply does not arise.
func (c *conn) removeFiles(rels []string) error {
	if len(rels) == 0 {
		return nil
	}
	_, err := c.run("cd "+quote(c.root)+" && xargs -0 -r rm -f --", nulList(rels))
	return err
}

// pruneDirs removes the directories those deletions emptied, and their parents.
// `rmdir -p` fails on a non-empty directory, so only what we actually emptied
// can go; paths are relative to a `cd` into the root, so pruning can never walk
// above it.
func (c *conn) pruneDirs(rels []string) error {
	dirs := parentDirs(rels)
	if len(dirs) == 0 {
		return nil
	}
	prune := "cd " + quote(c.root) + " && xargs -0 -r rmdir -p -- 2>/dev/null || true"
	_, err := c.run(prune, nulList(dirs))
	return err
}

func nulList(items []string) io.Reader {
	return strings.NewReader(strings.Join(items, "\x00") + "\x00")
}

// parentDirs lists the directories holding the given files, deepest first so
// that pruning works its way outward.
func parentDirs(rels []string) []string {
	seen := map[string]bool{}
	for _, rel := range rels {
		if dir := path.Dir(rel); dir != "." && dir != "/" {
			seen[dir] = true
		}
	}

	dirs := make([]string, 0, len(seen))
	for dir := range seen {
		dirs = append(dirs, dir)
	}
	sort.Slice(dirs, func(i, j int) bool {
		return strings.Count(dirs[i], "/") > strings.Count(dirs[j], "/")
	})
	return dirs
}

// push sends files named relative to a bulb into that bulb's dir on the remote.
// rsync builds directories for the files it is given but not the destination
// root itself, so that has to exist first.
func (c *conn) push(bulb domain.BoardOptions, rels []string) error {
	if len(rels) == 0 {
		return nil
	}

	bulbRoot := path.Join(c.root, bulb.Name)
	if _, err := c.run("mkdir -p "+quote(bulbRoot), nil); err != nil {
		return err
	}
	return c.rsync("sending", rels, bulb.Path+"/", c.far(bulbRoot+"/"))
}

// pull is the same transfer with the ends swapped.
func (c *conn) pull(bulb domain.BoardOptions, rels []string) error {
	src := c.far(path.Join(c.root, bulb.Name) + "/")
	return c.rsync("receiving", rels, src, bulb.Path+"/")
}

// rsync moves the listed files and draws a bar as they land. -v names each file
// once it is done; every rsync has it, where --info=progress2 is missing from
// the openrsync macOS ships. A file rsync finds already in place is not named,
// so the bar can finish short of full -- the transfer is still complete.
func (c *conn) rsync(verb string, rels []string, src, dest string) error {
	if len(rels) == 0 {
		return nil
	}

	args := append(rsyncArgs(c.remote), "-v", "--files-from=-", src, dest)

	cmd := exec.Command("rsync", args...)
	cmd.Stdin = strings.NewReader(strings.Join(rels, "\n") + "\n")

	var errs bytes.Buffer
	cmd.Stderr = &errs
	out, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		return err
	}

	defer live.clear()
	wanted := make(map[string]bool, len(rels))
	for _, rel := range rels {
		wanted[rel] = true
	}
	done := 0
	live.step(verb, done, len(rels), "")
	lines := bufio.NewScanner(out)
	for lines.Scan() {
		if name := lines.Text(); wanted[name] {
			done++
			live.step(verb, done, len(rels), name)
		}
	}

	if err := cmd.Wait(); err != nil {
		return fmt.Errorf("rsync: %w: %s", err, strings.TrimSpace(errs.String()))
	}
	return nil
}

// fetchOne copies a single remote file to an exact local path, which is how a
// contested file gets parked beside the one it disagrees with.
func (c *conn) fetchOne(rel, localDest string) error {
	if err := os.MkdirAll(filepath.Dir(localDest), 0755); err != nil {
		return err
	}

	args := append(rsyncArgs(c.remote), c.far(path.Join(c.root, rel)), localDest)

	cmd := exec.Command("rsync", args...)
	var errs bytes.Buffer
	cmd.Stderr = &errs
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("rsync: %w: %s", err, strings.TrimSpace(errs.String()))
	}
	return nil
}

func quote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}
