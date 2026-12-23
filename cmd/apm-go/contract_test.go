package main

import (
	"bufio"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/apm-go/apm/internal/ux"
)

const contractDir = "testdata/contract"

var contractSections = []string{"exit", "stdout", "stderr", "tree", "terminal-exit", "terminal-screen", "terminal-streams", "terminal-tree"}

type contractRecord struct {
	basis        []string
	known        *knownIssue
	undecided    string
	breaks       []string
	warningsOnly bool
	exit2        string
	keepsCopies  string
	anyOrder     []string
	orderBasis   string
	want, got    map[string]string
	files        map[string]string
}

var sectionHeader = regexp.MustCompile(`^-- ((got-)?([a-z-]+)|file (\S+)) --\n$`)

func parseContractRecord(text string) (*contractRecord, error) {
	r := &contractRecord{want: map[string]string{}, got: map[string]string{}, files: map[string]string{}}
	var into map[string]string
	section := ""
	for line := range strings.Lines(text) {
		if m := sectionHeader.FindStringSubmatch(line); m != nil {
			switch {
			case m[4] != "":
				into, section = r.files, m[4]
			case !slices.Contains(contractSections, m[3]):
				return nil, fmt.Errorf("unknown section %q", line)
			case m[2] != "":
				into, section = r.got, m[3]
			default:
				into, section = r.want, m[3]
			}
			if _, dup := into[section]; dup {
				return nil, fmt.Errorf("section %q given twice", line)
			}
			into[section] = ""
			continue
		}
		if into != nil {
			into[section] += strings.TrimSuffix(line, "{EOF}\n")
			continue
		}
		if err := r.header(strings.TrimRight(line, "\n")); err != nil {
			return nil, err
		}
	}
	return r, r.check()
}

func (r *contractRecord) header(line string) error {
	key, value, ok := strings.Cut(line, ": ")
	if !ok {
		return fmt.Errorf("header line %q", line)
	}
	switch key {
	case "basis":
		r.basis = append(r.basis, value)
	case "known":
		if value == "" {
			return errors.New("known needs an id")
		}
		r.known = &knownIssue{id: strings.Join(strings.Fields(value), " and ")}
	case "undecided":
		r.undecided = value
	case "issue":
		if r.known == nil {
			return errors.New("issue needs a known line above it")
		}
		n, err := strconv.Atoi(value)
		if err != nil {
			return err
		}
		r.known.issue = n
	case "breaks":
		r.breaks = strings.Fields(value)
	case "warnings-only":
		r.warningsOnly = value == "yes"
	case "exit-2":
		r.exit2 = value
	case "keeps-copies":
		r.keepsCopies = value
	case "any-order":
		r.anyOrder = strings.Split(value, ", ")
	case "any-order-basis":
		r.orderBasis = value
	default:
		return fmt.Errorf("unknown header %q", key)
	}
	return nil
}

func (r *contractRecord) check() error {
	switch {
	case r.known != nil && r.undecided != "":
		return errors.New("known and undecided exclude each other")
	case r.undecided != "" && len(r.want) > 0:
		return errors.New("an undecided scenario has no want")
	case r.undecided != "" && len(r.got) == 0:
		return errors.New("an undecided scenario needs got")
	case r.undecided == "" && len(r.basis) == 0:
		return errors.New("want needs a basis")
	case r.known != nil && len(r.got) == 0:
		return errors.New("known needs got")
	case r.known == nil && r.undecided == "" && len(r.got) > 0:
		return errors.New("got needs known or undecided")
	case r.known == nil && r.undecided == "" && len(r.breaks) > 0:
		return errors.New("only a known or undecided scenario may break a rule")
	case (len(r.anyOrder) > 0) != (r.orderBasis != ""):
		return errors.New("any-order and any-order-basis need each other")
	}
	if len(r.anyOrder) > 0 {
		if _, n := tableRows(strings.SplitAfter(r.want["stdout"], "\n"), r.anyOrder); n < 2 {
			return fmt.Errorf("any-order needs two or more rows of one table in the wanted stdout, one row for each of %q", r.anyOrder)
		}
	}
	for section, got := range r.got {
		if want, ok := r.want[section]; ok && want == got {
			return fmt.Errorf("got-%s equals want", section)
		}
	}
	return nil
}

