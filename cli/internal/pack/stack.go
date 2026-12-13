package pack

import (
	"context"
	"fmt"
	"sort"
	"strings"

	"github.com/Avanxo-Technology/hdf/cli/internal/config"
)

// Stack is a kind of project hdf sets up an agent environment for: its
// container template, services, keys and test data. The project profile
// names it in project.stack; hdf project init records it when the profile
// does not say and one stack recognizes the folder.
type Stack interface {
	// Detect returns nil when dir looks like a project of this stack, else
	// what is missing.
	Detect(dir string) error
	Init(ctx context.Context, o InitOptions) error
	Check(dir string) error
	Keys(o KeysOptions) error
	Seed(ctx context.Context, o SeedOptions) error
	Remove(ctx context.Context, o RemoveOptions) error
}

// ResolveStack returns the name of the project's stack among stacks:
// project.stack of the profile, else the one stack that recognizes dir.
// fromProfile says which.
func ResolveStack(dir string, stacks map[string]Stack) (name string, fromProfile bool, err error) {
	known := make([]string, 0, len(stacks))
	for n := range stacks {
		known = append(known, n)
	}
	sort.Strings(known)
	stack, err := config.ProjectStack(dir)
	if err != nil {
		return "", false, err
	}
	if stack != "" {
		if _, ok := stacks[stack]; !ok {
			return "", false, fmt.Errorf("project.stack is %s: hdf supports %s", stack, strings.Join(known, ", "))
		}
		return stack, true, nil
	}
	var found, why []string
	for _, n := range known {
		if err := stacks[n].Detect(dir); err == nil {
			found = append(found, n)
		} else {
			why = append(why, n+": "+err.Error())
		}
	}
	switch len(found) {
	case 1:
		return found[0], false, nil
	case 0:
		return "", false, fmt.Errorf("%s is not a project hdf knows (%s); set project.stack in hdf/profile.yml", dir, strings.Join(why, "; "))
	}
	return "", false, fmt.Errorf("%s looks like %s: set project.stack in hdf/profile.yml", dir, strings.Join(found, " and "))
}

var _ Stack = (*Gosite)(nil)
