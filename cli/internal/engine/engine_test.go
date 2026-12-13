package engine

import (
	"reflect"
	"strings"
	"testing"
)

func TestFromEnv(t *testing.T) {
	t.Setenv("HDF_ENGINE", "")
	if e, err := FromEnv(); err != nil || e.Bin != "docker" {
		t.Fatalf("default: %+v %v", e, err)
	}
	t.Setenv("HDF_ENGINE", "docker")
	if e, err := FromEnv(); err != nil || e.Name != "docker" {
		t.Fatalf("docker: %+v %v", e, err)
	}
	t.Setenv("HDF_ENGINE", "rkt")
	if _, err := FromEnv(); err == nil || !strings.Contains(err.Error(), "hdf supports docker") {
		t.Fatalf("unknown: %v", err)
	}
}

func TestEngines(t *testing.T) {
	for name, e := range engines {
		if e.Name != name || e.Label == "" || e.Bin == "" || len(e.Compose) == 0 || e.VersionFormat == "" || e.ArchFormat == "" || e.Start == "" {
			t.Fatalf("engine %s: every field is needed: %+v", name, e)
		}
	}
	if got := (Engine{}).Or(); got.Bin != "docker" {
		t.Fatalf("zero value: %+v", got)
	}
	if got := Default.ComposeArgs("-f", "x.yml", "up"); !reflect.DeepEqual(got, []string{"compose", "-f", "x.yml", "up"}) {
		t.Fatalf("compose: %q", got)
	}
}
