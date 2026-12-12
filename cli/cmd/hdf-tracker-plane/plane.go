package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/Avanxo-Technology/hdf/cli/tracker"
)

const tokenEnv = "HDF_PLANE_TOKEN"

// plane is Plane as a tracker.Tracker.
type plane struct {
	c         *client
	host      string
	workspace string
	project   string
	bots      map[string]bool // ids and emails, lower case

	states map[string]string // state id -> name
	ident  string            // project identifier (ABC)
}

var slugRE = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{0,127}$`)

func newPlane(cfg tracker.Config, token string) (*plane, error) {
	host := cfg["host"]
	if host == "" {
		host = "api.plane.so"
	}
	base := cfg["url"] // tests and self-hosted Plane under a path
	if base == "" {
		base = "https://" + host + "/api/v2"
	} else {
		u, err := url.Parse(base)
		if err != nil || u.Host == "" {
			return nil, fmt.Errorf("plane: url %q is not a URL", base)
		}
		host = u.Hostname()
	}
	p := &plane{c: &client{Base: strings.TrimRight(base, "/"), Token: token, HTTP: &http.Client{Timeout: 30 * time.Second}},
		host: host, workspace: cfg["workspace"], project: cfg["project"], bots: map[string]bool{}}
	for _, b := range strings.Split(cfg["bots"], ",") {
		if b = strings.ToLower(strings.TrimSpace(b)); b != "" {
			p.bots[b] = true
		}
	}
	for k, v := range map[string]string{"workflow.tracker_options.workspace": p.workspace, "workflow.tracker_project_id": p.project} {
		if v != "" && !slugRE.MatchString(v) {
			return nil, fmt.Errorf("plane: %s %q is not a Plane slug or id", k, v)
		}
	}
	return p, nil
}

func (p *plane) need() error {
	if p.workspace == "" {
		return errors.New("plane: no workspace: set workflow.tracker_options.workspace in the profile")
	}
	if p.project == "" {
		return errors.New("plane: no project: set workflow.tracker_project_id in the project's profile")
	}
	return nil
}

func (p *plane) projectPath() string {
	return "/workspaces/" + p.workspace + "/projects/" + p.project
}

// Describe implements tracker.Tracker. Plane checks its own workflow rules
// when a state changes, so there is no transition table here.
func (p *plane) Describe(context.Context) (tracker.Description, error) {
	return tracker.Description{
		Name:     "Plane",
		TokenEnv: tokenEnv,
		TokenHelp: "Plane personal access token of the agent's Plane account (Profile settings > Personal Access Tokens).\n" +
			"    Use an account made for the agent, a member of this project, and list it in workflow.tracker_options.bots.",
		Hosts: []string{p.host},
	}, nil
}

// needBots refuses to tell people from agents without the agents' list:
// Plane has no bot flag, and an agent counted as a person could act as the
// specialist.
func (p *plane) needBots() error {
	if len(p.bots) == 0 {
		return errors.New("plane: workflow.tracker_options.bots is empty: list the agents' Plane accounts (ids or emails), so their notes do not count as a person's")
	}
	return nil
}

func (p *plane) kind(ids ...string) string {
	for _, id := range ids {
		if id != "" && p.bots[strings.ToLower(id)] {
			return tracker.Bot
		}
	}
	return tracker.Human
}

// Whoami implements tracker.Tracker.
func (p *plane) Whoami(ctx context.Context) (tracker.Identity, error) {
	var me struct {
		ID            string `json:"id"`
		Email         string `json:"email"`
		DisplayName   string `json:"display_name"`
		PrincipalKind string `json:"principal_kind"`
	}
	if err := p.needBots(); err != nil {
		return tracker.Identity{}, err
	}
	if err := p.c.do(ctx, http.MethodGet, "/users/me/", nil, nil, &me); err != nil {
		return tracker.Identity{}, err
	}
	kind := p.kind(me.ID, me.Email)
	if strings.Contains(strings.ToLower(me.PrincipalKind), "bot") {
		kind = tracker.Bot
	}
	return tracker.Identity{ID: me.ID, Kind: kind, Name: me.DisplayName}, nil
}

type workItem struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	SequenceID int    `json:"sequence_id"`
	StateID    string `json:"state_id"`
	State      any    `json:"state"` // an id, or an object when expanded
	ProjectID  string `json:"project_id"`
	Project    any    `json:"project"`
}

func (w workItem) stateID() string {
	if w.StateID != "" {
		return w.StateID
	}
	switch s := w.State.(type) {
	case string:
		return s
	case map[string]any:
		id, _ := s["id"].(string)
		return id
	}
	return ""
}

func (w workItem) projectID() string {
	if w.ProjectID != "" {
		return w.ProjectID
	}
	s, _ := w.Project.(string)
	return s
}

// load reads the project's states and identifier once.
func (p *plane) load(ctx context.Context) error {
	if p.states != nil {
		return nil
	}
	if err := p.need(); err != nil {
		return err
	}
	var proj struct {
		Identifier string `json:"identifier"`
	}
	if err := p.c.do(ctx, http.MethodGet, p.projectPath()+"/", nil, nil, &proj); err != nil {
		return err
	}
	states := map[string]string{}
	err := p.c.list(ctx, p.projectPath()+"/states/", nil, func(r json.RawMessage) error {
		var s struct{ ID, Name string }
		if err := json.Unmarshal(r, &s); err != nil {
			return err
		}
		states[s.ID] = s.Name
		return nil
	})
	if err != nil {
		return err
	}
	p.states, p.ident = states, proj.Identifier
	return nil
}

func (p *plane) toTask(w workItem) tracker.Task {
	return tracker.Task{ID: w.ID, Ticket: fmt.Sprintf("%s-%d", p.ident, w.SequenceID), Title: w.Name, Status: p.states[w.stateID()]}
}

// Tasks implements tracker.Tracker.
func (p *plane) Tasks(ctx context.Context) ([]tracker.Task, error) {
	if err := p.load(ctx); err != nil {
		return nil, err
	}
	out := []tracker.Task{}
	err := p.c.list(ctx, p.projectPath()+"/work-items/", nil, func(r json.RawMessage) error {
		var w workItem
		if err := json.Unmarshal(r, &w); err != nil {
			return err
		}
		out = append(out, p.toTask(w))
		return nil
	})
	return out, err
}

var ticketRE = regexp.MustCompile(`^[A-Za-z0-9]{1,12}-[0-9]{1,9}$`)

// Find implements tracker.Tracker: a ticket (ABC-12) or a work item id.
func (p *plane) Find(ctx context.Context, ref string) (tracker.Task, error) {
	if err := p.load(ctx); err != nil {
		return tracker.Task{}, err
	}
	var path string
	switch {
	case ticketRE.MatchString(ref):
		path = "/workspaces/" + p.workspace + "/work-items/" + strings.ToUpper(ref) + "/"
	case slugRE.MatchString(ref):
		path = p.projectPath() + "/work-items/" + ref + "/"
	default:
		return tracker.Task{}, fmt.Errorf("task %s not found: not a ticket or a Plane id", ref)
	}
	var w workItem
	if err := p.c.do(ctx, http.MethodGet, path, nil, nil, &w); err != nil {
		var e *apiError
		if errors.As(err, &e) && (e.Status == http.StatusNotFound || e.Status == http.StatusBadRequest) {
			return tracker.Task{}, fmt.Errorf("task %s not found in Plane", ref)
		}
		return tracker.Task{}, err
	}
	if pid := w.projectID(); pid != "" && pid != p.project {
		return tracker.Task{}, fmt.Errorf("task %s is in another Plane project", ref)
	}
	return p.toTask(w), nil
}

type planeComment struct {
	ID          string          `json:"id"`
	CommentHTML string          `json:"comment_html"`
	Access      string          `json:"access"`
	ActorID     string          `json:"actor_id"`
	Actor       json.RawMessage `json:"actor"`
	CreatedAt   string          `json:"created_at"`
}

func (c planeComment) author() (id, email, name string) {
	id = c.ActorID
	var a struct {
		ID          string `json:"id"`
		Email       string `json:"email"`
		DisplayName string `json:"display_name"`
	}
	if json.Unmarshal(c.Actor, &a) == nil {
		if a.ID != "" {
			id = a.ID
		}
		return id, a.Email, a.DisplayName
	}
	var s string
	if json.Unmarshal(c.Actor, &s) == nil && id == "" {
		id = s
	}
	return id, "", id
}

// Notes implements tracker.Tracker: one read of the comments per task.
func (p *plane) Notes(ctx context.Context, tasks []tracker.Task) ([]tracker.Note, error) {
	out := []tracker.Note{}
	if len(tasks) == 0 {
		return out, nil
	}
	if err := p.need(); err != nil {
		return nil, err
	}
	if err := p.needBots(); err != nil {
		return nil, err
	}
	for _, t := range tasks {
		if !slugRE.MatchString(t.ID) {
			return nil, fmt.Errorf("plane: task id %q is not a Plane id", t.ID)
		}
		err := p.c.list(ctx, p.projectPath()+"/work-items/"+t.ID+"/comments/", url.Values{"expand": {"actor"}}, func(r json.RawMessage) error {
			var c planeComment
			if err := json.Unmarshal(r, &c); err != nil {
				return err
			}
			id, email, name := c.author()
			out = append(out, tracker.Note{
				ID: c.ID, TaskID: t.ID, Author: name, AuthorKind: p.kind(id, email),
				Body: fromHTML(c.CommentHTML), CreatedAt: rfc3339(c.CreatedAt), Internal: strings.EqualFold(c.Access, "INTERNAL"),
			})
			return nil
		})
		if err != nil {
			return nil, err
		}
	}
	return out, nil
}

// AddNote implements tracker.Tracker. It asks for an internal comment and
// fails when Plane answers that the comment is not internal.
func (p *plane) AddNote(ctx context.Context, t tracker.Task, body string) error {
	if err := p.need(); err != nil {
		return err
	}
	if !slugRE.MatchString(t.ID) {
		return fmt.Errorf("plane: task id %q is not a Plane id", t.ID)
	}
	var got planeComment
	in := map[string]any{"comment_html": toHTML(body), "access": "INTERNAL"}
	if err := p.c.do(ctx, http.MethodPost, p.projectPath()+"/work-items/"+t.ID+"/comments/", nil, in, &got); err != nil {
		return err
	}
	if !strings.EqualFold(got.Access, "INTERNAL") {
		return fmt.Errorf("plane: comment %s on %s was saved with access %q, not INTERNAL: check it in Plane", got.ID, t.Ticket, got.Access)
	}
	return nil
}

// SetStatus implements tracker.Tracker: the state with that name.
func (p *plane) SetStatus(ctx context.Context, t tracker.Task, status, _ string) error {
	if err := p.load(ctx); err != nil {
		return err
	}
	if !slugRE.MatchString(t.ID) {
		return fmt.Errorf("plane: task id %q is not a Plane id", t.ID)
	}
	err := p.c.do(ctx, http.MethodPatch, p.projectPath()+"/work-items/"+t.ID+"/", nil, map[string]any{"state": status}, nil)
	var e *apiError
	if errors.As(err, &e) && e.Code == "workflow_transition_denied" {
		return fmt.Errorf("Plane's workflow does not allow %s -> %s for %s", t.Status, status, t.Ticket)
	}
	return err
}

// toHTML writes plain text as one paragraph per line.
func toHTML(s string) string {
	var b strings.Builder
	for _, line := range strings.Split(s, "\n") {
		b.WriteString("<p>" + html.EscapeString(line) + "</p>")
	}
	return b.String()
}

var (
	breakRE = regexp.MustCompile(`(?i)</p>\s*<p[^>]*>|<br\s*/?>`)
	tagRE   = regexp.MustCompile(`<[^>]*>`)
)

// fromHTML turns comment HTML back into plain text: one line per paragraph.
func fromHTML(s string) string {
	s = breakRE.ReplaceAllString(s, "\n")
	return html.UnescapeString(tagRE.ReplaceAllString(s, ""))
}

func rfc3339(s string) string {
	for _, layout := range []string{time.RFC3339Nano, "2006-01-02T15:04:05.999999", "2006-01-02 15:04:05"} {
		if t, err := time.Parse(layout, s); err == nil {
			return t.UTC().Format(time.RFC3339Nano)
		}
	}
	return s
}
