package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strings"
	"testing"

	"github.com/apm-go/apm/internal/ux"
)

const contractRootLen = 90

type contractBox struct {
	t                *testing.T
	root, home, work string
	tmp, ctl         string
	exe              string
}

type contractRun struct {
	argv    []string
	cd      string
	env     []string
	standin string
	nogit   bool
}

type contractResult struct {
	exit           int
	stdout, stderr string
	screen         string
	events         []ux.OutputEvent
}

func newContractBox(t *testing.T) *contractBox {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	base, err := os.MkdirTemp("", "apmct")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.RemoveAll(base); err != nil {
			t.Errorf("remove the sandbox: %v", err)
		}
	})
	real, err := filepath.EvalSymlinks(base)
	if err != nil {
		t.Fatal(err)
	}
	pad := contractRootLen - len(real) - 1
	if pad < 1 {
		t.Fatalf("the temporary directory %s is too long: the sandbox root has to be %d characters, because tables size themselves by it; point TMPDIR or TEMP at a shorter one", real, contractRootLen)
	}
	root := filepath.Join(real, strings.Repeat("s", pad))
	b := &contractBox{
		t: t, root: root, exe: exe,
		home: filepath.Join(root, "home"), work: filepath.Join(root, "work"), tmp: filepath.Join(root, "tmp"),
		ctl: filepath.Join(real, "c"),
	}
	for _, d := range []string{b.home, b.work, b.tmp, b.ctl} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	return b
}

func (b *contractBox) path(rel string) string {
	if rest, ok := strings.CutPrefix(rel, "~/"); ok {
		return filepath.Join(b.home, filepath.FromSlash(rest))
	}
	return filepath.Join(b.work, filepath.FromSlash(rel))
}

func (b *contractBox) write(rel, content string) {
	b.t.Helper()
	p := b.path(rel)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		b.t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		b.t.Fatal(err)
	}
}

func (b *contractBox) read(rel string) string {
	b.t.Helper()
	data, err := os.ReadFile(b.path(rel))
	if err != nil {
		b.t.Fatal(err)
	}
	return string(data)
}

func (b *contractBox) mkdir(rel string) {
	b.t.Helper()
	if err := os.MkdirAll(b.path(rel), 0o755); err != nil {
		b.t.Fatal(err)
	}
}

func (b *contractBox) remove(rel string) {
	b.t.Helper()
	p := b.path(rel)
	if _, err := os.Lstat(p); err != nil {
		b.t.Fatal(err)
	}
	if err := os.RemoveAll(p); err != nil {
		b.t.Fatal(err)
	}
}

func (b *contractBox) edit(rel, old, new string) {
	b.t.Helper()
	s := b.read(rel)
	if !strings.Contains(s, old) {
		b.t.Fatalf("%s does not contain %q", rel, old)
	}
	b.write(rel, strings.ReplaceAll(s, old, new))
}

func (b *contractBox) apm(argv ...string) { b.t.Helper(); b.apmIn("", argv...) }

func (b *contractBox) apmIn(cd string, argv ...string) {
	b.t.Helper()
	r := b.pipe(contractRun{argv: argv, cd: cd})
	if r.exit != 0 {
		b.t.Fatalf("setup: apm-go %s: exit %d\n%s%s", strings.Join(argv, " "), r.exit, r.stdout, r.stderr)
	}
}

func (b *contractBox) env(r contractRun) []string {
	path := os.Getenv("PATH")
	if r.nogit {
		path = filepath.Join(b.ctl, "empty")
	}
	env := []string{
		"PATH=" + path,
		"HOME=" + b.home,
		"USERPROFILE=" + b.home,
		"APM_CONFIG_DIR=" + filepath.Join(b.home, ".apm"),
		"TMP=" + b.tmp, "TEMP=" + b.tmp, "TMPDIR=" + b.tmp,
		"GIT_CEILING_DIRECTORIES=" + b.root,
		"GIT_CONFIG_NOSYSTEM=1",
		"HTTPS_PROXY=http://127.0.0.1:1", "HTTP_PROXY=http://127.0.0.1:1",
		contractChildEnv + "=1",
		"GORACE=log_path='" + filepath.Join(b.ctl, "race") + "' exitcode=0",
		contractNetworkEnv + "=" + filepath.Join(b.ctl, "network"),
		contractStandinEnv + "=" + r.standin,
		contractBinaryEnv + "=" + b.path("~/bin/apm-go"),
	}
	if runtime.GOOS == "windows" {
		for _, k := range []string{"SystemRoot", "SystemDrive", "WINDIR", "COMSPEC", "PATHEXT"} {
			env = append(env, k+"="+os.Getenv(k))
		}
	}
	return append(env, r.env...)
}

