// Package agentenv keeps the state and the record of the agent's isolated
// environments: one environment per execution, created from the artifacts and
// destroyed at the end (HDF rules 40 and 43). Everything here is in hdf's
// folder of the developer's machine, which no container mounts, so an agent
// cannot change it.
package agentenv

import (
	"bufio"
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/Avanxo-Technology/hdf/cli/internal/config"
)

// Standard is the isolation level of a container (rule 41).
const Standard = "standard"

// Why an environment ended.
const (
	Completed   = "completed"         // the session ended by itself
	Stopped     = "stopped"           // a person ran hdf agent down
	TimeLimit   = "time_limit"        // isolation.limits.max_minutes
	Gone        = "container_stopped" // the container or the session disappeared
	Interrupted = "interrupted"       // hdf itself stopped (a restart of the machine)
	NotStarted  = "not_started"       // a check failed before the session started
)

// Env is one environment.
type Env struct {
	ID      string `json:"id"`
	Stack   string `json:"stack"` // compose project: the containers, networks and volumes of this environment only
	Project string `json:"project"`
	Dir     string `json:"dir"` // the developer's checkout
	Role    string `json:"role"`
	Ticket  string `json:"ticket,omitempty"`
	Attempt int    `json:"attempt"`
	Level   string `json:"level"`
	// TrackerProject identifies the project in the record (project_id).
	TrackerProject string `json:"tracker_project,omitempty"`
	// Workspace is the folder the agent works in. OwnClone says that it is a
	// clone made for this environment; else it is the developer's checkout,
	// which hdf never deletes.
	Workspace string `json:"workspace"`
	OwnClone  bool   `json:"own_clone"`
	// Log is the session's log in the container; empty for hdf agent up.
	Log       string    `json:"log,omitempty"`
	CreatedAt time.Time `json:"created_at"`
	Deadline  time.Time `json:"deadline"`
	// What ending the environment needs is kept here, not read again from the
	// developer's checkout, which may be on another branch by then.
	Limits config.Limits `json:"limits"`
	// Keys says which hosts each of the agent's keys goes to (JSON), and
	// KeyHosts lists those hosts. No key is here.
	Keys     string `json:"keys,omitempty"`
	KeyHosts string `json:"key_hosts,omitempty"`
	// Started says that the agent's container started, so the clone can hold
	// its work. Supervised says that a background process manages the end.
	Started    bool `json:"started,omitempty"`
	Supervised bool `json:"supervised,omitempty"`
	// End is set once the agent stopped and its work is saved: from then on
	// the clone may be half deleted, and hdf never saves from it again.
	End *Ended `json:"end,omitempty"`
	// Problem is why the last try to destroy the environment failed.
	Problem   string    `json:"problem,omitempty"`
	ProblemAt time.Time `json:"problem_at,omitzero"`
	// ProblemDrop says that the failed try was one that drops the work.
	ProblemDrop bool `json:"problem_drop,omitempty"`
	// Engine identifies the container engine that has the environment.
	Engine string `json:"engine,omitempty"`
}

// New names an environment of project. It creates nothing.
func New(project, dir, role, ticket string, attempt int, ownClone bool, now time.Time) (Env, error) {
	b := make([]byte, 4)
	if _, err := rand.Read(b); err != nil {
		return Env{}, err
	}
	suffix := hex.EncodeToString(b)
	id := role + "-" + now.UTC().Format("20060102T150405Z") + "-" + suffix
	if ticket != "" {
		id = ticket + "-" + id
	}
	e := Env{ID: id, Stack: "hdf-" + project + "-" + suffix, Project: project, Dir: dir, Role: role, Ticket: ticket,
		Attempt: max(attempt, 1), Level: Standard, Workspace: dir, OwnClone: ownClone, CreatedAt: now.UTC()}
	if ownClone {
		e.Workspace = filepath.Join(e.folder(), "workspace")
	}
	return e, nil
}

// folder holds what lives only as long as the environment.
func (e Env) folder() string {
	return filepath.Join(config.ProjectDir(e.Project), "environments", e.ID)
}