func (r *contractRecord) current() map[string]string {
	out := maps.Clone(r.want)
	maps.Copy(out, r.got)
	return out
}

func (r *contractRecord) verdict(actual map[string]string) error {
	diff := r.diff(r.current(), actual)
	if r.undecided != "" {
		if diff != "" {
			return fmt.Errorf("%s 還沒有判定，輸出卻變了；先判定該有的輸出，再改這個情境\n%s", r.undecided, diff)
		}
		return nil
	}
	if v := r.known.verdict(r.diff(r.want, actual) == "", diff == "", "輸出和情境檔不同\n"+diff); v != "" {
		return errors.New(v)
	}
	return nil
}

func (r *contractRecord) diff(expected, actual map[string]string) string {
	if len(r.anyOrder) > 0 {
		actual = maps.Clone(actual)
		actual["stdout"] = rowsInOrderOf(expected["stdout"], actual["stdout"], r.anyOrder)
	}
	return diffSections(expected, actual)
}

func rowsInOrderOf(expected, actual string, names []string) string {
	want, got := strings.SplitAfter(expected, "\n"), strings.SplitAfter(actual, "\n")
	start, n := tableRows(want, names)
	if n == 0 || len(got) < start+n {
		return actual
	}
	rows := want[start : start+n]
	if !slices.Equal(slices.Sorted(slices.Values(rows)), slices.Sorted(slices.Values(got[start:start+n]))) {
		return actual
	}
	return strings.Join(slices.Concat(got[:start], rows, got[start+n:]), "")
}

func tableRows(lines, names []string) (start, n int) {
	var at []int
	for _, name := range names {
		i := slices.IndexFunc(lines, func(line string) bool { return strings.HasPrefix(line, "│ "+name+" ") })
		if i < 0 {
			return 0, 0
		}
		at = append(at, i)
	}
	slices.Sort(at)
	if len(slices.Compact(slices.Clone(at))) != len(names) || at[len(at)-1]-at[0] != len(names)-1 {
		return 0, 0
	}
	return at[0], len(names)
}

func diffSections(want, actual map[string]string) string {
	var b strings.Builder
	for _, name := range contractSections {
		w, inWant := want[name]
		a, inActual := actual[name]
		switch {
		case inWant && !inActual:
			fmt.Fprintf(&b, "-- %s -- 沒有這次的結果\n", name)
		case !inWant && inActual:
			fmt.Fprintf(&b, "-- %s -- 情境檔沒有這一段，這次是：\n%s", name, a)
		case w != a:
			fmt.Fprintf(&b, "-- %s --（- 預期，+ 實際）\n%s", name, diffLines(w, a))
		}
	}
	return b.String()
}

func diffLines(want, actual string) string {
	w, a := strings.SplitAfter(want, "\n"), strings.SplitAfter(actual, "\n")
	common := make([][]int, len(w)+1)
	for i := range common {
		common[i] = make([]int, len(a)+1)
	}
	for i := len(w) - 1; i >= 0; i-- {
		for j := len(a) - 1; j >= 0; j-- {
			if w[i] == a[j] {
				common[i][j] = common[i+1][j+1] + 1
			} else {
				common[i][j] = max(common[i+1][j], common[i][j+1])
			}
		}
	}
	var b strings.Builder
	for i, j := 0, 0; i < len(w) || j < len(a); {
		switch {
		case i < len(w) && j < len(a) && w[i] == a[j]:
			i, j = i+1, j+1
		case i < len(w) && (j == len(a) || common[i+1][j] >= common[i][j+1]):
			fmt.Fprintf(&b, "- %q\n", w[i])
			i++
		default:
			fmt.Fprintf(&b, "+ %q\n", a[j])
			j++
		}
	}
	return b.String()
}