func (b *contractBox) dir(r contractRun) string {
	return filepath.Join(b.work, filepath.FromSlash(r.cd))
}

func (b *contractBox) pipe(r contractRun) contractResult {
	b.t.Helper()
	events := filepath.Join(b.ctl, "events")
	cmd := exec.Command(b.exe, r.argv...)
	cmd.Dir = b.dir(r)
	cmd.Env = append(b.env(r), "NO_COLOR=1", "TERM=dumb", contractEventsEnv+"="+events)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	err := cmd.Run()
	var exit *exec.ExitError
	if err != nil && !errors.As(err, &exit) {
		b.t.Fatal(err)
	}
	b.checkRaces()
	return contractResult{
		exit: cmd.ProcessState.ExitCode(), stdout: stdout.String(), stderr: stderr.String(),
		events: b.takeEvents(events),
	}
}

func (b *contractBox) terminal(r contractRun, script []termStep) contractResult {
	b.t.Helper()
	events := filepath.Join(b.ctl, "events")
	raw, exit, err := runInTerminal(termCommand{
		exe: b.exe, args: r.argv, dir: b.dir(r), env: append(b.env(r), contractEventsEnv+"="+events), script: script,
	})
	if err != nil {
		b.t.Fatalf("run in a terminal: %v\n%q", err, raw)
	}
	b.checkRaces()
	return contractResult{exit: exit, screen: renderTerminal(raw, termCols, termRows), events: b.takeEvents(events)}
}

func (b *contractBox) checkRaces() {
	b.t.Helper()
	files, err := filepath.Glob(filepath.Join(b.ctl, "race.*"))
	if err != nil {
		b.t.Fatal(err)
	}
	for _, f := range files {
		data, err := os.ReadFile(f)
		if err != nil {
			b.t.Fatal(err)
		}
		if err := os.Remove(f); err != nil {
			b.t.Fatal(err)
		}
		for _, report := range ownRaces(string(data)) {
			b.t.Errorf("apm-go has a data race\n%s", report)
		}
	}
}

func ownRaces(log string) []string {
	var own []string
	for _, report := range strings.Split(log, "WARNING: DATA RACE\n")[1:] {
		accesses, _, _ := strings.Cut(report, "\n\nGoroutine ")
		first, second, _ := strings.Cut(accesses, "\n\n")
		const reader = "github.com/charmbracelet/ultraviolet.(*TerminalReader)."
		if !strings.Contains(first, reader) || !strings.Contains(second, reader) || strings.Contains(accesses, "github.com/apm-go/") {
			own = append(own, report)
		}
	}
	return own
}

func (b *contractBox) takeEvents(path string) []ux.OutputEvent {
	b.t.Helper()
	if data, err := os.ReadFile(filepath.Join(b.ctl, "network")); err == nil {
		b.t.Fatalf("the command tried to reach the network: %s", data)
	}
	f, err := os.Open(path)
	if err != nil {
		b.t.Fatal(err)
	}
	var out []ux.OutputEvent
	for dec := json.NewDecoder(f); dec.More(); {
		var e ux.OutputEvent
		if err := dec.Decode(&e); err != nil {
			b.t.Fatal(err)
		}
		out = append(out, e)
	}
	if err := errors.Join(f.Close(), os.Remove(path)); err != nil {
		b.t.Fatal(err)
	}
	return out
}

var (
	contractElapsed = regexp.MustCompile(` in \d+\.\d+s\b`)
	contractTime    = regexp.MustCompile(`\b\d{4}-\d\d-\d\dT\d\d:\d\d:\d\d(\.\d+)?(Z|[+-]\d\d:\d\d)`)
	contractRooted  = regexp.MustCompile(`\{S\}(\\[^\s\\"'|<>{}]+)+`)
	contractRootedJ = regexp.MustCompile(`\{S//\}(\\\\[^\s\\"'|<>{}]+)+`)
)

