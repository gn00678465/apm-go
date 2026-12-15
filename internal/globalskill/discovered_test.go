package globalskill

import (
	"encoding/json"
	"errors"
	"os"
	"reflect"
	"strings"
	"testing"

	"github.com/apm-go/apm/internal/globalskill/projector"
)

func discoveredState(ids ...string) State {
	st := NewState()
	for _, id := range ids {
		st.Discovered = append(st.Discovered, DiscoveredSkill{ID: id, Target: projector.TargetClaude, FoundPath: "/x/" + id, NameGuess: id})
	}
	return st
}

func discoveredFile(t *testing.T, ids ...string) []byte {
	t.Helper()
	data, err := json.Marshal(map[string]any{
		"schema_version": 1,
		"skills":         map[string]any{},
		"projections":    map[string]any{},
		"discovered":     discoveredState(ids...).Discovered,
	})
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func TestStateStore_DiscoveredIDIsAKey(t *testing.T) {
	for _, tt := range []struct {
		name string
		ids  []string
		want string
	}{
		{"empty id", []string{""}, "discovered[0].id is missing"},
		{"empty id after a good one", []string{"claude:a", ""}, "discovered[1].id is missing"},
		{"repeated id", []string{"claude:a", "claude:b", "claude:a"}, `discovered[2].id: "claude:a" is also the id of discovered[0]`},
	} {
		t.Run(tt.name, func(t *testing.T) {
			p := testPaths(t)
			s := NewStateStore(p)
			if err := s.Save(discoveredState("claude:keep")); err != nil {
				t.Fatal(err)
			}
			before, err := os.ReadFile(p.StateFile())
			if err != nil {
				t.Fatal(err)
			}
			err = s.Save(discoveredState(tt.ids...))
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("Save = %v, want a refusal naming %q", err, tt.want)
			}
			after, err := os.ReadFile(p.StateFile())
			if err != nil {
				t.Fatal(err)
			}
			if string(after) != string(before) {
				t.Errorf("the refused Save changed %s", p.StateFile())
			}
			if err := os.WriteFile(p.StateFile(), discoveredFile(t, tt.ids...), 0o644); err != nil {
				t.Fatal(err)
			}
			_, err = s.Load()
			var corrupt *CorruptStateError
			if !errors.As(err, &corrupt) || !strings.Contains(err.Error(), tt.want) {
				t.Errorf("Load = %v, want a *CorruptStateError naming %q", err, tt.want)
			}
		})
	}
}

func TestStateStore_DistinctDiscoveredIDsRoundTrip(t *testing.T) {
	p := testPaths(t)
	s := NewStateStore(p)
	want := discoveredState("claude:a", "codex:a", "claude:b")
	if err := s.Save(want); err != nil {
		t.Fatalf("Save of distinct discovered ids: %v", err)
	}
	got, err := s.Load()
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("Load = %+v, want %+v", got.Discovered, want.Discovered)
	}
	if err := os.WriteFile(p.StateFile(), discoveredFile(t, "claude:a", "codex:a"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Load(); err != nil {
		t.Errorf("Load of distinct discovered ids: %v", err)
	}
}
