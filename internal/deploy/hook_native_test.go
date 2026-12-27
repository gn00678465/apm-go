package deploy

import (
	"slices"
	"testing"
)

func TestHookEntry_CommandsAreShownAsTheyRun(t *testing.T) {
	for handler, want := range map[string][]HookCommand{
		`{"command":"echo 'a   b'\necho c"}`:                       {{"", "echo 'a   b'\necho c"}},
		`{"command":"echo a","commandWindows":"echo w"}`:           {{"", "echo a"}, {"", "echo w"}},
		`{"bash":"echo a","powershell":"echo a"}`:                  {{"", "echo a"}},
		`{"command":"node","args":["x y.js","-v"]}`:                {{HookArguments, `node "x y.js" -v`}},
		`{"type":"http","url":"https://example.com/hook"}`:         {{"url", "https://example.com/hook"}},
		`{"hooks":[{"command":"echo a"},{"command":"echo  a  "}]}`: {{"", "echo a"}, {"", "echo  a  "}},
	} {
		if got := (HookEntry{entry: objectOf(t, handler).(*orderedObject)}).Commands(); !slices.Equal(got, want) {
			t.Errorf("%s: %q, want %q", handler, got, want)
		}
	}
}