func maskVarying(s string) string {
	s = contractElapsed.ReplaceAllString(s, " in {T}s")
	return contractTime.ReplaceAllString(s, "{TIME}")
}

func (b *contractBox) template(s string) string {
	s = maskVarying(s)
	if runtime.GOOS != "windows" {
		s = strings.ReplaceAll(s, b.root, "{S}")
		return regexp.MustCompile(`\{S\}(/[^\s/"'|<>{}]+)+`).ReplaceAllStringFunc(s, func(m string) string {
			return strings.ReplaceAll(m, "/", "{/}")
		})
	}
	s = strings.ReplaceAll(s, strings.ReplaceAll(b.root, `\`, `\\`), "{S//}")
	s = strings.ReplaceAll(s, b.root, "{S}")
	s = strings.ReplaceAll(s, filepath.ToSlash(b.root), "{S/}")
	s = contractRootedJ.ReplaceAllStringFunc(s, func(m string) string { return strings.ReplaceAll(m, `\\`, "{//}") })
	return contractRooted.ReplaceAllStringFunc(s, func(m string) string { return strings.ReplaceAll(m, `\`, "{/}") })
}

func (b *contractBox) content(data []byte) (canonical []byte, masks string) {
	s := string(data)
	var used []string
	if t := contractTime.ReplaceAllString(s, "{TIME}"); t != s {
		s, used = t, append(used, "time")
	}
	t := s
	for _, root := range []string{strings.ReplaceAll(b.root, `\`, `\\`), b.root, filepath.ToSlash(b.root)} {
		t = strings.ReplaceAll(t, root, "{S}")
	}
	if t != s {
		t = regexp.MustCompile(`\{S\}((\\\\|[\\/])[^\s\\/"'|<>{}]+)+`).ReplaceAllStringFunc(t, func(m string) string {
			return strings.ReplaceAll(strings.ReplaceAll(m, `\\`, "/"), `\`, "/")
		})
		s, used = t, append(used, "sandbox")
	}
	return []byte(s), strings.Join(used, ",")
}

func (b *contractBox) tree() string {
	b.t.Helper()
	var lines []string
	err := filepath.WalkDir(b.root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(b.root, p)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		switch {
		case d.IsDir():
			entries, err := os.ReadDir(p)
			if err != nil {
				return err
			}
			if len(entries) == 0 {
				lines = append(lines, rel+"/")
			}
		case d.Type()&fs.ModeSymlink != 0:
			target, err := os.Readlink(p)
			if err != nil {
				return err
			}
			to, _ := b.content([]byte(target))
			lines = append(lines, rel+" -> "+string(to))
		default:
			data, err := os.ReadFile(p)
			if err != nil {
				return err
			}
			lines = append(lines, rel+" "+b.fileMark(data))
		}
		return nil
	})
	if err != nil {
		b.t.Fatal(err)
	}
	sort.Strings(lines)
	return strings.Join(lines, "\n") + "\n"
}

func (b *contractBox) fileMark(data []byte) string {
	canonical, masks := b.content(data)
	if masks != "" {
		masks = " (masked: " + masks + ")"
	}
	return contractHash(canonical) + masks
}

func contractHash(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])[:16]
}

func (b *contractBox) localCopies() map[string]bool {
	b.t.Helper()
	out := map[string]bool{}
	matches, err := filepath.Glob(filepath.Join(b.work, "*", "apm_modules", "_local", "*"))
	if err != nil {
		b.t.Fatal(err)
	}
	for _, m := range matches {
		rel, err := filepath.Rel(b.work, m)
		if err != nil {
			b.t.Fatal(err)
		}
		out[filepath.ToSlash(rel)] = true
	}
	return out
}

func (b *contractBox) expand(s string) string {
	sep, jsonSep, jsonRoot := "/", "/", b.root
	if runtime.GOOS == "windows" {
		sep, jsonSep, jsonRoot = `\`, `\\`, strings.ReplaceAll(b.root, `\`, `\\`)
	}
	return strings.NewReplacer("{S//}", jsonRoot, "{S/}", filepath.ToSlash(b.root), "{//}", jsonSep, "{S}", b.root, "{/}", sep, "{CR}", "\r").Replace(s)
}
