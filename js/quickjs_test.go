package js

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"runtime/debug"
	"sort"
	"strings"
	"testing"
	"time"
)

// TestQuickJS runs the QuickJS-ng test files in testdata/quickjs. Each
// top-level "test_xxx();" call becomes a subtest; files without such calls
// are run as a single test. Run with:
//
//	CGO_ENABLED=0 go test ./js/ -run TestQuickJS -v
var testCallRE = regexp.MustCompile(`(?m)^(test\w*)\(\);?[ \t]*(?://.*)?$`)
var moduleRE = regexp.MustCompile(`(?m)^\s*(import|export)\s`)

type qjsResult struct {
	file         string
	pass, fail   int
	failed       []string
	loadErr      string
	singleResult bool
}

func TestQuickJS(t *testing.T) {
	files, _ := filepath.Glob("testdata/quickjs/*.js")
	sort.Strings(files)
	var results []*qjsResult
	for _, f := range files {
		base := filepath.Base(f)
		if base == "assert.js" {
			continue
		}
		res := &qjsResult{file: base}
		results = append(results, res)
		t.Run(base, func(t *testing.T) { runQuickJSFile(t, f, res) })
	}
	var sb strings.Builder
	sb.WriteString("\nQuickJS test summary (per test function):\n")
	tp, tf := 0, 0
	for _, r := range results {
		fmt.Fprintf(&sb, "  %-34s pass %3d  fail %3d", r.file, r.pass, r.fail)
		if r.loadErr != "" {
			fmt.Fprintf(&sb, "  (load error: %s)", firstLine(r.loadErr))
		}
		if len(r.failed) > 0 {
			fmt.Fprintf(&sb, "  failed: %s", strings.Join(r.failed, ", "))
		}
		sb.WriteString("\n")
		tp += r.pass
		tf += r.fail
	}
	fmt.Fprintf(&sb, "  TOTAL pass %d fail %d\n", tp, tf)
	t.Log(sb.String())
	if os.Getenv("QJS_SUMMARY") != "" {
		os.WriteFile(os.Getenv("QJS_SUMMARY"), []byte(sb.String()), 0o644)
	}
}

func firstLine(s string) string {
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		return s[:i]
	}
	return s
}

func newTestRuntime(dir string) *Runtime {
	r := New()
	r.addSourcePositions()
	r.SetModuleLoader(func(spec, referrer string) (string, string, error) {
		p := spec
		if strings.HasPrefix(spec, "./") || strings.HasPrefix(spec, "../") {
			p = filepath.Join(filepath.Dir(referrer), spec)
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return "", "", err
		}
		return p, string(b), nil
	})
	r.RegisterModule("qjs:os", map[string]Value{"platform": StringValue(runtimeGOOS())})
	r.RegisterModule("qjs:std", map[string]Value{})
	g := r.global
	r.defineFunc(g, "gc", 0, func(r *Runtime, this Value, args []Value) Value {
		runtime.GC()
		return Undefined
	})
	print := func(r *Runtime, this Value, args []Value) Value {
		var parts []string
		for _, a := range args {
			parts = append(parts, r.safeToString(a))
		}
		fmt.Println(strings.Join(parts, " "))
		return Undefined
	}
	r.defineFunc(g, "print", 0, print)
	console := r.NewObject()
	r.defineFunc(console, "log", 0, print)
	r.setOwn(g, r.atoms.internGo("console"), objVal(console), propHidden)
	qjs := r.NewObject()
	r.defineFunc(qjs, "getStringKind", 1, func(r *Runtime, this Value, args []Value) Value {
		v := arg(args, 0)
		if v.k == KindString && v.str().sliced {
			return Int(1)
		}
		return Int(0)
	})
	r.setOwn(g, r.atoms.internGo("qjs"), objVal(qjs), propHidden)
	return r
}

func runtimeGOOS() string {
	switch runtime.GOOS {
	case "windows":
		return "win32"
	}
	return runtime.GOOS
}

// guardedRun runs f, converting Go panics (engine bugs) into errors and
// interrupting runaway scripts.
func guardedRun(r *Runtime, timeout time.Duration, f func() error) (err error) {
	timer := time.AfterFunc(timeout, func() { r.Interrupt("timeout") })
	defer timer.Stop()
	defer func() {
		if p := recover(); p != nil {
			st := string(debug.Stack())
			if gp, ok := p.(*GoPanic); ok {
				st = string(gp.Stack)
				p = gp.Value
			}
			lines := strings.Split(st, "\n")
			if len(lines) > 40 {
				lines = lines[:40]
			}
			err = fmt.Errorf("Go panic: %v\n%s", p, strings.Join(lines, "\n"))
		}
	}()
	return f()
}

func runQuickJSFile(t *testing.T, path string, res *qjsResult) {
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	src := string(b)
	var names []string
	src = testCallRE.ReplaceAllStringFunc(src, func(m string) string {
		sm := testCallRE.FindStringSubmatch(m)
		names = append(names, sm[1])
		return ""
	})
	if len(names) > 0 {
		src += "\nglobalThis.__qjs_tests = {" + strings.Join(names, ", ") + "};\n"
	}
	isModule := moduleRE.MatchString(src)
	r := newTestRuntime(filepath.Dir(path))
	r.SetMaxCallStackSize(1000)
	r.SetAutoRunJobs(false)
	err = guardedRun(r, 60*time.Second, func() error {
		var err error
		if isModule {
			_, err = r.RunModule(path, src)
		} else {
			_, err = r.RunScript(path, src)
		}
		if err == nil {
			err = r.RunJobs()
		}
		return err
	})
	if len(names) == 0 {
		if err != nil {
			res.fail++
			res.failed = append(res.failed, "<file>")
			t.Errorf("%s: %v", filepath.Base(path), err)
		} else {
			res.pass++
		}
		return
	}
	if err != nil {
		res.loadErr = err.Error()
		res.fail += len(names)
		res.failed = append(res.failed, "<load>")
		t.Errorf("load %s: %v", filepath.Base(path), err)
		return
	}
	for _, name := range names {
		name := name
		ok := t.Run(name, func(t *testing.T) {
			err := guardedRun(r, 60*time.Second, func() error {
				_, err := r.RunScript("<test>", "__qjs_tests."+name+"()")
				if err == nil {
					err = r.RunJobs()
				}
				return err
			})
			r.ClearInterrupt()
			if err != nil {
				t.Errorf("%v", err)
			}
		})
		if ok {
			res.pass++
		} else {
			res.fail++
			res.failed = append(res.failed, name)
		}
	}
}
