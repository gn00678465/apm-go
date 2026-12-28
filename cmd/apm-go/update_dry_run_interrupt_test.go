package main

import (
	"bytes"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

type silentServer struct {
	net.Listener
	reached chan struct{}
	open    atomic.Int32
}

func newSilentServer(t *testing.T) *silentServer {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	s := &silentServer{Listener: l, reached: make(chan struct{}, 16)}
	var conns []net.Conn
	done := make(chan struct{})
	go func() {
		defer close(done)
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			conns = append(conns, c)
			s.open.Add(1)
			go func() {
				_, _ = io.Copy(io.Discard, c)
				s.open.Add(-1)
			}()
			select {
			case s.reached <- struct{}{}:
			default:
			}
		}
	}()
	t.Cleanup(func() {
		l.Close()
		<-done
		for _, c := range conns {
			c.Close()
		}
	})
	return s
}

func (p *dryRunProject) runUntilReached(srv *silentServer, mode string, args ...string) (cmd *exec.Cmd, stopped chan struct{}, out *bytes.Buffer) {
	p.t.Helper()
	env := p.env
	p.env = append(env[:len(env):len(env)], "MCP_REGISTRY_URL=http://"+srv.Addr().String(), "MCP_REGISTRY_ALLOW_HTTP=1")
	cmd, stopped, out = p.start(mode, args...)
	p.env = env
	select {
	case <-srv.reached:
	case <-stopped:
		p.t.Fatalf("%v ended before it waited:\n%s", args, out.String())
	case <-time.After(60 * time.Second):
		p.t.Fatalf("%v never reached the server", args)
	}
	return cmd, stopped, out
}

func (p *dryRunProject) installedFrom(addr string) {
	p.t.Helper()
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		p.t.Fatal(err)
	}
	source, checkout := filepath.Join(p.home, "source"), filepath.Join(p.dir, "apm_modules", "o", "r")
	commit := subdirGitRepo(p.t, source, map[string]string{"apm.yml": "name: r\nversion: 1.0.0\n"})
	gitCmd(p.t, source, "branch", "-M", "main")
	gitCmd(p.t, p.home, "clone", "-q", "-c", "core.autocrlf=false", "--branch", "main", source, checkout)
	p.write(map[string]string{"apm.lock.yaml": "lockfile_version: '1'\ndependencies:\n- repo_url: o/r\n  host: " + host + "\n  port: " + port +
		"\n  resolved_commit: " + commit + "\n  resolved_ref: main\n  package_type: apm_package\n"})
}

func TestUpdate_InterruptedPutsBackWhatItReplaced(t *testing.T) {
	t.Parallel()
	for how, interrupt := range interruptions {
		t.Run(how, func(t *testing.T) {
			t.Parallel()
			p, _, _ := newStoppedProject(t)
			lock, manifest := p.file("apm.lock.yaml"), p.file("apm.yml")
			srv := newSilentServer(t)
			p.write(map[string]string{"apm.yml": manifest + "  mcp:\n    - io.example/demo\n"})
			cmd, stopped, out := p.runUntilReached(srv, childLocalRemotes, "update")
			if err := interrupt(cmd); err != nil {
				t.Fatal(err)
			}
			select {
			case <-stopped:
			case <-time.After(20 * time.Second):
				t.Fatal("update went on after the interrupt")
			}
			if cmd.ProcessState.ExitCode() != 130 || strings.Contains(out.String(), " x ") || len(p.scratch()) > 0 || p.file("apm.lock.yaml") != lock {
				t.Fatalf("the interrupted update: %v, backups %q\n%s", cmd.ProcessState, p.scratch(), out.String())
			}
			for _, repo := range []string{"acme/remote", "acme/other"} {
				if got := p.head(repo); got != p.first[repo] {
					t.Errorf("the interrupted update left %s at %s, want %s", repo, got, p.first[repo])
				}
			}
			p.write(map[string]string{"apm.yml": manifest})
			text := p.succeeds("install")
			for _, repo := range []string{"acme/remote", "acme/other"} {
				if got := p.head(repo); got != p.first[repo] {
					t.Errorf("install left %s at %s, want %s\n%s", repo, got, p.first[repo], text)
				}
			}
			if p.file("apm.lock.yaml") != lock || len(p.scratch()) > 0 {
				t.Errorf("install changed the lock or left %q\n%s", p.scratch(), text)
			}
		})
	}
}

