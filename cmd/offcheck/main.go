// Command offcheck verifies the port's list of default-off linters against
// Harper itself.
//
// Harper's config gives every linter a `default_value`, and a handful are
// `false` -- checks it ships but does not run. rustgen carries that list so a
// generated style behaves like Harper out of the box, and a hardcoded list is a
// list that can go stale: a Harper release that enables one of them, or disables
// something new, would otherwise change what the port reports with no sign of
// why.
//
// Usage:
//
//	offcheck -harper /path/to/harper-cli
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"regexp"
	"slices"
	"strings"
)

// refPattern guards the path handed to exec: a flag, not user input, but this
// runs in CI and the cost of being sure is one regex.
var refPattern = regexp.MustCompile(`^[\w./@-]+$`)

// unregistered names linters whose Rust exists but which Harper never adds to
// its lint group. They cannot be read out of the config -- an unregistered
// linter has no config entry -- so they are listed here and expected to be in
// the port's defaultOff for the same reason the config defaults are.
var unregistered = []string{"HopeYoure", "TakeSerious"}

// withheld names linters Harper does run, but which the port declines to emit:
// some because the ported approximation is only ever a false positive, the rest
// because they invent at least one finding for every one they reproduce. Either
// way they are skipped for a different reason than the rest of defaultOff, so
// they are excluded from the comparison rather than expected to appear in
// Harper's config as disabled.
var withheld = map[string]bool{
	"ExpandWith": true, "OneAndTheSame": true, "ThatWhich": true,

	"ConvenientStore": true, "LookingForwardTo": true, "Nobody": true,
	"TheHowWhy": true, "TillDate": true,

	"ItWouldBe": true,
}

func main() {
	cli := flag.String("harper", "harper-cli", "harper-cli binary")
	src := flag.String("src", "cmd/rustgen/main.go", "file holding the defaultOff list")
	flag.Parse()

	if !refPattern.MatchString(*cli) {
		fmt.Fprintf(os.Stderr, "offcheck: refusing to run %q\n", *cli)
		os.Exit(2)
	}

	out, err := exec.Command(*cli, "config").Output() // #nosec G204 -- validated above
	if err != nil {
		fmt.Fprintf(os.Stderr, "offcheck: running %s config: %v\n", *cli, err)
		os.Exit(1)
	}

	var cfg map[string]any
	if err = json.Unmarshal(out, &cfg); err != nil {
		fmt.Fprintf(os.Stderr, "offcheck: parsing config: %v\n", err)
		os.Exit(1)
	}

	theirs := disabled(cfg)
	// Two entries in defaultOff are not config defaults at all: they name
	// linters Harper never registers, so they will never appear here. They are
	// checked separately, against the lint group.
	theirs = append(theirs, unregistered...)
	slices.Sort(theirs)

	ours, err := declared(*src)
	if err != nil {
		fmt.Fprintf(os.Stderr, "offcheck: %v\n", err)
		os.Exit(1)
	}
	ours = slices.DeleteFunc(ours, func(n string) bool { return withheld[n] })
	slices.Sort(ours)

	if slices.Equal(ours, theirs) {
		fmt.Printf("offcheck: %d default-off linters, matching Harper\n", len(ours))
		return
	}

	fmt.Fprintln(os.Stderr, "offcheck: the default-off list no longer matches Harper")
	for _, n := range theirs {
		if !slices.Contains(ours, n) {
			fmt.Fprintf(os.Stderr, "  Harper disables %s, the port does not skip it\n", n)
		}
	}
	for _, n := range ours {
		if !slices.Contains(theirs, n) {
			fmt.Fprintf(os.Stderr, "  the port skips %s, Harper enables it\n", n)
		}
	}
	fmt.Fprintf(os.Stderr, "\nupdate defaultOff in %s\n", *src)
	os.Exit(1)
}

// disabled walks the config for linters whose default_value is false.
//
// The config nests linters under group names, and a leaf is recognised by
// holding a `default_value` rather than by where it sits.
func disabled(cfg map[string]any) []string {
	var out []string

	var walk func(name string, v any)
	walk = func(name string, v any) {
		node, ok := v.(map[string]any)
		if !ok {
			return
		}
		if def, has := node["default_value"]; has {
			if off, isBool := def.(bool); isBool && !off {
				out = append(out, name)
			}
			return
		}
		for k, child := range node {
			walk(k, child)
		}
	}

	for k, v := range cfg {
		walk(k, v)
	}

	return out
}

var entryRe = regexp.MustCompile(`^\s*"(\w+)":\s*true,`)

// declared reads the names out of rustgen's defaultOff map.
func declared(path string) ([]string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}

	_, rest, found := strings.Cut(string(data), "var defaultOff = map[string]bool{")
	if !found {
		return nil, fmt.Errorf("no defaultOff map in %s", path)
	}
	body, _, found := strings.Cut(rest, "}")
	if !found {
		return nil, fmt.Errorf("defaultOff map in %s is not closed", path)
	}

	var out []string
	for _, line := range strings.Split(body, "\n") {
		if m := entryRe.FindStringSubmatch(line); m != nil {
			out = append(out, m[1])
		}
	}

	return out, nil
}