func (r *contractRecord) resolve(boxOf func(string) *contractBox, sections map[string]string) (map[string]string, error) {
	out := map[string]string{}
	for name, text := range sections {
		b := boxOf(name)
		var lines strings.Builder
		for line := range strings.Lines(text) {
			if rest, ok := strings.CutPrefix(line, "{windows}"); ok {
				if runtime.GOOS != "windows" {
					continue
				}
				line = rest
			} else if rest, ok := strings.CutPrefix(line, "{unix}"); ok {
				if runtime.GOOS == "windows" {
					continue
				}
				line = rest
			}
			lines.WriteString(line)
		}
		if strings.HasSuffix(name, "tree") {
			var tree strings.Builder
			for line := range strings.Lines(lines.String()) {
				path, mark, _ := strings.Cut(strings.TrimRight(line, "\n"), " ")
				if mark == "{file}" {
					content, ok := r.files[path]
					if !ok {
						return nil, fmt.Errorf("tree names {file} for %s, but there is no section for it", path)
					}
					line = path + " " + b.fileMark([]byte(b.expand(content))) + "\n"
				}
				tree.WriteString(line)
			}
			out[name] = tree.String()
			continue
		}
		out[name] = b.expand(lines.String())
	}
	return out, nil
}

func (r *contractRecord) resolved(boxOf func(string) *contractBox) (*contractRecord, error) {
	out := *r
	var errs [2]error
	out.want, errs[0] = r.resolve(boxOf, r.want)
	out.got, errs[1] = r.resolve(boxOf, r.got)
	return &out, errors.Join(errs[0], errs[1])
}

type contractObservation struct {
	argv         []string
	result       contractResult
	before       map[string]bool
	after        map[string]bool
	warningsOnly bool
	exit2        string
	keepsCopies  string
}

var (
	errorLine  = regexp.MustCompile(`(?m)^[| ]* x `)
	usageBlock = regexp.MustCompile(`(?s)\AUsage: .*\nTry '.*' for help\.\n\nError: .*\n\z`)
)

func (r *contractRecord) wantBreaks(argv []string) map[string]string {
	exit, _ := strconv.Atoi(strings.TrimSpace(r.want["exit"]))
	return brokenRules(contractObservation{
		argv: argv, warningsOnly: r.warningsOnly, exit2: r.exit2,
		result: contractResult{exit: exit, stdout: r.want["stdout"], stderr: r.want["stderr"]},
	})
}

func isUsageOutput(r contractResult) bool {
	return r.stdout == "" && (usageBlock.MatchString(r.stderr) || strings.Contains(r.stderr, "Usage:\n"))
}

func brokenRules(o contractObservation) map[string]string {
	broken := map[string]string{}
	r := o.result
	printed := r.stdout + r.stderr + r.screen
	failed := errorLine.FindString(ansiMarkup.ReplaceAllString(printed, ""))
	for _, e := range r.events {
		if e.Kind == ux.OutputError {
			failed = e.Text
		}
	}
	if r.exit == 0 && failed != "" {
		broken["1"] = fmt.Sprintf("結束碼 0，卻有錯誤行 %q", failed)
	}
	if r.exit == 2 && o.exit2 == "" && r.screen == "" && !isUsageOutput(r) {
		broken["2"] = "結束碼 2，卻不是用法錯誤，情境檔也沒有 exit-2 依據"
	}
	if o.warningsOnly && failed != "" {
		broken["3"] = fmt.Sprintf("只有警告的情境印了錯誤行 %q", failed)
	}
	stream := "stdout"
	if slices.Contains(o.argv, "pack") && slices.Contains(o.argv, "--json") {
		stream = "stderr"
	}
	for _, e := range r.events {
		if e.Stream != stream {
			broken["4"] = fmt.Sprintf("%s 的輸出寫到 %s，應該在 %s：%q", e.Kind, e.Stream, stream, e.Text)
		}
	}
	if r.exit != 0 && o.keepsCopies == "" {
		for _, dir := range slices.Sorted(maps.Keys(o.after)) {
			if !o.before[dir] {
				broken["5"] = "失敗後留下本輪新建的 " + dir
			}
		}
		for _, dir := range slices.Sorted(maps.Keys(o.before)) {
			if !o.after[dir] {
				broken["5"] = "失敗後刪掉執行前就有的 " + dir
			}
		}
	}
	return broken
}

