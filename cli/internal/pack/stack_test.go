package pack

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// fakeStack recognizes a folder that holds its marker file.
type fakeStack struct{ marker string }

func (f fakeStack) Detect(dir string) error {
	if _, err := os.Stat(filepath.Join(dir, f.marker)); err != nil {
		return errors.New(f.marker + " is missing")
	}
	return nil
}
func (fakeStack) Init(context.Context, InitOptions) error     { return nil }
func (fakeStack) Check(string) error                          { return nil }
func (fakeStack) Keys(KeysOptions) error                      { return nil }
func (fakeStack) Seed(context.Context, SeedOptions) error     { return nil }
func (fakeStack) Remove(context.Context, RemoveOptions) error { return nil }

func TestResolveStack(t *testing.T) {
	stacks := map[string]Stack{"a": fakeStack{"a.txt"}, "b": fakeStack{"b.txt"}}
	project := func(profile string, files ...string) string {
		dir := t.TempDir()
		for _, f := range files {
			os.WriteFile(filepath.Join(dir, f), nil, 0o644)
		}
		if profile != "" {
			os.MkdirAll(filepath.Join(dir, "hdf"), 0o755)
			os.WriteFile(filepath.Join(dir, "hdf", "profile.yml"), []byte(profile), 0o644)
		}
		return dir
	}
	for _, c := range []struct {
		name, profile string
		files         []string
		want          string
		fromProfile   bool
		err           string
	}{
		{"detected", "", []string{"a.txt"}, "a", false, ""},
		{"profile wins over the files", "meta: {}\nproject: { stack: b }\n", []string{"a.txt"}, "b", true, ""},
		{"unknown stack in the profile", "meta: {}\nproject: { stack: rails }\n", nil, "", false, "project.stack is rails: hdf supports a, b"},
		{"nothing recognized", "", nil, "", false, "a: a.txt is missing; b: b.txt is missing"},
		{"two recognized", "", []string{"a.txt", "b.txt"}, "", false, "looks like a and b"},
		{"a profile that cannot be read stops", "project: [\n", []string{"a.txt"}, "", false, "hdf/profile.yml"},
	} {
		t.Run(c.name, func(t *testing.T) {
			got, fromProfile, err := ResolveStack(project(c.profile, c.files...), stacks)
			if c.err != "" {
				if err == nil || !strings.Contains(err.Error(), c.err) {
					t.Fatalf("err %v, want %q", err, c.err)
				}
				return
			}
			if err != nil || got != c.want || fromProfile != c.fromProfile {
				t.Fatalf("got %q %v %v", got, fromProfile, err)
			}
		})
	}
}
