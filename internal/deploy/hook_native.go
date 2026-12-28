package deploy

import (
	"bytes"
	"encoding/json"
	"fmt"
	"slices"
	"sort"
	"strconv"
	"strings"
	"unicode"
)

type hookConfig struct {
	target    string
	path      string
	container string
	named     bool
	events    map[string]string
	matcher   string
	settings  bool
	flat      func(event string) bool
}

const hookSidecarName = "apm-hooks.json"

const hookSourceKey = "_apm_source"

func (c hookConfig) sidecar() string {
	return c.path[:strings.LastIndexByte(c.path, '/')+1] + hookSidecarName
}

var hookConfigs = []hookConfig{
	{target: "antigravity", path: ".agents/hooks.json", container: "apm", named: true, matcher: "*",
		flat: func(event string) bool { return event != "PreToolUse" && event != "PostToolUse" }},
	{target: "claude", path: ".claude/settings.json", container: "hooks", settings: true, matcher: "*", events: map[string]string{
		"preToolUse": "PreToolUse", "postToolUse": "PostToolUse", "sessionStart": "SessionStart", "AgentStop": "Stop", "agentStop": "Stop",
	}},
	{target: "codex", path: ".codex/hooks.json", container: "hooks"},
}

func hookConfigOf(target string) (hookConfig, bool) {
	i := slices.IndexFunc(hookConfigs, func(c hookConfig) bool { return c.target == target })
	if i < 0 {
		return hookConfig{}, false
	}
	return hookConfigs[i], true
}

func HookConfigTarget(path string) (string, bool) {
	i := slices.IndexFunc(hookConfigs, func(c hookConfig) bool { return c.path == path })
	if i < 0 {
		return "", false
	}
	return hookConfigs[i].target, true
}

func HookFilePaths() []string {
	var paths []string
	for _, c := range hookConfigs {
		paths = append(paths, c.path, c.sidecar())
	}
	return paths
}

type HookEntry struct {
	Target string
	Config string
	DepKey string
	Source string
	Event  string
	File   string
	entry  *orderedObject

	rawIn         []string
	rawEvent, raw string
}

type HookCommand struct {
	Kind, Text string
}

const HookArguments = "args"

func (h HookEntry) Commands() []HookCommand {
	handlers := []*orderedObject{h.entry}
	if nested, ok := h.entry.vals["hooks"].([]any); ok {
		handlers = nil
		for _, item := range nested {
			if handler, ok := item.(*orderedObject); ok {
				handlers = append(handlers, handler)
			}
		}
	}
	var out []HookCommand
	for _, handler := range handlers {
		out = append(out, handlerCommands(handler)...)
	}
	return out
}

func handlerCommands(handler *orderedObject) []HookCommand {
	var out []HookCommand
	add := func(kind, text string) {
		if c := (HookCommand{kind, text}); strings.TrimSpace(text) != "" && !slices.Contains(out, c) {
			out = append(out, c)
		}
	}
	args, direct := stringsOf(handler.vals["args"])
	for _, key := range hookCommandKeys {
		command, _ := handler.vals[key].(string)
		if key == "command" && direct && command != "" {
			add(HookArguments, strings.Join(quotedWords(append([]string{command}, args...)), " "))
			continue
		}
		add("", command)
	}
	if len(out) == 0 {
		for _, key := range []string{"url", "tool", "prompt"} {
			if text, ok := handler.vals[key].(string); ok {
				add(key, text)
			}
		}
	}
	return out
}

func quotedWords(words []string) []string {
	out := make([]string, len(words))
	for i, word := range words {
		if out[i] = word; word == "" || strings.Contains(word, `"`) || strings.ContainsFunc(word, unicode.IsSpace) {
			out[i] = strconv.Quote(word)
		}
	}
	return out
}

var (
	hookCommandKeys    = []string{"command", "bash", "powershell", "windows", "linux", "osx", "commandWindows", "command_windows"}
	windowsCommandKeys = []string{"windows", "commandWindows", "command_windows"}
)

type hookEvent struct {
	in      []string
	name    string
	entries []any
}

func (c hookConfig) parseHookFile(data []byte) ([]hookEvent, error) {
	var valid json.RawMessage
	if err := json.Unmarshal(data, &valid); err != nil {
		return nil, fmt.Errorf("not valid JSON")
	}
	decoded, err := decodeOrderedJSON(data)
	if err != nil {
		return nil, fmt.Errorf("not valid JSON")
	}
	doc, ok := pythonNumbers(decoded, true).(*orderedObject)
	if !ok {
		return nil, fmt.Errorf("the top level is not an object")
	}
	if holdsOnlyEvents(doc) {
		return eventsIn(doc), nil
	}
	if hooks, ok := doc.vals["hooks"]; ok {
		events, ok := hooks.(*orderedObject)
		if !ok {
			return nil, fmt.Errorf("'hooks' is not an object")
		}
		return eventsIn(events, "hooks"), nil
	}
	var out []hookEvent
	for _, name := range doc.keys {
		if hook, ok := doc.vals[name].(*orderedObject); ok && c.named && hook.vals["enabled"] != false {
			out = append(out, eventsIn(hook, name)...)
		}
	}
	return out, nil
}

func eventsIn(events *orderedObject, in ...string) []hookEvent {
	var out []hookEvent
	for _, name := range events.keys {
		if entries, ok := events.vals[name].([]any); ok && len(entries) > 0 {
			out = append(out, hookEvent{in: in, name: name, entries: entries})
		}
	}
	return out
}

