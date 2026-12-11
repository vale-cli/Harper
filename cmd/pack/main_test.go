package main

import (
	"archive/zip"
	"os"
	"path/filepath"
	"testing"
)

func TestPackShipsModules(t *testing.T) {
	root := t.TempDir()
	put := func(path, body string) {
		t.Helper()
		full := filepath.Join(root, path)
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	put("hand/A.yml", "hand")
	put("hand/lib/harper.tengo", "module")
	put("gen/A.yml", "generated")
	put("gen/B.yml", "generated")
	put("gen/lib/words.tengo", "words")

	hand, gen := filepath.Join(root, "hand"), filepath.Join(root, "gen")
	rules, err := collect(hand, gen)
	if err != nil {
		t.Fatal(err)
	}
	modules, err := collectModules(hand, gen)
	if err != nil {
		t.Fatal(err)
	}

	archive := filepath.Join(root, "Harper.zip")
	if err = write(archive, "Harper", rules, modules, ""); err != nil {
		t.Fatal(err)
	}

	z, err := zip.OpenReader(archive)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = z.Close() }()

	got := map[string]bool{}
	for _, f := range z.File {
		got[f.Name] = true
	}
	for _, want := range []string{
		"Harper/.vale.ini",
		"Harper/styles/Harper/A.yml",
		"Harper/styles/Harper/B.yml",
		"Harper/styles/Harper/lib/harper.tengo",
		"Harper/styles/Harper/lib/words.tengo",
	} {
		if !got[want] {
			t.Errorf("package lacks %s; has %v", want, got)
		}
	}

	// The hand-written rule wins over the generated one of its name.
	if rules["A.yml"] != filepath.Join(hand, "A.yml") {
		t.Errorf("A.yml comes from %s", rules["A.yml"])
	}
}
