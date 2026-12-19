// Command sjs runs JavaScript files with the scout/js engine, or starts a
// simple REPL when no file is given.
package main

import (
	"bufio"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/adrianliechti/scout/js"
)

func main() {
	module := flag.Bool("m", false, "run the file as an ES module")
	dis := flag.Bool("d", false, "print bytecode disassembly")
	flag.Parse()
	r := js.New()
	js.InstallConsole(r)
	r.SetModuleLoader(func(spec, referrer string) (string, string, error) {
		p := spec
		if !filepath.IsAbs(spec) {
			p = filepath.Join(filepath.Dir(referrer), spec)
		}
		b, err := os.ReadFile(p)
		return p, string(b), err
	})
	if *dis {
		js.SetDisassemble(true)
	}
	if flag.NArg() == 0 {
		repl(r)
		return
	}
	name := flag.Arg(0)
	b, err := os.ReadFile(name)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	src := string(b)
	if *module || strings.HasSuffix(name, ".mjs") {
		_, err = r.RunModule(name, src)
	} else {
		_, err = r.RunScript(name, src)
	}
	if err == nil {
		err = r.RunJobs()
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func repl(r *js.Runtime) {
	sc := bufio.NewScanner(os.Stdin)
	fmt.Print("> ")
	for sc.Scan() {
		line := sc.Text()
		v, err := r.Eval("<repl>", line)
		if err == nil {
			err = r.RunJobs()
		}
		if err != nil {
			fmt.Println(err)
		} else {
			fmt.Println(js.Inspect(r, v))
		}
		fmt.Print("> ")
	}
}
