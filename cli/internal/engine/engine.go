// Package engine names the container engine that runs the agent's
// containers on this machine. An engine is one entry in engines; every hdf
// call to the engine goes through it. The engine belongs to the machine,
// never to a project: see Machine for how hdf picks it.
package engine

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/Avanxo-Technology/hdf/cli/internal/config"
)

// Engine is how hdf calls a container engine.
type Engine struct {
	// Name is the HDF_ENGINE value; Label names it to people.
	Name, Label string
	// Bin is the command; Compose the arguments that run its compose.
	Bin     string
	Compose []string
	// VersionFormat, ArchFormat and ProductFormat are `<Bin> info -f`
	// templates for the engine's version, its machine's architecture and
	// the product that runs it (Docker Desktop, OrbStack, a Linux host).
	VersionFormat, ArchFormat, ProductFormat string
	// Context are the arguments of Bin that print the engine's current
	// context (colima, orbstack, desktop-linux); none when it has none.
	Context []string
	// Products names what gives Bin, for a person who has none; Start says
	// how a person starts it.
	Products, Start string
}

var engines = map[string]Engine{
	"docker": {
		Name: "docker", Label: "Docker", Bin: "docker", Compose: []string{"compose"},
		VersionFormat: "{{.ServerVersion}}", ArchFormat: "{{.Architecture}}", ProductFormat: "{{.OperatingSystem}}",
		Context:  []string{"context", "show"},
		Products: "Docker Desktop, OrbStack, Colima or Docker Engine (the docker command, with docker compose)",
		Start:    "start Docker Desktop, OrbStack, Colima or the Docker engine",
	},
}

// order is the order hdf lists and offers the engines in.
var order = []string{"docker"}

// Default is the engine of the zero value (Or).
var Default = engines["docker"]

// Get returns the engine named name.
func Get(name string) (Engine, error) {
	if e, ok := engines[name]; ok {
		return e, nil
	}
	return Engine{}, fmt.Errorf("container engine %q: hdf supports %s", name, strings.Join(order, ", "))
}

// Names lists the engines hdf supports.
func Names() []string { return append([]string{}, order...) }

// Or returns e, or Default when e is the zero value.
func (e Engine) Or() Engine {
	if e.Bin == "" {
		return Default
	}
	return e
}

// ComposeArgs are the arguments of Bin that run compose with a.
func (e Engine) ComposeArgs(a ...string) []string {
	return append(append([]string{}, e.Compose...), a...)
}

// Source says where hdf took the machine's engine from.
type Source string

const (
	FromEnv      Source = "HDF_ENGINE"
	FromRecorded Source = "recorded"
	FromDetected Source = "detected"
	FromChosen   Source = "chosen"
)

// Machine picks the engine of this machine. In order:
//
//  1. HDF_ENGINE, for one shell;
//  2. the engine recorded in File (hdf engine use);
//  3. the only supported engine in PATH, which it records;
//  4. with several in PATH, the person's answer (Ask), which it records.
//
// Without an answer it stops and says how to choose.
type Machine struct {
	// File records the choice; empty means config.Dir()/engine.
	File string
	// LookPath finds a command; nil means exec.LookPath.
	LookPath func(string) (string, error)
	// Ask asks the person to pick one of names; nil without a terminal.
	Ask func(names []string) (string, error)
}

func (m Machine) file() string {
	if m.File != "" {
		return m.File
	}
	return filepath.Join(config.Dir(), "engine")
}

func (m Machine) lookPath(name string) error {
	if m.LookPath == nil {
		_, err := exec.LookPath(name)
		return err
	}
	_, err := m.LookPath(name)
	return err
}

// Installed lists the supported engines whose command is in PATH.
func (m Machine) Installed() []Engine {
	var in []Engine
	for _, n := range order {
		if m.lookPath(engines[n].Bin) == nil {
			in = append(in, engines[n])
		}
	}
	return in
}

// Recorded returns the engine name recorded in File, or "".
func (m Machine) Recorded() string {
	b, err := os.ReadFile(m.file())
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(b))
}

// Resolve returns the machine's engine and where it came from.
func (m Machine) Resolve() (Engine, Source, error) {
	if name := os.Getenv("HDF_ENGINE"); name != "" {
		e, err := Get(name)
		if err != nil {
			return Engine{}, "", fmt.Errorf("HDF_ENGINE: %w", err)
		}
		return e, FromEnv, nil
	}
	if name := m.Recorded(); name != "" {
		e, err := Get(name)
		if err != nil {
			return Engine{}, "", fmt.Errorf("%s: %w: run hdf engine use NAME", m.file(), err)
		}
		if m.lookPath(e.Bin) != nil {
			return Engine{}, "", fmt.Errorf("this machine uses %s (%s), but %s is not in PATH: install it, or choose another engine with hdf engine use NAME", e.Label, m.file(), e.Bin)
		}
		return e, FromRecorded, nil
	}
	in := m.Installed()
	switch {
	case len(in) == 0:
		var want []string
		for _, n := range order {
			want = append(want, engines[n].Products)
		}
		return Engine{}, "", errors.New("no container engine in PATH: install one hdf supports: " + strings.Join(want, "; "))
	case len(in) == 1:
		return in[0], FromDetected, m.record(in[0])
	}
	names := make([]string, len(in))
	for i, e := range in {
		names[i] = e.Name
	}
	if m.Ask == nil {
		return Engine{}, "", fmt.Errorf("several container engines in PATH (%s): choose one with hdf engine use NAME", strings.Join(names, ", "))
	}
	name, err := m.Ask(names)
	if err != nil {
		return Engine{}, "", err
	}
	e, err := Get(name)
	if err != nil {
		return Engine{}, "", err
	}
	return e, FromChosen, m.record(e)
}

// Use records name as the machine's engine. Its command must be in PATH.
func (m Machine) Use(name string) (Engine, error) {
	e, err := Get(name)
	if err != nil {
		return Engine{}, err
	}
	if m.lookPath(e.Bin) != nil {
		return Engine{}, fmt.Errorf("%s is not in PATH: install %s first", e.Bin, e.Products)
	}
	return e, m.record(e)
}

func (m Machine) record(e Engine) error {
	if err := os.MkdirAll(filepath.Dir(m.file()), 0o755); err != nil {
		return err
	}
	return os.WriteFile(m.file(), []byte(e.Name+"\n"), 0o644)
}

// Product says what runs the engine (Docker Desktop, OrbStack, a Linux
// host) and its context, from run, which runs Bin with its arguments. It is
// empty when the engine says nothing.
func (e Engine) Product(run func(args ...string) (string, error)) string {
	var parts []string
	if p, err := run("info", "-f", e.ProductFormat); err == nil && strings.TrimSpace(p) != "" {
		parts = append(parts, strings.TrimSpace(p))
	}
	if len(e.Context) > 0 {
		if c, err := run(e.Context...); err == nil && strings.TrimSpace(c) != "" {
			parts = append(parts, "context "+strings.TrimSpace(c))
		}
	}
	return strings.Join(parts, ", ")
}
