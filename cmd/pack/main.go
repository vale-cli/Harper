// Command pack assembles the Vale package.
//
// The style is written in two places: rules kept by hand under Harper/, and
// rules compiled from Harper's sources under generated/. A package holds one
// style directory, so this merges them -- with the hand-written rules taking
// precedence, since they exist because the generated version was wrong.
//
// The layout is what `vale sync` expects of a package:
//
//	Harper.zip
//	└── Harper/
//	    ├── .vale.ini
//	    └── styles/
//	        └── Harper/
//	            ├── *.yml
//	            └── lib/*.tengo
//
// Usage:
//
//	pack -hand Harper -generated generated -out dist
package main

import (
	"archive/zip"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

const valeINI = `StylesPath = styles
MinAlertLevel = suggestion

[*]
BasedOnStyles = Harper
`

func main() {
	hand := flag.String("hand", "Harper", "directory of hand-written rules")
	gen := flag.String("generated", "generated", "directory of generated rules")
	out := flag.String("out", "dist", "directory to write the package into")
	dict := flag.String("dict", "generated/harper.dict",
		"tagger dictionary to ship, if the rules name one")
	name := flag.String("name", "Harper", "package and style name")
	flag.Parse()

	rules, err := collect(*hand, *gen)
	if err != nil {
		fatal(err)
	}
	if len(rules) == 0 {
		fatal(fmt.Errorf("no rules found in %s or %s", *hand, *gen))
	}

	if err = os.MkdirAll(*out, 0o755); err != nil {
		fatal(err)
	}

	modules, err := collectModules(*hand, *gen)
	if err != nil {
		fatal(err)
	}

	archive := filepath.Join(*out, *name+".zip")
	if err = write(archive, *name, rules, modules, *dict); err != nil {
		fatal(err)
	}

	fmt.Printf("%s: %d rules, %d modules\n", archive, len(rules), len(modules))
}

// collect gathers every rule by name, hand-written winning over generated.
func collect(hand, gen string) (map[string]string, error) {
	rules := map[string]string{}

	// Generated first, so a hand-written rule of the same name replaces it.
	for _, dir := range []string{gen, hand} {
		matches, err := filepath.Glob(filepath.Join(dir, "*.yml"))
		if err != nil {
			return nil, err
		}
		for _, m := range matches {
			rules[filepath.Base(m)] = m
		}
	}

	return rules, nil
}

// collectModules gathers what the script rules import, from each side's lib.
func collectModules(hand, gen string) (map[string]string, error) {
	modules := map[string]string{}
	for _, dir := range []string{gen, hand} {
		matches, err := filepath.Glob(filepath.Join(dir, "lib", "*.tengo"))
		if err != nil {
			return nil, err
		}
		for _, m := range matches {
			modules["lib/"+filepath.Base(m)] = m
		}
	}
	return modules, nil
}

func write(archive, name string, rules, modules map[string]string, dict string) error {
	f, err := os.Create(archive)
	if err != nil {
		return err
	}
	defer f.Close()

	z := zip.NewWriter(f)
	defer z.Close()

	if err = add(z, filepath.Join(name, ".vale.ini"), strings.NewReader(valeINI)); err != nil {
		return err
	}

	// A tagger model is a dictionary asset, so it travels where Vale already
	// looks for one. Rules naming a model are useless without it.
	if dict != "" {
		if src, oerr := os.Open(dict); oerr == nil {
			dest := strings.Join(
				[]string{name, "styles", "config", "dictionaries", filepath.Base(dict)}, "/")
			err = add(z, dest, src)
			src.Close()
			if err != nil {
				return err
			}
		} else if !os.IsNotExist(oerr) {
			return oerr
		}
	}

	files := map[string]string{}
	for n, path := range rules {
		files[n] = path
	}
	for n, path := range modules {
		files[n] = path
	}

	names := make([]string, 0, len(files))
	for n := range files {
		names = append(names, n)
	}
	sort.Strings(names)

	for _, n := range names {
		src, oerr := os.Open(files[n])
		if oerr != nil {
			return oerr
		}

		// Paths use forward slashes: a zip is read on every platform, not
		// just the one that wrote it.
		dest := strings.Join([]string{name, "styles", name, n}, "/")
		if err = add(z, dest, src); err != nil {
			src.Close()
			return err
		}
		src.Close()
	}

	return nil
}

func add(z *zip.Writer, name string, r io.Reader) error {
	w, err := z.Create(name)
	if err != nil {
		return err
	}
	_, err = io.Copy(w, r)
	return err
}

func fatal(err error) {
	fmt.Fprintf(os.Stderr, "pack: %v\n", err)
	os.Exit(1)
}