// Output is the folder of the developer's checkout that the container mounts
// as /workspace/.hdf: logs, activity, screenshots and work that was not
// pushed. It outlives the environment, and no other environment mounts it.
func (e Env) Output() string { return filepath.Join(e.Dir, ".hdf", "environments", e.ID) }

// Placeholders is the file with the variables that the agent gets in place of
// its keys.
func (e Env) Placeholders() string { return filepath.Join(e.folder(), "agent.env") }

// KeysProgram is the program of the hdf-keys container of this environment.
func (e Env) KeysProgram() string { return filepath.Join(e.folder(), "keys.py") }

// RemoveFolder deletes the environment's folder on this machine.
func (e Env) RemoveFolder() error { return os.RemoveAll(e.folder()) }

// SupervisorLog is where the background process of the environment writes.
func SupervisorLog(project string) string {
	return filepath.Join(config.ProjectDir(project), "supervisor.log")
}

func stateFile(project string) string {
	return filepath.Join(config.ProjectDir(project), "environment.json")
}

func stopFile(project string) string {
	return filepath.Join(config.ProjectDir(project), "environment.stop")
}

// Load returns the project's environment, or nil when it has none.
func Load(project string) (*Env, error) {
	b, err := os.ReadFile(stateFile(project))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var e Env
	if err := json.Unmarshal(b, &e); err != nil {
		return nil, fmt.Errorf("%s: %w", stateFile(project), err)
	}
	return &e, nil
}

// Save writes the environment as the project's current one.
func (e Env) Save() error {
	b, err := json.MarshalIndent(e, "", "  ")
	if err != nil {
		return err
	}
	tmp := stateFile(e.Project) + ".tmp"
	if err := os.WriteFile(tmp, append(b, '\n'), 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, stateFile(e.Project))
}

// Forget removes the project's current environment from the state.
func (e Env) Forget() error {
	_ = os.Remove(stopFile(e.Project))
	return os.Remove(stateFile(e.Project))
}

// stop is a request to end one environment.
type stop struct {
	ID       string `json:"id"`
	DropWork bool   `json:"drop_work"`
}

// RequestStop asks the environment's supervisor to end it.
func (e Env) RequestStop(dropWork bool) error {
	b, err := json.Marshal(stop{e.ID, dropWork})
	if err != nil {
		return err
	}
	tmp := stopFile(e.Project) + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, stopFile(e.Project))
}

// StopRequested reports whether someone asked to end this environment, and
// to drop its unpushed work. A request for an earlier one does not count.
func (e Env) StopRequested() (requested, dropWork bool) { return e.readStop(stopFile(e.Project)) }

func (e Env) readStop(path string) (requested, dropWork bool) {
	b, err := os.ReadFile(path)
	var s stop
	if err != nil || json.Unmarshal(b, &s) != nil || s.ID != e.ID {
		return false, false
	}
	return true, s.DropWork
}

// TakeStop reads the request and removes it in one step, so that one written
// at the same time is not lost.
func (e Env) TakeStop() (dropWork bool) {
	taken := stopFile(e.Project) + ".taken"
	if os.Rename(stopFile(e.Project), taken) != nil {
		return false
	}
	defer os.Remove(taken)
	_, dropWork = e.readStop(taken)
	return dropWork
}

// ClearStop removes a request for an earlier environment.
func (e Env) ClearStop() { _ = os.Remove(stopFile(e.Project)) }

// Lock is held by the process that manages the project's environment, from
// its creation to its destruction. The kernel releases it when the process
// ends, so a lock that is free next to a saved state means hdf was cut off.
type Lock struct{ F *os.File }

// ErrBusy says that another process manages the project's environment.
var ErrBusy = errors.New("another hdf process manages the project's agent environment")

