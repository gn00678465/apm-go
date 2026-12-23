package main

import "testing"

func TestRootError_UsageErrorShape(t *testing.T) {
	for _, tc := range []struct {
		args    []string
		line    string
		path    string
		message string
	}{
		{args("init", "--name", "x"), "apm-go init [project-name] [flags]", "apm-go init", "No such option: --name"},
		{args("plugin", "init", "--name", "x"), "apm-go plugin init [project-name] [flags]", "apm-go plugin init", "No such option: --name"},
		{args("pack", "--bogus"), "apm-go pack [flags]", "apm-go pack", "unknown flag: --bogus"},
		{args("pack", "-m"), "apm-go pack [flags]", "apm-go pack", "Option ''m' in -m' requires an argument."},
		{args("pack", "--format"), "apm-go pack [flags]", "apm-go pack", "Option '--format' requires an argument."},
		{args("pack", "--format", "claude", "--claude-plugin"), "apm-go pack [flags]", "apm-go pack", "Choose one bundle format selector; received: --format claude, --claude-plugin"},
	} {
		chdirTemp(t)
		root := buildRootCmd()
		root.SetArgs(tc.args)
		var stdout string
		var code int
		stderr := captureStderr(t, func() {
			stdout = captureStdout(t, func() {
				cmd, err := root.ExecuteC()
				code = renderRootError(cmd, err)
			})
		})
		want := "Usage: " + tc.line + "\nTry '" + tc.path + " --help' for help.\n\nError: " + tc.message + "\n"
		if code != 2 || stdout != "" || stderr != want {
			t.Errorf("%q: exit %d, stdout %q, stderr %q; want exit 2 and %q", tc.args, code, stdout, stderr, want)
		}
	}
}
