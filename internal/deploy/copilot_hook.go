package deploy

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"unicode/utf16"
	"unicode/utf8"

	"github.com/apm-go/apm/internal/manifest"
)

type copilotHookError struct{ err error }

func (e *copilotHookError) Error() string { return e.err.Error() }

var copilotHookEvents = map[string]string{
	"PreToolUse":        "preToolUse",
	"PostToolUse":       "postToolUse",
	"UserPromptSubmit":  "userPromptSubmitted",
	"userPromptSubmit":  "userPromptSubmitted",
	"SessionStart":      "sessionStart",
	"Stop":              "agentStop",
	"AgentStop":         "agentStop",
	"PreTaskExecution":  "preTaskExecution",
	"PostTaskExecution": "postTaskExecution",
}

func copilotHookPath(p Primitive) string {
	return ".github/hooks/" + copilotHookFile(p) + ".json"
}

func deployCopilotHook(p Primitive, projectDir string) (files, notes []string, changed []HookEntry, err error) {
	src, err := p.hookSource()
	if err != nil {
		return nil, nil, nil, fmt.Errorf("deploy %s %s: %w", p.Type, p.Name, err)
	}
	var data []byte
	hook := rewriteHook("copilot", p, activeDeployMode.hookFiles, func(scripts *hookRewriter) (err error) {
		data, err = copilotHookBytes(src, scripts)
		return err
	})
	if _, known := hook.skipped.(*copilotHookError); hook.skipped != nil && !known {
		return nil, nil, nil, &copilotHookError{hook.skipped}
	} else if hook.skipped != nil {
		return nil, nil, nil, hook.skipped
	}
	notes = hook.scripts.notes
	if hook.err != nil {
		return nil, notes, nil, hook.err
	}
	destPath := copilotHookPath(p)
	if err := CheckDeployWrite(projectDir, destPath); err != nil {
		return nil, nil, nil, err
	}
	if placeFile(p, destPath) == placeSkip {
		return nil, nil, nil, nil
	}
	files, taken, err := placeHookFiles(p, hook.files, projectDir)
	if err != nil {
		return files, notes, nil, err
	}
	if taken != "" {
		return files, append(notes, fmt.Sprintf("Skipped copilot hook %s: %s.", hookFileName(p), taken)), nil, nil
	}
	absDest := filepath.Join(projectDir, filepath.FromSlash(destPath))
	old, _ := os.ReadFile(absDest)
	if err := os.MkdirAll(filepath.Dir(absDest), 0755); err != nil {
		return files, notes, nil, fmt.Errorf("deploy %s %s: %w", p.Type, p.Name, err)
	}
	if err := os.WriteFile(absDest, data, 0644); err != nil {
		return files, notes, nil, fmt.Errorf("deploy %s %s: %w", p.Type, p.Name, err)
	}
	return append(files, destPath), notes, ChangedCopilotHooks(HookEntry{Config: destPath, DepKey: p.DepKey, Source: p.DepKey, File: hookFileName(p)}, data, old), nil
}

func ChangedCopilotHooks(as HookEntry, data, old []byte) []HookEntry {
	before := map[string]bool{}
	for _, h := range copilotHookEntries(as, old) {
		before[h.Event+"\x00"+canonicalJSON(h.entry)] = true
	}
	return slices.DeleteFunc(copilotHookEntries(as, data), func(h HookEntry) bool { return before[h.Event+"\x00"+canonicalJSON(h.entry)] })
}

func copilotHookEntries(as HookEntry, data []byte) []HookEntry {
	doc, err := copilotHookDocument(data)
	if err != nil {
		return nil
	}
	as.Target = "copilot"
	var out []HookEntry
	events := doc.vals["hooks"].(*orderedObject)
	for _, name := range events.keys {
		for _, entry := range events.vals[name].([]any) {
			h := as
			h.Event, h.entry = name, entry.(*orderedObject)
			out = append(out, h)
		}
	}
	return out
}

func copilotHookBytes(src []byte, scripts *hookRewriter) ([]byte, error) {
	doc, err := copilotHookDocument(src)
	if err == nil {
		scripts.document(doc)
		err = scripts.err
	}
	if err != nil {
		return nil, &copilotHookError{err}
	}
	out, err := encodeOrderedJSON(doc)
	if err != nil {
		return nil, &copilotHookError{err}
	}
	return append(asciiJSON(out), '\n'), nil
}