func (c hookConfig) native(event string, raw *orderedObject) []*orderedObject {
	nested, isNested := raw.vals["hooks"].([]any)
	matcher := raw.vals["matcher"]
	outer, inner := newOrderedObject(), withoutKeys(raw, "hooks", "matcher", hookSourceKey)
	var handlers []any
	if isNested {
		outer = inner
		for _, item := range nested {
			if handler, ok := item.(*orderedObject); ok {
				handlers = append(handlers, nativeHandler(handler))
			}
		}
	} else {
		handlers = []any{nativeHandler(inner)}
	}
	if c.flat != nil && c.flat(event) {
		out := make([]*orderedObject, len(handlers))
		for i, handler := range handlers {
			out[i] = handler.(*orderedObject)
		}
		return out
	}
	if matcher == nil || matcher == "" && c.matcher != "" {
		matcher = nil
		if c.matcher != "" {
			matcher = c.matcher
		}
	}
	if matcher != nil {
		outer.set("matcher", matcher)
	}
	if handlers == nil {
		handlers = []any{}
	}
	outer.set("hooks", handlers)
	return []*orderedObject{outer}
}

func nativeHandler(raw *orderedObject) *orderedObject {
	out := withoutKeys(raw, hookSourceKey)
	command, found := out.vals["command"]
	for _, key := range []string{"command", "bash", "powershell", "windows"} {
		if v, ok := out.vals[key]; ok && (command == nil || key == "command") {
			command, found = v, true
			out.remove(key)
		}
	}
	timeout := out.vals["timeoutSec"]
	out.remove("timeoutSec")
	if timeout == nil {
		timeout = out.vals["timeout"]
		out.remove("timeout")
	}
	if found && command != nil {
		out.remove("command")
		out.set("command", command)
	}
	if timeout != nil {
		out.remove("timeout")
		out.set("timeout", timeout)
	}
	return out
}

func withoutKeys(o *orderedObject, drop ...string) *orderedObject {
	out := newOrderedObject()
	for _, key := range o.keys {
		if !slices.Contains(drop, key) {
			out.set(key, o.vals[key])
		}
	}
	return out
}

func (c hookConfig) entriesOf(p Primitive, source string, data []byte, scripts *hookRewriter) ([]HookEntry, []string, error) {
	events, err := c.parseHookFile(data)
	if err != nil {
		return nil, nil, err
	}
	var out []HookEntry
	var unknown []string
	invalid := false
	var reserved []string
	for _, event := range events {
		if strings.HasPrefix(event.name, hookReservedPrefix) {
			reserved = append(reserved, event.name)
			continue
		}
		name, renamed := c.events[event.name]
		if !renamed {
			name = event.name
			if isCamelCase(name) {
				unknown = append(unknown, name)
			}
		}
		for _, item := range event.entries {
			raw, ok := item.(*orderedObject)
			if !ok {
				invalid = true
				continue
			}
			for _, entry := range c.native(name, scripts.entry(raw)) {
				out = append(out, HookEntry{Target: c.target, Config: c.path, DepKey: p.DepKey, Source: source,
					Event: name, File: hookFileName(p), entry: entry,
					rawIn: event.in, rawEvent: event.name, raw: canonicalJSON(raw)})
			}
		}
	}
	var warnings []string
	if len(reserved) > 0 {
		warnings = append(warnings, fmt.Sprintf("Hook events of %s not installed: %s. A name that starts with %s is one apm-go keeps for its own records; rename the event, then reinstall.",
			hookFileName(p), strings.Join(reserved, ", "), hookReservedPrefix))
	}
	if len(unknown) > 0 {
		sort.Strings(unknown)
		warnings = append(warnings, fmt.Sprintf("Hook events for target '%s' may not be recognized: %s. Target expects PascalCase (e.g. PreToolUse). Rename events to match the PascalCase convention, then reinstall.",
			c.target, strings.Join(unknown, ", ")))
	}
	switch {
	case invalid:
		warnings = append(warnings, fmt.Sprintf("Hook file %s has an entry that is not an object; skipped it for %s.", hookFileName(p), c.target))
	case len(out) == 0:
		warnings = append(warnings, fmt.Sprintf("Hook file %s contributed no entries to %s settings; skipped.", hookFileName(p), c.target))
	}
	return out, warnings, nil
}

func isCamelCase(name string) bool {
	return name != "" && name[0] >= 'a' && name[0] <= 'z' && strings.ContainsFunc(name, unicode.IsUpper)
}

func hookFileName(p Primitive) string {
	name := strings.ReplaceAll(p.origin(), "\\", "/")
	return name[strings.LastIndexByte(name, '/')+1:]
}

func uniqueHookEntries(entries []HookEntry) []HookEntry {
	seen := map[string]bool{}
	var out []HookEntry
	for _, h := range entries {
		key := h.Config + "\x00" + h.Source + "\x00" + h.Event + "\x00" + canonicalJSON(h.entry)
		if !seen[key] {
			seen[key] = true
			out = append(out, h)
		}
	}
	return out
}

func encodeHookFile(doc *orderedObject) ([]byte, error) {
	data, err := encodeOrderedJSON(doc)
	if err != nil {
		return nil, err
	}
	return append(bytes.Clone(asciiJSON(data)), '\n'), nil
}
