package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"runtime"
	"strings"
	"testing"

	"github.com/apm-go/apm/internal/gitops"
)

type marshalled func() ([]byte, error)

func (m marshalled) MarshalJSON() ([]byte, error) { return m() }

func TestJSONOutput_InterruptedWhileItEncodes(t *testing.T) {
	for name, write := range map[string]func(out *bytes.Buffer, v any) error{
		"global": func(out *bytes.Buffer, v any) (err error) {
			out.WriteString(captureStdout(t, func() { err = printJSON(v) }))
			return err
		},
		"pack":              func(out *bytes.Buffer, v any) error { return writePackJSON(out, v, false) },
		"pack that refuses": func(out *bytes.Buffer, v any) error { return writePackJSON(out, v, true) },
	} {
		t.Run(name, func(t *testing.T) {
			run := func(writing bool, encoded error) (string, error) {
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				defer gitops.UseContext(ctx)()
				if writing {
					if err := gitops.BeginWrite(); err != nil {
						t.Fatal(err)
					}
				}
				var out bytes.Buffer
				err := write(&out, map[string]any{"a": marshalled(func() ([]byte, error) {
					if encoded == nil {
						cancel()
					}
					return []byte("1"), encoded
				})})
				return out.String(), err
			}
			if out, err := run(false, nil); !errors.Is(err, gitops.ErrInterrupted) || out != "" {
				t.Errorf("before the first write: %v and %q, want ErrInterrupted and no output", err, out)
			}
			if out, err := run(true, nil); err != nil || !json.Valid([]byte(out)) {
				t.Errorf("after the first write: %v and %q, want the whole document", err, out)
			}
			broken := errors.New("broken")
			if out, err := run(false, broken); !errors.Is(err, broken) || out != "" {
				t.Errorf("a value that cannot be encoded: %v and %q, want its error and no output", err, out)
			}
		})
	}
}

type interruptedIn struct {
	context.Context
	function string
}

func (c interruptedIn) Err() error {
	calls := make([]uintptr, 64)
	frames := runtime.CallersFrames(calls[:runtime.Callers(1, calls)])
	for {
		frame, more := frames.Next()
		if strings.HasSuffix(frame.Function, "."+c.function) {
			return context.Canceled
		}
		if !more {
			return nil
		}
	}
}

func TestJSONCommands_InterruptedWhileTheyEncode(t *testing.T) {
	e := newGlobalEnv(t)
	t.Chdir(t.TempDir())
	writeTestFile(t, "sk/SKILL.md", skillDoc("sk", "x"))
	writeTestFile(t, "apm.yml", "name: p\nversion: 1.0.0\ndescription: d\nlicense: MIT\ntarget: claude\n")
	e.mustRun("global", "install", "./sk", "--target", "claude")
	e.mustRun("global", "group", "create", "g", "sk")
	for _, tc := range []struct {
		function string
		args     []string
	}{
		{"printJSON", []string{"global", "list", "--json"}},
		{"printJSON", []string{"global", "group", "list", "--json"}},
		{"printJSON", []string{"global", "doctor", "--json"}},
		{"writePackJSON", []string{"pack", "--dry-run", "--json"}},
	} {
		t.Run(strings.Join(tc.args, " "), func(t *testing.T) {
			if out := e.mustRun(tc.args...); !json.Valid([]byte(out)) {
				t.Fatalf("with no interrupt it printed %q", out)
			}
			defer gitops.UseContext(interruptedIn{t.Context(), tc.function})()
			var err error
			out := captureStdout(t, func() { _, err = executeRoot(buildRootCmdWith(e.deps), tc.args) })
			if !errors.Is(err, gitops.ErrInterrupted) || out != "" {
				t.Errorf("%v and %q, want ErrInterrupted and no output", err, out)
			}
		})
	}
}
