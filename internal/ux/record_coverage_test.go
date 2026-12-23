package ux

import (
	"go/ast"
	"go/parser"
	"go/token"
	"maps"
	"os"
	"slices"
	"strings"
	"testing"
)

var writesWithoutRecorder = map[string]string{
	"printer.go emit":                    "the one place that writes and records",
	"clack.go Banner":                    clackReason,
	"clack.go Bar":                       clackReason,
	"clack.go Detail":                    clackReason,
	"clack.go Embed":                     clackReason,
	"clack.go Intro":                     clackReason,
	"clack.go Line":                      clackReason,
	"clack.go Note":                      clackReason,
	"clack.go Outro":                     clackReason,
	"clack.go Step":                      clackReason,
	"clack.go Warn":                      clackReason,
	"spinner.go render":                  spinnerReason,
	"spinner.go clearLine":               spinnerReason,
	"interactive.go inputFormWith":       formReason,
	"interactive.go runField":            formReason,
	"interactive.go runMultiSelectField": formReason,
}

const (
	clackReason   = "the interactive transcript is one frame on stderr by design (PRODUCT.md, Interactive init)"
	spinnerReason = "an animation frame is redrawn in place on a terminal and leaves no line"
	formReason    = "huh draws the form on stderr itself"
)

func streamWrites(src []byte, name string) (map[string]bool, error) {
	file, err := parser.ParseFile(token.NewFileSet(), name, src, parser.SkipObjectResolution)
	if err != nil {
		return nil, err
	}
	out := map[string]bool{}
	for _, decl := range file.Decls {
		owner := "(package)"
		if fn, ok := decl.(*ast.FuncDecl); ok {
			owner = fn.Name.Name
		} else if gen, ok := decl.(*ast.GenDecl); ok && gen.Tok == token.VAR {
			owner = gen.Specs[0].(*ast.ValueSpec).Names[0].Name
		}
		ast.Inspect(decl, func(n ast.Node) bool {
			sel, ok := n.(*ast.SelectorExpr)
			if !ok {
				return true
			}
			pkg, _ := sel.X.(*ast.Ident)
			switch method := sel.Sel.Name; {
			case method == "WithOutput", method == "Write", method == "WriteTo",
				strings.HasPrefix(method, "Fprint"), strings.HasPrefix(method, "Print"),
				pkg != nil && pkg.Name == "io" && (method == "WriteString" || strings.HasPrefix(method, "Copy")):
				out[name+" "+owner] = true
			case method == "WriteString":
				if inner, ok := sel.X.(*ast.SelectorExpr); ok && strings.HasPrefix(inner.Sel.Name, "Std") {
					out[name+" "+owner] = true
				}
			}
			return true
		})
	}
	return out, nil
}

func TestEveryWriteGoesThroughTheRecorder(t *testing.T) {
	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatal(err)
	}
	found := map[string]bool{}
	for _, e := range entries {
		if !strings.HasSuffix(e.Name(), ".go") || strings.HasSuffix(e.Name(), "_test.go") {
			continue
		}
		src, err := os.ReadFile(e.Name())
		if err != nil {
			t.Fatal(err)
		}
		writes, err := streamWrites(src, e.Name())
		if err != nil {
			t.Fatal(err)
		}
		maps.Copy(found, writes)
	}
	for _, name := range slices.Sorted(maps.Keys(found)) {
		if writesWithoutRecorder[name] == "" {
			t.Errorf("%s writes to a stream without emit, so the contract tests do not see it; call emit, or list it in writesWithoutRecorder with a reason", name)
		}
	}
	for _, name := range slices.Sorted(maps.Keys(writesWithoutRecorder)) {
		if !found[name] {
			t.Errorf("writesWithoutRecorder lists %s, which writes nothing", name)
		}
	}
}

func TestStreamWritesFindsEachWayToWrite(t *testing.T) {
	for _, body := range []string{
		`lipgloss.Fprintln(w, "x")`, `lipgloss.Println("x")`, `fmt.Fprintf(w, "x")`, `fmt.Print("x")`,
		`io.WriteString(w, "x")`, `io.Copy(w, r)`, `w.Write(nil)`, `os.Stdout.WriteString("x")`, `b.WriteTo(w)`, `f.WithOutput(w)`,
	} {
		got, err := streamWrites([]byte("package ux\nfunc leak() { "+body+" }\n"), "x.go")
		if err != nil {
			t.Fatal(err)
		}
		if !got["x.go leak"] {
			t.Errorf("%s was not found", body)
		}
	}
	got, err := streamWrites([]byte("package ux\nfunc pure() { b.WriteString(\"x\"); emit(OutputPlain, w, \"x\") }\n"), "x.go")
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 0 {
		t.Errorf("found %v in a function that writes to no stream", got)
	}
}