func copilotHookDocument(src []byte) (*orderedObject, error) {
	if !utf8.Valid(src) {
		return nil, errors.New("not valid UTF-8")
	}
	val, err := decodeOrderedJSON(src)
	if err != nil {
		return nil, errors.New("not valid JSON")
	}
	doc, ok := pythonNumbers(val).(*orderedObject)
	if !ok {
		return nil, errors.New("the top level is not an object")
	}
	if holdsOnlyEvents(doc) {
		wrapped := newOrderedObject()
		wrapped.set("hooks", doc)
		doc = wrapped
	}
	events := newOrderedObject()
	if val, ok := doc.vals["hooks"]; ok {
		if events, ok = val.(*orderedObject); !ok {
			return nil, errors.New("'hooks' is not an object")
		}
	}
	doc.set("hooks", renameCopilotEvents(events))
	if _, ok := doc.vals["version"]; !ok {
		doc.set("version", json.Number("1"))
	}
	return doc, checkCopilotHook(doc)
}

func holdsOnlyEvents(doc *orderedObject) bool {
	if _, ok := doc.vals["hooks"]; ok || len(doc.keys) == 0 {
		return false
	}
	for _, val := range doc.vals {
		if _, ok := val.([]any); !ok {
			return false
		}
	}
	return true
}

func renameCopilotEvents(events *orderedObject) *orderedObject {
	out := newOrderedObject()
	for _, name := range events.keys {
		entries := events.vals[name]
		if renamed, ok := copilotHookEvents[name]; ok {
			name = renamed
		}
		have, haveList := out.vals[name].([]any)
		more, moreList := entries.([]any)
		if haveList && moreList {
			entries = append(have, more...)
		}
		out.set(name, entries)
	}
	return out
}

func checkCopilotHook(doc *orderedObject) error {
	if !equalsOne(doc.vals["version"]) {
		return errors.New("top-level version must equal 1")
	}
	events := doc.vals["hooks"].(*orderedObject)
	for _, name := range events.keys {
		entries, ok := events.vals[name].([]any)
		if !ok {
			return fmt.Errorf("hook event %q must contain a list", name)
		}
		for i, entry := range entries {
			obj, ok := entry.(*orderedObject)
			if !ok {
				return fmt.Errorf("hook event %q entry %d must be an object", name, i)
			}
			if handlers := obj.vals["hooks"]; handlers != nil && !isObjectList(handlers) {
				return fmt.Errorf("hook event %q entry %d handlers must be objects", name, i)
			}
		}
	}
	return nil
}

func isObjectList(val any) bool {
	list, ok := val.([]any)
	for _, item := range list {
		if _, isObject := item.(*orderedObject); !isObject {
			return false
		}
	}
	return ok
}

func equalsOne(val any) bool {
	switch v := val.(type) {
	case bool:
		return v
	case json.Number:
		f, err := v.Float64()
		return err == nil && f == 1
	}
	return false
}

func pythonNumbers(val any) any {
	switch v := val.(type) {
	case *orderedObject:
		for _, key := range v.keys {
			v.vals[key] = pythonNumbers(v.vals[key])
		}
	case []any:
		for i := range v {
			v[i] = pythonNumbers(v[i])
		}
	case json.Number:
		if v == "-0" {
			return json.Number("0")
		}
		if !strings.ContainsAny(string(v), ".eE") {
			return v
		}
		if f, _ := strconv.ParseFloat(string(v), 64); !math.IsInf(f, 0) {
			return json.Number(manifest.PyFloatRepr(f))
		}
	}
	return val
}

func asciiJSON(b []byte) []byte {
	out := make([]byte, 0, len(b))
	for _, r := range string(b) {
		switch {
		case r < 0x7f:
			out = append(out, byte(r))
		case r > 0xffff:
			hi, lo := utf16.EncodeRune(r)
			out = fmt.Appendf(out, `\u%04x\u%04x`, hi, lo)
		default:
			out = fmt.Appendf(out, `\u%04x`, r)
		}
	}
	return out
}
