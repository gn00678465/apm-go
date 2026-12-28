package globalskill

import (
	"context"
	"errors"
	"os"
	"reflect"
	"testing"

	"github.com/apm-go/apm/internal/gitops"
	"github.com/apm-go/apm/internal/globalskill/projector"
)

func TestReconcile_InterruptedBeforeTheClaimIsWritten(t *testing.T) {
	for name, tc := range map[string]struct {
		run func(env svcEnv, stop func()) error
	}{
		"while it encodes the claim": {func(env svcEnv, stop func()) error {
			env.svc.stateFault = func() error { stop(); return nil }
			_, err := env.svc.Reconcile(Scope{}, false)
			return err
		}},
		"with a claim that needs no write": {func(env svcEnv, stop func()) error {
			cfg, err := NewConfigStore(env.svc.Paths).Load()
			if err != nil {
				return err
			}
			st, err := NewStateStore(env.svc.Paths).Load()
			if err != nil {
				return err
			}
			reg, err := projector.NewTargetRegistry(env.home, nil)
			if err != nil {
				return err
			}
			stop()
			_, _, err = Reconciler{Paths: env.svc.Paths, Home: env.home, Registry: reg, NewProjector: env.svc.NewProjector}.Apply(cfg, st, Scope{}, false)
			return err
		}},
	} {
		t.Run(name, func(t *testing.T) {
			env := newSvcEnv(t, false)
			env.install(t, Source{Type: SourceLocalCopy, Ref: env.skillDir(t, "demo", map[string]string{"SKILL.md": "x"})}, "", projector.TargetClaude)
			if err := os.RemoveAll(env.target(projector.TargetClaude, "demo")); err != nil {
				t.Fatal(err)
			}
			before := homeSnapshot(env.home)
			ctx, cancel := context.WithCancel(t.Context())
			t.Cleanup(gitops.UseContext(ctx))
			if err := tc.run(env, cancel); !errors.Is(err, gitops.ErrInterrupted) {
				t.Errorf("an interrupted reconcile = %v, want ErrInterrupted", err)
			}
			if after := homeSnapshot(env.home); !reflect.DeepEqual(after, before) {
				t.Errorf("an interrupted reconcile changed the home:\n%v\nwant:\n%v", after, before)
			}
		})
	}
}
