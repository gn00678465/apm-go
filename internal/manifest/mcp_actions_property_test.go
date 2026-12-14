package manifest

import (
	"math/rand"
	"reflect"
	"strings"
	"testing"
)

const actionsPropertySeed = 20261215

type actionsSegment struct {
	kind string
	text string
	name string
}

var actionsVarNames = []string{"A", "B_1", "TOKEN", "UNSET", "x9"}

var actionsLookup = map[string]string{"A": "va", "B_1": "v{b}", "TOKEN": "$tok", "x9": "x 9"}

func pick(r *rand.Rand, xs []string) string {
	return xs[r.Intn(len(xs))]
}

func actionsLiteral(r *rand.Rand) string {
	var b strings.Builder
	for n := r.Intn(6); n > 0; n-- {
		b.WriteString(pick(r, []string{"a", "Z", "0", " ", "-", "/", ":", "=", "}", "'", "\"", "\n", "x}}", "é"}))
	}
	return b.String()
}

func actionsEnvToken(r *rand.Rand) (string, string) {
	name := pick(r, actionsVarNames)
	if r.Intn(2) == 0 {
		return "${env:" + name + "}", name
	}
	return "${" + name + "}", name
}

func actionsStringLiteral(r *rand.Rand) string {
	var b strings.Builder
	b.WriteByte('\'')
	for n := r.Intn(6); n > 0; n-- {
		switch r.Intn(9) {
		case 0:
			b.WriteString("}}")
		case 1:
			b.WriteString("''")
		case 2:
			b.WriteString("\n")
		case 3:
			tok, _ := actionsEnvToken(r)
			b.WriteString(tok)
		case 4:
			b.WriteString("${input:id}")
		case 5:
			b.WriteString("${{")
		case 6:
			b.WriteString(pick(r, []string{"{", "}", "$", "{0}"}))
		default:
			b.WriteString(pick(r, []string{"a", "b c", "é", "-", "\""}))
		}
	}
	b.WriteByte('\'')
	return b.String()
}

func actionsExpression(r *rand.Rand) string {
	var b strings.Builder
	b.WriteString("${{")
	for n := r.Intn(5); n > 0; n-- {
		switch r.Intn(6) {
		case 0, 1:
			b.WriteString(actionsStringLiteral(r))
		case 2:
			b.WriteString("\n")
		case 3:
			tok, _ := actionsEnvToken(r)
			b.WriteString(tok + " ")
		case 4:
			b.WriteString("${input:id} ")
		default:
			b.WriteString(pick(r, []string{" ", "contains(", ")", ", ", "secrets.X", "a == b", "{", "!"}))
		}
	}
	b.WriteString("}}")
	return b.String()
}

func actionsValue(r *rand.Rand) []actionsSegment {
	var segs []actionsSegment
	for n := 1 + r.Intn(6); n > 0; n-- {
		switch r.Intn(5) {
		case 0:
			segs = append(segs, actionsSegment{kind: "lit", text: actionsLiteral(r)})
		case 1:
			tok, name := actionsEnvToken(r)
			segs = append(segs, actionsSegment{kind: "env", text: tok, name: name})
		case 2:
			if r.Intn(4) == 0 {
				segs = append(segs, actionsSegment{kind: "input", text: "${input:id}"})
			} else {
				segs = append(segs, actionsSegment{kind: "lit", text: actionsLiteral(r)})
			}
		default:
			segs = append(segs, actionsSegment{kind: "expr", text: actionsExpression(r)})
		}
	}
	return segs
}

func joinSegments(segs []actionsSegment) string {
	var b strings.Builder
	for _, s := range segs {
		b.WriteString(s.text)
	}
	return b.String()
}

func TestActionsExpression_Property(t *testing.T) {
	r := rand.New(rand.NewSource(actionsPropertySeed))
	lookup := func(name string) (string, bool) {
		v, ok := actionsLookup[name]
		return v, ok
	}
	for i := 0; i < 5000; i++ {
		segs := actionsValue(r)
		value := joinSegments(segs)

		var exprs, envs, inputs []string
		undefined := false
		var baked, rewritten strings.Builder
		for _, s := range segs {
			if s.kind == "env" {
				rewritten.WriteString("{env:" + s.name + "}")
			} else {
				rewritten.WriteString(s.text)
			}
			switch s.kind {
			case "expr":
				exprs = append(exprs, s.text)
				baked.WriteString(s.text)
			case "env":
				envs = append(envs, s.text)
				if v, ok := actionsLookup[s.name]; ok {
					baked.WriteString(v)
				} else {
					undefined = true
					baked.WriteString(s.text)
				}
			case "input":
				inputs = append(inputs, s.text)
				baked.WriteString(s.text)
			default:
				baked.WriteString(s.text)
			}
		}

		var gotExprs, gotEnvs, gotInputs []string
		for _, p := range RecognizePlaceholders(value) {
			switch p.Type {
			case PlaceholderActions:
				gotExprs = append(gotExprs, p.Raw)
			case PlaceholderEnv:
				gotEnvs = append(gotEnvs, p.Raw)
			case PlaceholderInput:
				gotInputs = append(gotInputs, p.Raw)
			}
		}
		if !reflect.DeepEqual(gotExprs, exprs) {
			t.Fatalf("value %q: ${{ ... }} expressions = %q, want %q: an expression ends at the first }} outside a single-quoted string", value, gotExprs, exprs)
		}
		if !reflect.DeepEqual(gotEnvs, envs) || !reflect.DeepEqual(gotInputs, inputs) {
			t.Fatalf("value %q: env %q input %q, want env %q input %q: text inside an expression is no placeholder", value, gotEnvs, gotInputs, envs, inputs)
		}

		out, diags, refuse, omit := ResolvePlaceholders(value, ResolveTranslate, PosEnvDict, lookup)
		if out != value || diags != nil || refuse || omit {
			t.Fatalf("translate %q = %q %v %v %v, want the value as declared", value, out, diags, refuse, omit)
		}

		out, diags, refuse, omit = ResolvePlaceholders(value, ResolveBake, PosEnvDict, lookup)
		switch {
		case len(inputs) > 0:
			if out != value || !refuse || omit || len(diags) != len(inputs) {
				t.Fatalf("bake %q = %q %v refuse=%v omit=%v, want the server refused once per ${input:...} outside an expression (%d)", value, out, diags, refuse, omit, len(inputs))
			}
		case undefined:
			if out != value || refuse || !omit {
				t.Fatalf("bake %q = %q refuse=%v omit=%v, want the key omitted for a variable outside an expression that is not set", value, out, refuse, omit)
			}
		default:
			if out != baked.String() || refuse || omit || diags != nil {
				t.Fatalf("bake %q = %q %v refuse=%v omit=%v, want %q: each expression as declared, each variable outside one expanded", value, out, diags, refuse, omit, baked.String())
			}
		}

		if got := ReplaceEnvOutsideActions(value, "{env:$1}"); got != rewritten.String() {
			t.Fatalf("ReplaceEnvOutsideActions(%q) = %q, want %q: each variable outside an expression rewritten, each expression as declared", value, got, rewritten.String())
		}

		if HasPlaceholder(value) != (len(exprs)+len(envs)+len(inputs) > 0) {
			t.Fatalf("HasPlaceholder(%q) = %v, want %v", value, HasPlaceholder(value), len(exprs)+len(envs)+len(inputs) > 0)
		}
	}
}
