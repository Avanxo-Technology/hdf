// Package engine names the container engine that runs the agent's
// containers on this machine: HDF_ENGINE, default docker. An engine is one
// entry in engines; every hdf call to the engine goes through it.
package engine

import (
	"fmt"
	"os"
	"sort"
	"strings"
)

// Engine is how hdf calls a container engine.
type Engine struct {
	// Name is the HDF_ENGINE value; Label names it to people.
	Name, Label string
	// Bin is the command; Compose the arguments that run its compose.
	Bin     string
	Compose []string
	// VersionFormat and ArchFormat are `<Bin> info -f` templates for the
	// engine's version and its machine's architecture.
	VersionFormat, ArchFormat string
	// Start says how a person starts the engine.
	Start string
}

var engines = map[string]Engine{
	"docker": {
		Name: "docker", Label: "Docker", Bin: "docker", Compose: []string{"compose"},
		VersionFormat: "{{.ServerVersion}}", ArchFormat: "{{.Architecture}}",
		Start: "start Docker Desktop, OrbStack, Colima or the Docker engine",
	},
}

// Default is the engine when HDF_ENGINE is not set.
var Default = engines["docker"]

// Get returns the engine named name.
func Get(name string) (Engine, error) {
	if e, ok := engines[name]; ok {
		return e, nil
	}
	known := make([]string, 0, len(engines))
	for n := range engines {
		known = append(known, n)
	}
	sort.Strings(known)
	return Engine{}, fmt.Errorf("HDF_ENGINE %q: hdf supports %s", name, strings.Join(known, ", "))
}

// FromEnv returns the engine HDF_ENGINE names, else Default.
func FromEnv() (Engine, error) {
	name := os.Getenv("HDF_ENGINE")
	if name == "" {
		return Default, nil
	}
	return Get(name)
}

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
