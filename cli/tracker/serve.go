package tracker

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
)

// New builds a Tracker from the profile's configuration.
type New func(Config) (Tracker, error)

// Serve runs one call of the protocol: it reads a Request from in, runs it
// on the Tracker that build makes, and writes the Response to out. An
// adapter's main is: os.Exit(tracker.Serve(ctx, os.Stdin, os.Stdout, build)).
func Serve(ctx context.Context, in io.Reader, out io.Writer, build New) int {
	resp := Response{Protocol: Protocol}
	if err := serve(ctx, in, build, &resp); err != nil {
		resp = Response{Protocol: Protocol, Error: err.Error()}
	}
	if err := json.NewEncoder(out).Encode(resp); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	return 0
}

func serve(ctx context.Context, in io.Reader, build New, resp *Response) error {
	var req Request
	if err := json.NewDecoder(io.LimitReader(in, 32<<20)).Decode(&req); err != nil {
		return fmt.Errorf("unreadable request: %w", err)
	}
	if req.Protocol != Protocol {
		return fmt.Errorf("protocol %q: this adapter speaks %s", req.Protocol, Protocol)
	}
	t, err := build(req.Config)
	if err != nil {
		return err
	}
	needTask := func() (Task, error) {
		if req.Task == nil {
			return Task{}, errors.New(req.Op + ": no task")
		}
		return *req.Task, nil
	}
	switch req.Op {
	case OpDescribe:
		d, err := t.Describe(ctx)
		resp.Description = &d
		return err
	case OpWhoami:
		id, err := t.Whoami(ctx)
		resp.Identity = &id
		return err
	case OpTasks:
		resp.Tasks, err = t.Tasks(ctx)
		return err
	case OpFind:
		task, err := t.Find(ctx, req.Ref)
		resp.Task = &task
		return err
	case OpNotes:
		resp.Notes, err = t.Notes(ctx, req.Tasks)
		return err
	case OpAddNote:
		task, err := needTask()
		if err != nil {
			return err
		}
		return t.AddNote(ctx, task, req.Body)
	case OpSetStatus:
		task, err := needTask()
		if err != nil {
			return err
		}
		return t.SetStatus(ctx, task, req.Status, req.Reason)
	}
	return fmt.Errorf("unknown operation %q", req.Op)
}
