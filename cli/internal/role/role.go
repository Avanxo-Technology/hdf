// Package role switches a person's host session to the maintainer role: the
// recorded exception to HDF rule 19 that lets the specialist's session write
// HDF infrastructure (criteria/, tests/, hdf/, CI, .devcontainer/, CODEOWNERS
// and root *.md files), never application code.
//
// The switch is a file outside the project and outside every folder the agent
// container mounts: <config dir>/roles/<project name>.json, mode 0600. The
// core guard (scripts/guard.sh) reads it on every call and accepts it only as
// a regular file of the current user, with mode 600, for this checkout, until
// it expires. Only a person writes it, with `hdf role use` in their own
// terminal; the guard denies `hdf role use` to every Claude session.
package role

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// Maintainer is the only role a person can switch on.
const Maintainer = "maintainer"

// File is the role file's content.
type File struct {
	Role      string `json:"role"`
	Project   string `json:"project"` // absolute path of the checkout
	Reason    string `json:"reason"`
	By        string `json:"by"`
	StartedAt string `json:"started_at"`
	ExpiresAt string `json:"expires_at"` // UTC, RFC 3339 without fractions (jq fromdateiso8601)
}

// Path is the role file of a project.
func Path(configDir, name string) string {
	return filepath.Join(configDir, "roles", name+".json")
}

// Policy is the profile's isolation.maintainer block.
type Policy struct {
	Allowed  bool
	MaxHours int
}

// Use writes the role file. project must be an absolute path.
func Use(path, project, reason, by string, d time.Duration, p Policy, now time.Time) (File, error) {
	if !p.Allowed {
		return File{}, errors.New("the profile does not allow the maintainer role (isolation.maintainer.allowed); the profile authority records the exception (rule 38)")
	}
	if p.MaxHours <= 0 {
		return File{}, errors.New("the profile sets no isolation.maintainer.max_hours")
	}
	max := time.Duration(p.MaxHours) * time.Hour
	if d == 0 {
		d = max
	}
	if d < 0 || d > max {
		return File{}, fmt.Errorf("--for %s: the profile allows at most %dh (isolation.maintainer.max_hours)", d, p.MaxHours)
	}
	reason = oneLine(reason)
	if reason == "" {
		return File{}, errors.New("give the reason: --reason \"what HDF infrastructure you fix\"")
	}
	if !filepath.IsAbs(project) {
		return File{}, fmt.Errorf("project %q is not an absolute path", project)
	}
	f := File{
		Role: Maintainer, Project: project, Reason: reason, By: oneLine(by),
		StartedAt: now.UTC().Format(time.RFC3339),
		ExpiresAt: now.Add(d).UTC().Truncate(time.Second).Format(time.RFC3339),
	}
	b, err := json.MarshalIndent(f, "", "  ")
	if err != nil {
		return File{}, err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return File{}, err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".role-*")
	if err != nil {
		return File{}, err
	}
	defer os.Remove(tmp.Name())
	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		return File{}, err
	}
	if _, err := tmp.Write(append(b, '\n')); err != nil {
		tmp.Close()
		return File{}, err
	}
	if err := tmp.Close(); err != nil {
		return File{}, err
	}
	return f, os.Rename(tmp.Name(), path)
}

// Clear removes the role file. It reports whether there was one.
func Clear(path string) (bool, error) {
	err := os.Remove(path)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	return err == nil, err
}

// Active reads the role file and reports whether it switches project on now,
// with the same checks as the guard: a regular file (not a link) with mode
// 600, for this checkout, not expired. why says what is wrong when it does not.
func Active(path, project string, now time.Time) (f File, left time.Duration, why string) {
	st, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return File{}, 0, "no role file"
	}
	if err != nil {
		return File{}, 0, err.Error()
	}
	if !st.Mode().IsRegular() {
		return File{}, 0, "the role file is not a regular file"
	}
	if st.Mode().Perm() != 0o600 {
		return File{}, 0, fmt.Sprintf("the role file has mode %o, not 600", st.Mode().Perm())
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return File{}, 0, err.Error()
	}
	if err := json.Unmarshal(b, &f); err != nil {
		return File{}, 0, "the role file does not parse: " + err.Error()
	}
	if f.Role != Maintainer || f.Reason == "" {
		return f, 0, "the role file names no maintainer role with a reason"
	}
	if f.Project != project {
		return f, 0, "the role file is for another checkout: " + f.Project
	}
	exp, err := time.Parse(time.RFC3339, f.ExpiresAt)
	if err != nil {
		return f, 0, "the role file has no readable expires_at"
	}
	if !now.Before(exp) {
		return f, 0, "the maintainer role expired at " + f.ExpiresAt
	}
	return f, exp.Sub(now), ""
}

// LogPath is the role log of a project, next to its role file: outside the
// project and every folder the agent container mounts, so an agent cannot
// rewrite it.
func LogPath(configDir, name string) string {
	return filepath.Join(configDir, "roles", name+".log")
}

// LogLine is one line of the role log: event, time, expiry, person, reason.
func LogLine(event string, f File, at time.Time) string {
	return strings.Join([]string{event, at.UTC().Format(time.RFC3339), f.ExpiresAt, oneLine(f.By), oneLine(f.Reason)}, "\t") + "\n"
}

// AppendLog adds a line to the role log (mode 0600).
func AppendLog(path, line string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	if _, err := f.WriteString(line); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}

func oneLine(s string) string {
	return strings.Join(strings.Fields(s), " ")
}
