package build

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"reflect"
	"slices"
	"strings"

	"github.com/apm-go/apm/internal/rootfs"
)

type ExistingOutput struct {
	Reason  string
	Lost    []string
	Removed []string

	raw    []byte
	exists bool
}

func (o ExistingOutput) Same(raw []byte, exists bool) bool {
	return exists == o.exists && bytes.Equal(raw, o.raw)
}

func JudgeExistingOutput(path string, newDoc any) ExistingOutput {
	raw, err := os.ReadFile(path)
	if rootfs.IsAbsent(err) {
		return ExistingOutput{}
	}
	if err != nil {
		return ExistingOutput{Reason: "it cannot be read: " + err.Error()}
	}
	judged := judgeExisting(raw, newDoc)
	judged.raw, judged.exists = raw, true
	return judged
}

func judgeExisting(raw []byte, newDoc any) ExistingOutput {
	raw = bytes.TrimPrefix(raw, []byte("\ufeff"))
	if len(bytes.TrimSpace(raw)) == 0 {
		return ExistingOutput{}
	}
	var old map[string]any
	if err := json.Unmarshal(raw, &old); err != nil || old == nil {
		return ExistingOutput{Reason: "it is not a JSON object"}
	}

	next := reencode(newDoc)
	c := comparison{ownFormat: inOwnFormat(raw, reflect.TypeOf(newDoc))}
	if name, wanted := old["name"], next["name"]; name != wanted {
		c.lost = append(c.lost, fmt.Sprintf("name %s", compactJSON(name)))
	}
	c.object("", old, next, reflect.TypeOf(newDoc))
	if len(c.lost) == 0 {
		return ExistingOutput{Removed: c.removed}
	}
	return ExistingOutput{Reason: "it has content that apm.yml does not have, which would be lost", Lost: c.lost}
}

type comparison struct {
	ownFormat bool
	lost      []string
	removed   []string
}

func (c *comparison) object(at string, old any, next map[string]any, t reflect.Type) {
	fields, ok := old.(map[string]any)
	if !ok {
		c.lose(at)
		return
	}
	known := jsonFields(t)
	for _, key := range sortedKeys(fields) {
		value, path := fields[key], strings.TrimPrefix(at+"."+key, ".")
		field, isKnown := known[key]
		newValue, stays := next[key]
		switch {
		case !isKnown:
			c.lose(path)
		case key == "source":
			c.source(path, value, newValue)
		case field.Kind() == reflect.Slice && field.Elem().Kind() == reflect.Struct:
			c.plugins(path, value, newValue, field.Elem())
		case !stays:
			if !c.ownFormat {
				c.lose(path)
			}
		case field.Kind() == reflect.Struct:
			nested, _ := newValue.(map[string]any)
			c.object(path, value, nested, field)
		case field.Kind() == reflect.Map && !c.ownFormat:
			c.freeObject(path, value, newValue)
		}
	}
}

func (c *comparison) freeObject(at string, old, next any) {
	fields, ok := old.(map[string]any)
	if !ok {
		return
	}
	kept, _ := next.(map[string]any)
	for _, key := range sortedKeys(fields) {
		if _, stays := kept[key]; !stays {
			c.lose(at + "." + key)
		}
	}
}

func (c *comparison) source(at string, value, next any) {
	fields, ok := value.(map[string]any)
	if !ok {
		return
	}
	remote, local := jsonFields(reflect.TypeFor[RemoteSource]()), jsonFields(reflect.TypeFor[CodexLocalSource]())
	kept, _ := next.(map[string]any)
	for _, key := range sortedKeys(fields) {
		_, stays := kept[key]
		if remote[key] == nil && local[key] == nil || !stays && !c.ownFormat {
			c.lose(at + "." + key)
		}
	}
}

func (c *comparison) plugins(at string, old, next any, t reflect.Type) {
	entries, ok := old.([]any)
	if !ok {
		c.lose(at)
		return
	}
	kept := map[string]map[string]any{}
	planned, _ := next.([]any)
	for _, entry := range planned {
		if plugin, ok := entry.(map[string]any); ok {
			if name, ok := plugin["name"].(string); ok {
				kept[name] = plugin
			}
		}
	}
	for i, entry := range entries {
		plugin, _ := entry.(map[string]any)
		name, named := plugin["name"].(string)
		path := at + "." + name
		if !named {
			path = fmt.Sprintf("%s[%d]", at, i)
		}
		replacement, stays := kept[name]
		switch {
		case stays && named:
			c.object(path, plugin, replacement, t)
		case c.ownFormat && named:
			c.removed = append(c.removed, name)
		default:
			c.lose(path)
		}
	}
}

func (c *comparison) lose(path string) { c.lost = append(c.lost, path) }

func jsonFields(t reflect.Type) map[string]reflect.Type {
	fields := map[string]reflect.Type{}
	for i := range t.NumField() {
		name, _, _ := strings.Cut(t.Field(i).Tag.Get("json"), ",")
		fields[name] = t.Field(i).Type
	}
	return fields
}

func sortedKeys(m map[string]any) []string {
	keys := make([]string, 0, len(m))
	for key := range m {
		keys = append(keys, key)
	}
	slices.Sort(keys)
	return keys
}

func compactJSON(v any) string {
	b, err := json.Marshal(v)
	if err != nil {
		return fmt.Sprint(v)
	}
	return string(b)
}

func inOwnFormat(raw []byte, t reflect.Type) bool {
	doc := reflect.New(t)
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	if err := dec.Decode(doc.Interface()); err != nil {
		return false
	}
	plugins := doc.Elem().FieldByName("Plugins")
	for i := range plugins.Len() {
		source := plugins.Index(i).FieldByName("Source")
		fields, ok := source.Interface().(map[string]any)
		if !ok {
			continue
		}
		var typed any = &RemoteSource{}
		if fields["source"] == "local" {
			typed = &CodexLocalSource{}
		}
		if json.Unmarshal([]byte(compactJSON(fields)), typed) != nil {
			return false
		}
		source.Set(reflect.ValueOf(typed))
	}
	encoded, err := marshalOutput(doc.Elem().Interface())
	return err == nil && bytes.Equal(encoded, bytes.ReplaceAll(raw, []byte("\r\n"), []byte("\n")))
}
