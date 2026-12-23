package main

import (
	"bytes"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

type silentServer struct {
	net.Listener
	reached chan struct{}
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

func TestUpdateDryRun_InterruptedLeavesNoTemporaryDirectory(t *testing.T) {
	const head = "name: proj\nversion: 1.0.0\ntargets: [claude]\n"
	for _, waiting := range []struct {
		name, mode string
		manifest   func(addr string) string
		registries bool
	}{
		{"MCP registry", childLocalRemotes, func(string) string {
			return head + "dependencies:\n  apm:\n    - ./dep\n  mcp:\n    - io.example/demo\n"
		}, false},
		{"git clone", childAsShipped, func(addr string) string {
			return head + "dependencies:\n  apm:\n    - ./dep\n    - git: https://" + addr + "/o/r.git\n"
		}, false},
		{"git tags", childAsShipped, func(addr string) string {
			return head + "dependencies:\n  apm:\n    - git: https://" + addr + "/o/r.git\n      ref: ^1.0.0\n"
		}, false},
		{"package registry", childLocalRemotes, func(addr string) string {
			return head + "registries:\n  local:\n    url: http://" + addr + "\n    insecure: true\n  default: local\ndependencies:\n  apm:\n    - id: acme/sample\n      version: 1.0.0\n"
		}, true},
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
					before := p.state()

					exe, err := os.Executable()
					if err != nil {
						t.Fatal(err)
					}
					cmd := exec.Command(exe, "update", "--dry-run")
					cmd.Dir = p.dir
					cmd.Env = append(isolatedEnv(p.home, p.env...), childProcessEnv+"="+waiting.mode,
						"MCP_REGISTRY_URL=http://"+srv.Addr().String(), "MCP_REGISTRY_ALLOW_HTTP=1")
					var out bytes.Buffer
					cmd.Stdout, cmd.Stderr = &out, &out
					cmd.WaitDelay = time.Second
					inOwnGroup(cmd)
					if err := cmd.Start(); err != nil {
						t.Fatal(err)
					}
					stopped := make(chan struct{})
					go func() {
						_ = cmd.Wait()
						close(stopped)
					}()
					t.Cleanup(func() {
						_ = cmd.Process.Kill()
						<-stopped
					})
					select {
					case <-srv.reached:
					case <-stopped:
						t.Fatalf("update --dry-run ended before it waited:\n%s", out.String())
					case <-time.After(30 * time.Second):
						t.Fatal("update --dry-run never reached the server")
					}
					if left, _ := os.ReadDir(p.tmp); len(left) == 0 {
						t.Fatal("there is no temporary directory to remove")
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
