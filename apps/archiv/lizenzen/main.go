// lizenzen writes the licenses of the parts a program is made of, as they ask
// for: what is really linked, asked of Go, never a list kept by hand
// (homes-android#495; the same file as homes' scripts/lizenzen). Usage:
// go run ./lizenzen <folder> <package> [<folder> <package> …]
package main

import (
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

// unsere are the household's own projects, under the license this program has itself.
const unsere = "github.com/mdopp/"

type teil struct{ name, version, dir string }

func main() {
	if err := schreib(os.Stdout, os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "lizenzen:", err)
		os.Exit(1)
	}
}

func schreib(w io.Writer, args []string) error {
	if len(args) == 0 || len(args)%2 != 0 {
		return fmt.Errorf("a folder and a package each")
	}
	var alle []teil
	for i := 0; i < len(args); i += 2 {
		t, err := teile(args[i], args[i+1])
		if err != nil {
			return err
		}
		alle = append(alle, t...)
	}
	slices.SortFunc(alle, func(a, b teil) int { return strings.Compare(a.name+" "+a.version, b.name+" "+b.version) })
	fmt.Fprintln(w, "This program contains the work of others. Their licenses:")
	for _, t := range slices.Compact(alle) {
		art, text, err := lizenz(t.dir)
		if err != nil {
			return fmt.Errorf("%s %s: %w", t.name, t.version, err)
		}
		fmt.Fprintf(w, "\n%s\n%s %s (%s)\n\n%s\n", strings.Repeat("=", 72), t.name, t.version, art, strings.TrimSpace(text))
	}
	return nil
}

// teile are the modules of others linked into pkg, and Go itself.
func teile(dir, pkg string) ([]teil, error) {
	frag := func(was ...string) (string, error) {
		c := exec.Command("go", was...)
		c.Dir, c.Stderr = dir, os.Stderr
		b, err := c.Output()
		return strings.TrimSpace(string(b)), err
	}
	goroot, err := frag("env", "GOROOT")
	if err != nil {
		return nil, err
	}
	version, err := frag("env", "GOVERSION")
	if err != nil {
		return nil, err
	}
	liste, err := frag("list", "-deps", "-f", "{{with .Module}}{{.Path}}\t{{.Version}}\t{{.Dir}}{{end}}", pkg)
	if err != nil {
		return nil, err
	}
	out := []teil{{"Go", version, goroot}}
	for z := range strings.Lines(liste) {
		f := strings.Split(strings.TrimSpace(z), "\t")
		if len(f) == 3 && !strings.HasPrefix(f[0], unsere) {
			out = append(out, teil{f[0], f[1], f[2]})
		}
	}
	return out, nil
}

// lizenz is what is in dir's license files, and which kind. One that is
// missing, unknown or asks for more than being named stops the build: then a
// person decides.
func lizenz(dir string) (art, text string, err error) {
	da, err := os.ReadDir(dir)
	if err != nil {
		return "", "", err
	}
	for _, d := range da {
		if !d.Type().IsRegular() || !datei.MatchString(d.Name()) {
			continue
		}
		b, err := os.ReadFile(filepath.Join(dir, d.Name()))
		if err != nil {
			return "", "", err
		}
		text += strings.TrimSpace(string(b)) + "\n\n"
	}
	if art = welche(text); art == "" {
		return "", "", fmt.Errorf("no license this project may simply name (%d characters read)", len(text))
	}
	return art, text, nil
}

var datei = regexp.MustCompile(`(?i)^(licen[sc]e|copying|notice|patents)([.-].*)?$`)

func welche(text string) string {
	t := strings.ToLower(strings.Join(strings.Fields(text), " "))
	for _, x := range [][2]string{ // what asks for more comes first
		{"general public license", ""}, {"mozilla public license", ""}, {"business source license", ""},
		{"apache license version 2.0", "Apache-2.0"},
		{"redistribution and use in source and binary forms", "BSD"},
		{"permission is hereby granted, free of charge", "MIT"},
		{"permission to use, copy, modify, and/or distribute this software for any purpose", "ISC"},
	} {
		if strings.Contains(strings.ReplaceAll(t, "license, version", "license version"), x[0]) {
			return x[1]
		}
	}
	return ""
}