var ansiMarkup = regexp.MustCompile(`\[(/|#[0-9a-f]{6}( bold)?|bold)\]`)

func checkRules(declared []string, broken map[string]string) error {
	var errs []error
	for _, rule := range slices.Sorted(maps.Keys(broken)) {
		if !slices.Contains(declared, rule) {
			errs = append(errs, fmt.Errorf("違反全體規則 %s：%s", rule, broken[rule]))
		}
	}
	for _, rule := range declared {
		if _, ok := broken[rule]; !ok {
			errs = append(errs, fmt.Errorf("情境檔寫了 breaks: %s，這次卻沒有違反", rule))
		}
	}
	return errors.Join(errs...)
}

func checkEvents(r contractResult) error {
	for _, e := range r.events {
		captured := map[string]string{"stdout": r.stdout, "stderr": r.stderr}[e.Stream]
		if !strings.Contains(captured, e.Text+"\n") {
			return fmt.Errorf("掛鉤記錄 %s 寫到 %s，擷取到的 %s 卻沒有這一行：%q", e.Kind, e.Stream, e.Stream, e.Text)
		}
	}
	return nil
}

func streamLines(events []ux.OutputEvent) string {
	var b strings.Builder
	for _, e := range events {
		for line := range strings.Lines(e.Text + "\n") {
			fmt.Fprintf(&b, "%s %s |%s", e.Stream, e.Kind, line)
		}
	}
	return b.String()
}

func (s contractScenario) observe(t *testing.T, terminal bool) (*contractBox, contractObservation, string) {
	t.Helper()
	b := newContractBox(t)
	if s.setup != nil {
		s.setup(b)
	}
	run := contractRun{argv: s.argv, cd: s.cd, env: s.env, standin: s.standin, nogit: s.nogit}
	o := contractObservation{argv: s.argv, before: b.localCopies()}
	if terminal {
		run.env = append(slices.Clone(run.env), s.terminal.env...)
		o.result = b.terminal(run, s.terminal.script)
	} else {
		o.result = b.pipe(run)
	}
	o.after = b.localCopies()
	return b, o, b.tree()
}

func contractRecordPath(id string) string {
	return filepath.Join(contractDir, filepath.FromSlash(id)+".txt")
}

