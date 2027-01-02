package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// What the archive is made of may be passed on, and every
// part is named with its own words.
func TestEveryPartMayBePassedOn(t *testing.T) {
	var b strings.Builder
	if err := schreib(&b, []string{"..", "."}); err != nil {
		t.Fatal(err)
	}
	for _, s := range []string{"\nGo go1.", "filippo.io/age v", "gopkg.in/yaml.v3 v", "github.com/emersion/go-imap v", "(BSD)", "(MIT)"} {
		if !strings.Contains(b.String(), s) {
			t.Errorf("without %q", s)
		}
	}
	if strings.Contains(b.String(), "\n"+unsere) {
		t.Error("its own parts are not somebody else's")
	}
}

func TestWhatAsksForMoreStopsTheBuild(t *testing.T) {
	const mit = "Permission is hereby granted, free of charge, to any person"
	for _, x := range []struct{ name, text, art string }{
		{"LICENSE", mit, "MIT"},
		{"LICENSE.md", "Apache License\n   Version 2.0, January 2004", "Apache-2.0"},
		{"COPYING", "GNU GENERAL PUBLIC LICENSE Version 3", ""},
		{"LICENSE", "GNU Lesser General Public License. " + mit, ""},
		{"LICENSE", "Mozilla Public License Version 2.0", ""},
		{"LICENSE", "All rights reserved.", ""},
		{"README", mit, ""},
	} {
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, x.name), []byte(x.text), 0o644); err != nil {
			t.Fatal(err)
		}
		if art, _, err := lizenz(dir); art != x.art || (err != nil) != (x.art == "") {
			t.Errorf("%s %q: %q %v", x.name, x.text, art, err)
		}
	}
}
