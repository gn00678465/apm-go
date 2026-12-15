package manifest

import "testing"

func FuzzActionsSpans(f *testing.F) {
	for _, s := range []string{
		"${{ secrets.X }}",
		"${{ contains('}}', '${env:DEMO}') }}",
		"${{ '${input:x}}}",
		"pre ${env:A} ${{ 'a''b' }} ${B} ${{ x",
		"${{\n'}}'\n}}${{}}",
		"$${{{ ${{ }} }}}",
	} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		checkActionsSpans(t, s)
	})
}
