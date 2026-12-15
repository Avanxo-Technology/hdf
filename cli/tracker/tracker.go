// Package tracker is the contract between the hdf CLI and a task tracker.
//
// An organization's plugin brings an adapter: a program named
// hdf-tracker-<name> that reads one JSON Request on standard input and writes
// one JSON Response on standard output (protocol hdf-tracker/v1). The CLI
// knows no tracker: it keeps the HDF state machine in the tracker's internal
// notes through this contract. Serve turns a Tracker into such a program;
// trackertest checks that an adapter keeps the contract.
package tracker

import (
	"context"
	"errors"
	"regexp"
	"slices"
)

// Protocol is the version of the contract.
const Protocol = "hdf-tracker/v1"

// Kinds of an identity or a note's author.
const (
	Human = "human"
	Bot   = "bot"
)

// Description says what an adapter needs and offers.
type Description struct {
	// Name of the tracker, shown to people ("Planner", "Plane").
	Name string `json:"name"`
	// TokenEnv is the environment variable that holds the tracker token.
	// The CLI passes the adapter this variable and no other secret.
	TokenEnv string `json:"token_env"`
	// TokenHelp tells a person how to get the token for an agent.
	TokenHelp string `json:"token_help"`
	// Hosts the adapter reaches: the agent's firewall allows them.
	Hosts []string `json:"hosts"`
	// Transitions lists, per status, the statuses the tracker accepts next.
	// Empty means any change is accepted.
	Transitions map[string][]string `json:"transitions,omitempty"`
}

// Identity is the account behind the token.
type Identity struct {
	ID   string `json:"id"`
	Kind string `json:"kind"` // Human or Bot
	Name string `json:"name,omitempty"`
}

// Task is a tracker task as HDF sees it.
type Task struct {
	ID     string `json:"id"`
	Ticket string `json:"ticket"`
	Title  string `json:"title"`
	Status string `json:"status"` // the tracker's own status name
	// Group is the plan, cycle or sprint the task belongs to ("" for none).
	Group string `json:"group,omitempty"`
	// Kind and Units are optional details a tracker may have (type, quota).
	Kind  string `json:"kind,omitempty"`
	Units int    `json:"units,omitempty"`
	// Description is what the task asks for, as plain text ("" when the
	// tracker has none or the adapter does not read it). The agents read it
	// with hdf task show.
	Description string `json:"description,omitempty"`
}

// Note is a comment on a task.
type Note struct {
	ID         string `json:"id"`
	TaskID     string `json:"task_id"`
	Author     string `json:"author"`
	AuthorKind string `json:"author_kind"` // Human or Bot
	Body       string `json:"body"`        // plain text, lines kept
	CreatedAt  string `json:"created_at"`  // RFC 3339
	// Internal is true when only the team sees the note (never the client).
	Internal bool `json:"internal"`
}

// Tracker is what an adapter implements.
type Tracker interface {
	Describe(ctx context.Context) (Description, error)
	Whoami(ctx context.Context) (Identity, error)
	// Tasks returns every task of the project.
	Tasks(ctx context.Context) ([]Task, error)
	// Find returns one task by ticket or id.
	Find(ctx context.Context, ref string) (Task, error)
	// Notes returns the notes of the given tasks, internal or not.
	Notes(ctx context.Context, tasks []Task) ([]Note, error)
	// AddNote writes an internal note. An adapter that cannot keep the note
	// away from the client must refuse.
	AddNote(ctx context.Context, task Task, body string) error
	// SetStatus moves the task; reason explains a block.
	SetStatus(ctx context.Context, task Task, status, reason string) error
}

// Config is what the profile tells the adapter: host, project and the
// tracker's own options (workflow.tracker_options).
type Config map[string]string

// Request is one call to an adapter.
type Request struct {
	Protocol string `json:"protocol"`
	Op       string `json:"op"`
	Config   Config `json:"config"`
	Ref      string `json:"ref,omitempty"`
	Task     *Task  `json:"task,omitempty"`
	Tasks    []Task `json:"tasks,omitempty"`
	Body     string `json:"body,omitempty"`
	Status   string `json:"status,omitempty"`
	Reason   string `json:"reason,omitempty"`
}

// Response is the adapter's answer.
type Response struct {
	Protocol    string       `json:"protocol"`
	Error       string       `json:"error,omitempty"`
	Description *Description `json:"description,omitempty"`
	Identity    *Identity    `json:"identity,omitempty"`
	Task        *Task        `json:"task,omitempty"`
	Tasks       []Task       `json:"tasks,omitempty"`
	Notes       []Note       `json:"notes,omitempty"`
}

// Operations of the protocol.
const (
	OpDescribe  = "describe"
	OpWhoami    = "whoami"
	OpTasks     = "tasks"
	OpFind      = "find"
	OpNotes     = "notes"
	OpAddNote   = "add_note"
	OpSetStatus = "set_status"
)

var nameRE = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,30}$`)

// ValidName reports whether a tracker name is safe in a file name.
func ValidName(name string) error {
	if !nameRE.MatchString(name) {
		return errors.New("tracker name " + name + ": use lowercase letters, digits and dashes")
	}
	return nil
}

// CanMove reports whether a description allows the status change.
func (d Description) CanMove(from, to string) bool {
	if from == to || len(d.Transitions) == 0 {
		return true
	}
	return slices.Contains(d.Transitions[from], to)
}
