package tracker

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"
)

// AdapterFile is the file name of a tracker's adapter.
func AdapterFile(name string) string { return "hdf-tracker-" + name }

// Lookup returns the adapter of a tracker in dir.
func Lookup(dir, name string) (string, error) {
	if err := ValidName(name); err != nil {
		return "", err
	}
	path := filepath.Join(dir, AdapterFile(name))
	fi, err := os.Stat(path)
	if err != nil || fi.IsDir() || fi.Mode()&0o111 == 0 {
		return "", fmt.Errorf("no adapter for the tracker %q in %s: add your organization's pack, which brings it (hdf org add), or run make install in hdf/cli", name, dir)
	}
	return path, nil
}

// passEnv is the environment an adapter gets besides its token: enough to
// run and reach the network, no other secret.
var passEnv = []string{"PATH", "HOME", "TMPDIR", "SSL_CERT_FILE", "SSL_CERT_DIR",
	"HTTPS_PROXY", "HTTP_PROXY", "NO_PROXY", "https_proxy", "http_proxy", "no_proxy"}

var envNameRE = regexp.MustCompile(`^[A-Z][A-Z0-9_]{2,63}$`)

// Exec is a Tracker that runs an adapter program for each call.
type Exec struct {
	Path   string
	Config Config
	// Getenv reads the caller's environment (os.Getenv when nil).
	Getenv  func(string) string
	Timeout time.Duration // per call; 60s when zero

	mu   sync.Mutex
	desc *Description
}

func (e *Exec) getenv(k string) string {
	if e.Getenv != nil {
		return e.Getenv(k)
	}
	return os.Getenv(k)
}

func (e *Exec) call(ctx context.Context, req Request, token bool) (Response, error) {
	req.Protocol, req.Config = Protocol, e.Config
	in, err := json.Marshal(req)
	if err != nil {
		return Response{}, err
	}
	env := []string{}
	for _, k := range passEnv {
		if v := e.getenv(k); v != "" {
			env = append(env, k+"="+v)
		}
	}
	if token {
		d, err := e.Describe(ctx)
		if err != nil {
			return Response{}, err
		}
		v := e.getenv(d.TokenEnv)
		if v == "" {
			return Response{}, fmt.Errorf("no %s token: set %s", d.Name, d.TokenEnv)
		}
		env = append(env, d.TokenEnv+"="+v)
	}
	timeout := e.Timeout
	if timeout == 0 {
		timeout = 60 * time.Second
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, e.Path)
	cmd.Env = env
	cmd.Stdin = bytes.NewReader(in)
	var out, errb bytes.Buffer
	cmd.Stdout = &limited{w: &out, n: 32 << 20}
	cmd.Stderr = &limited{w: &errb, n: 64 << 10}
	runErr := cmd.Run()
	var resp Response
	if err := json.Unmarshal(out.Bytes(), &resp); err != nil {
		msg := strings.TrimSpace(errb.String())
		if i := strings.LastIndex(msg, "\n"); i >= 0 {
			msg = msg[i+1:]
		}
		if runErr != nil {
			return Response{}, fmt.Errorf("%s %s: %v: %s", filepath.Base(e.Path), req.Op, runErr, msg)
		}
		return Response{}, fmt.Errorf("%s %s: unreadable answer", filepath.Base(e.Path), req.Op)
	}
	if resp.Protocol != Protocol {
		return Response{}, fmt.Errorf("%s speaks %q, not %s", filepath.Base(e.Path), resp.Protocol, Protocol)
	}
	if resp.Error != "" {
		return Response{}, errors.New(resp.Error)
	}
	return resp, nil
}

// Describe implements Tracker. The answer is kept for later calls.
func (e *Exec) Describe(ctx context.Context) (Description, error) {
	e.mu.Lock()
	d := e.desc
	e.mu.Unlock()
	if d != nil {
		return *d, nil
	}
	resp, err := e.call(ctx, Request{Op: OpDescribe}, false)
	if err != nil {
		return Description{}, err
	}
	if resp.Description == nil {
		return Description{}, fmt.Errorf("%s: describe gave no description", filepath.Base(e.Path))
	}
	if err := resp.Description.validate(); err != nil {
		return Description{}, fmt.Errorf("%s: %w", filepath.Base(e.Path), err)
	}
	e.mu.Lock()
	e.desc = resp.Description
	e.mu.Unlock()
	return *resp.Description, nil
}

func (d Description) validate() error {
	if d.Name == "" {
		return errors.New("describe: no name")
	}
	if !envNameRE.MatchString(d.TokenEnv) {
		return fmt.Errorf("describe: token_env %q is not an environment variable name", d.TokenEnv)
	}
	if slices.Contains(passEnv, d.TokenEnv) {
		return fmt.Errorf("describe: token_env %q is not a token", d.TokenEnv)
	}
	return nil
}

// Whoami implements Tracker.
func (e *Exec) Whoami(ctx context.Context) (Identity, error) {
	resp, err := e.call(ctx, Request{Op: OpWhoami}, true)
	if err != nil {
		return Identity{}, err
	}
	if resp.Identity == nil {
		return Identity{}, errors.New("whoami: no identity")
	}
	return *resp.Identity, nil
}

// Tasks implements Tracker.
func (e *Exec) Tasks(ctx context.Context) ([]Task, error) {
	resp, err := e.call(ctx, Request{Op: OpTasks}, true)
	return resp.Tasks, err
}

// Find implements Tracker.
func (e *Exec) Find(ctx context.Context, ref string) (Task, error) {
	resp, err := e.call(ctx, Request{Op: OpFind, Ref: ref}, true)
	if err != nil {
		return Task{}, err
	}
	if resp.Task == nil {
		return Task{}, fmt.Errorf("task %s not found", ref)
	}
	return *resp.Task, nil
}

// Notes implements Tracker.
func (e *Exec) Notes(ctx context.Context, tasks []Task) ([]Note, error) {
	resp, err := e.call(ctx, Request{Op: OpNotes, Tasks: tasks}, true)
	return resp.Notes, err
}

// AddNote implements Tracker.
func (e *Exec) AddNote(ctx context.Context, task Task, body string) error {
	_, err := e.call(ctx, Request{Op: OpAddNote, Task: &task, Body: body}, true)
	return err
}

// SetStatus implements Tracker.
func (e *Exec) SetStatus(ctx context.Context, task Task, status, reason string) error {
	_, err := e.call(ctx, Request{Op: OpSetStatus, Task: &task, Status: status, Reason: reason}, true)
	return err
}

// limited writes up to n bytes, then fails.
type limited struct {
	w io.Writer
	n int
}

func (l *limited) Write(p []byte) (int, error) {
	if len(p) > l.n {
		return 0, errors.New("adapter output too large")
	}
	l.n -= len(p)
	return l.w.Write(p)
}