// TryLock takes the project's lock, or returns ErrBusy.
func TryLock(project string) (*Lock, error) {
	dir := config.ProjectDir(project)
	if _, err := os.Stat(dir); err != nil {
		return nil, fmt.Errorf("%s is not set up on this machine: run hdf project init", project)
	}
	f, err := os.OpenFile(filepath.Join(dir, "environment.lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		f.Close()
		if errors.Is(err, syscall.EWOULDBLOCK) {
			return nil, ErrBusy
		}
		return nil, err
	}
	return &Lock{f}, nil
}

// Release closes this process's hold. A supervisor that inherited the file
// keeps the lock.
func (l *Lock) Release() {
	if l != nil && l.F != nil {
		l.F.Close()
		l.F = nil
	}
}

// Ended is what the record says about an environment's end.
type Ended struct {
	Reason string `json:"reason"`
	// Exit is the session's exit code; -1 when it did not give one.
	Exit int `json:"exit"`
	// Branch is the branch the agent's clone was on.
	Branch string `json:"branch,omitempty"`
	// Saved lists the files with work the agent had not pushed.
	Saved []string `json:"saved,omitempty"`
	// Dropped says that a person asked to delete the work without saving it.
	Dropped bool `json:"dropped,omitempty"`
}

// RecordFile is the project's environment record. It stays when the project
// is removed from the machine.
func RecordFile(project string) string {
	return filepath.Join(config.Dir(), "records", project+".jsonl")
}

// line is one event of the record: the fields of the HDF core's telemetry
// schema, then hdf's own.
type line struct {
	TaskID        string   `json:"task_id"`
	ProjectID     string   `json:"project_id"`
	EventType     string   `json:"event_type"`
	Timestamp     string   `json:"timestamp"`
	Source        string   `json:"source"`
	AgentFunction string   `json:"agent_function"`
	AttemptID     string   `json:"attempt_id"`
	Rework        bool     `json:"rework"`
	EnvironmentID string   `json:"environment_id"`
	Isolation     string   `json:"isolation_level"`
	Reason        string   `json:"reason,omitempty"`
	Exit          *int     `json:"exit_code,omitempty"`
	Branch        string   `json:"branch,omitempty"`
	Saved         []string `json:"unpushed_work,omitempty"`
	Dropped       bool     `json:"unpushed_work_dropped,omitempty"`
}

func (e Env) record(event string, at time.Time, end *Ended) error {
	l := line{TaskID: e.Ticket, ProjectID: e.TrackerProject, EventType: event, Timestamp: at.UTC().Format(time.RFC3339),
		Source: "mechanism", AgentFunction: e.Role, AttemptID: fmt.Sprint(e.Attempt), Rework: e.Attempt > 1,
		EnvironmentID: e.ID, Isolation: e.Level}
	if l.ProjectID == "" {
		l.ProjectID = e.Project
	}
	if end != nil {
		l.Reason, l.Branch, l.Saved, l.Dropped = end.Reason, end.Branch, end.Saved, end.Dropped
		if end.Exit >= 0 {
			l.Exit = &end.Exit
		}
	}
	b, err := json.Marshal(l)
	if err != nil {
		return err
	}
	path := RecordFile(e.Project)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	if _, err := f.Write(append(b, '\n')); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}

// RecordCreated writes that the environment exists.
func (e Env) RecordCreated() error { return e.record("environment_created", e.CreatedAt, nil) }

// RecordDestroyed writes that nothing of the environment is left.
func (e Env) RecordDestroyed(at time.Time, end Ended) error {
	return e.record("environment_destroyed", at, &end)
}

// FindEnded reads the end of an environment from the record; nil when the
// record does not have it yet.
func FindEnded(project, id string) (*Ended, error) {
	b, err := os.ReadFile(RecordFile(project))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	s := bufio.NewScanner(bytes.NewReader(b))
	s.Buffer(nil, 1<<20)
	for s.Scan() {
		if !strings.Contains(s.Text(), id) {
			continue
		}
		var l line
		if json.Unmarshal(s.Bytes(), &l) != nil || l.EnvironmentID != id || l.EventType != "environment_destroyed" {
			continue
		}
		end := &Ended{Reason: l.Reason, Exit: -1, Branch: l.Branch, Saved: l.Saved, Dropped: l.Dropped}
		if l.Exit != nil {
			end.Exit = *l.Exit
		}
		return end, nil
	}
	return nil, s.Err()
}