func TestContract(t *testing.T) {
	for _, id := range slices.Sorted(maps.Keys(contractScenarios)) {
		s := contractScenarios[id]
		t.Run(id, func(t *testing.T) {
			t.Parallel()
			runs := []bool{false}
			if s.terminal != nil {
				runs = append(runs, true)
			}
			actual := map[string]string{}
			broken := map[string]string{}
			boxes := map[bool]*contractBox{}
			boxOf := func(section string) *contractBox { return boxes[strings.HasPrefix(section, "terminal-")] }
			template := map[string]string{}
			record, err := loadContractRecord(id)
			for _, terminal := range runs {
				b, o, tree := s.observe(t, terminal)
				if err == nil {
					o.warningsOnly, o.exit2, o.keepsCopies = record.warningsOnly, record.exit2, record.keepsCopies
				}
				boxes[terminal] = b
				prefix := ""
				if terminal {
					prefix = "terminal-"
					actual[prefix+"screen"] = maskVarying(o.result.screen)
					actual[prefix+"streams"] = maskVarying(streamLines(o.result.events))
				} else {
					actual["stdout"], actual["stderr"] = maskVarying(o.result.stdout), maskVarying(o.result.stderr)
					if err := checkEvents(o.result); err != nil {
						t.Error(err)
					}
				}
				actual[prefix+"exit"] = strconv.Itoa(o.result.exit) + "\n"
				actual[prefix+"tree"] = tree
				for name, text := range actual {
					if _, ok := template[name]; ok {
						continue
					}
					if !strings.HasSuffix(name, "tree") {
						text = boxOf(name).template(text)
					}
					template[name] = text
				}
				maps.Copy(broken, brokenRules(o))
			}
			dumpContract(t, id, template)
			if err != nil {
				t.Fatal(err)
			}
			resolved, err := record.resolved(boxOf)
			if err != nil {
				t.Fatal(err)
			}
			if err := resolved.verdict(actual); err != nil {
				t.Error(err)
			}
			if err := checkRules(record.breaks, broken); err != nil {
				t.Error(err)
			}
			if len(resolved.want) > 0 {
				if err := checkRules(nil, resolved.wantBreaks(s.argv)); err != nil {
					t.Errorf("want 本身%v", err)
				}
			}
		})
	}
}

func loadContractRecord(id string) (*contractRecord, error) {
	data, err := os.ReadFile(contractRecordPath(id))
	if err != nil {
		return nil, err
	}
	r, err := parseContractRecord(string(data))
	if err != nil {
		return nil, fmt.Errorf("%s: %w", id, err)
	}
	return r, nil
}

func dumpContract(t *testing.T, id string, sections map[string]string) {
	t.Helper()
	dir := os.Getenv("APM_CONTRACT_DUMP")
	if dir == "" {
		return
	}
	var b strings.Builder
	for _, name := range contractSections {
		text, ok := sections[name]
		if !ok {
			continue
		}
		if text != "" && !strings.HasSuffix(text, "\n") {
			text += "{EOF}\n"
		}
		fmt.Fprintf(&b, "-- %s --\n%s", name, strings.ReplaceAll(text, "\r", "{CR}"))
	}
	path := filepath.Join(dir, filepath.FromSlash(id)+".txt")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(b.String()), 0o644); err != nil {
		t.Fatal(err)
	}
}

func contractManifest(t *testing.T) (survey, added []string) {
	t.Helper()
	f, err := os.Open(filepath.Join(contractDir, "scenarios.txt"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	for sc := bufio.NewScanner(f); sc.Scan(); {
		group, id, _ := strings.Cut(sc.Text(), " ")
		switch group {
		case "survey":
			survey = append(survey, id)
		case "added":
			added = append(added, id)
		default:
			t.Fatalf("scenarios.txt: %q", sc.Text())
		}
	}
	return survey, added
}

func TestContractManifest(t *testing.T) {
	survey, added := contractManifest(t)
	if len(survey) != 247 {
		t.Errorf("scenarios.txt lists %d survey scenarios, want 247", len(survey))
	}
	listed := map[string]bool{}
	for _, id := range append(survey, added...) {
		if listed[id] {
			t.Errorf("%s is listed twice", id)
		}
		listed[id] = true
		if _, ok := contractScenarios[id]; !ok {
			t.Errorf("%s has no test", id)
		}
		if _, err := os.Stat(contractRecordPath(id)); err != nil {
			t.Errorf("%s has no record: %v", id, err)
		}
	}
	for id := range contractScenarios {
		if !listed[id] {
			t.Errorf("%s is not in scenarios.txt", id)
		}
	}
	err := filepath.WalkDir(contractDir, func(p string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() || filepath.Dir(p) == filepath.FromSlash(contractDir) {
			return err
		}
		rel, err := filepath.Rel(contractDir, p)
		if err != nil {
			return err
		}
		if id := strings.TrimSuffix(filepath.ToSlash(rel), ".txt"); !listed[id] {
			t.Errorf("%s is a record of no listed scenario", p)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}