func TestUpdateDryRun_InterruptedLeavesNoTemporaryDirectory(t *testing.T) {
	t.Parallel()
	const head = "name: proj\nversion: 1.0.0\ntargets: [claude]\n"
	for _, waiting := range []struct {
		name, mode string
		manifest   func(addr string) string
		registries bool
		installed  bool
	}{
		{"MCP registry", childLocalRemotes, func(string) string {
			return head + "dependencies:\n  apm:\n    - ./dep\n  mcp:\n    - io.example/demo\n"
		}, false, false},
		{"git clone", childAsShipped, func(addr string) string {
			return head + "dependencies:\n  apm:\n    - ./dep\n    - git: https://" + addr + "/o/r.git\n"
		}, false, false},
		{"git branch check", childAsShipped, func(addr string) string {
			return head + "dependencies:\n  apm:\n    - git: https://" + addr + "/o/r.git\n      ref: main\n"
		}, false, true},
		{"git tags", childAsShipped, func(addr string) string {
			return head + "dependencies:\n  apm:\n    - git: https://" + addr + "/o/r.git\n      ref: ^1.0.0\n"
		}, false, false},
		{"package registry", childLocalRemotes, func(addr string) string {
			return head + "registries:\n  local:\n    url: http://" + addr + "\n    insecure: true\n  default: local\ndependencies:\n  apm:\n    - id: acme/sample\n      version: 1.0.0\n"
		}, true, false},
	} {
		for how, interrupt := range interruptions {
			for _, twice := range []bool{false, true} {
				name := waiting.name + "/" + how
				if twice {
					name += " twice"
				}
				t.Run(name, func(t *testing.T) {
					t.Parallel()
					srv := newSilentServer(t)
					p := newDryRunProject(t, dryRunLocalFiles())
					p.write(map[string]string{"apm.yml": waiting.manifest(srv.Addr().String())})
					if waiting.registries {
						writeTestFile(t, filepath.Join(p.home, ".apm", "config.json"), `{"experimental":{"registries":true}}`)
					}
					if waiting.installed {
						p.installedFrom(srv.Addr().String())
					}
					before := p.state()
					cmd, stopped, out := p.runUntilReached(srv, waiting.mode, "update", "--dry-run")
					if left, _ := os.ReadDir(p.tmp); len(left) == 0 {
						t.Fatal("there is no temporary directory to remove")
					}
					if cloned, _ := filepath.Glob(filepath.Join(p.tmp, "*", "apm_modules", "o", "r")); waiting.installed && len(cloned) > 0 {
						t.Fatalf("update --dry-run clones %q, want it to ask for the branch", cloned)
					}
					if err := interrupt(cmd); err != nil {
						t.Fatal(err)
					}
					if twice {
						time.Sleep(100 * time.Millisecond)
						_ = interrupt(cmd)
					}
					select {
					case <-stopped:
					case <-time.After(20 * time.Second):
						t.Fatal("update --dry-run went on after the interrupt")
					}
					if code := cmd.ProcessState.ExitCode(); code != 130 {
						t.Errorf("exit = %d, want 130\n%s", code, out.String())
					}
					p.sameState("an interrupted update --dry-run", before)
					if twice {
						return
					}
					if out.Len() != 0 {
						t.Errorf("an interrupted update --dry-run printed:\n%s", out.String())
					}
					left, err := os.ReadDir(p.tmp)
					if err != nil {
						t.Fatal(err)
					}
					for _, entry := range left {
						t.Errorf("an interrupted update --dry-run left %s", entry.Name())
					}
				})
			}
		}
	}
}
