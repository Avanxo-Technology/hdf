package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"time"
)

// fakePlane is an in-memory Plane API v2, as its documentation describes
// it: X-Api-Key, offset pages {data, total_count}, states by name.
type fakePlane struct {
	Server *httptest.Server
	Token  string
	Me     map[string]any
	// Public makes the server save every comment as EXTERNAL.
	Public bool
	// Throttle answers 429 to that many requests first.
	Throttle int
	// Deny refuses every state change with workflow_transition_denied.
	Deny bool

	mu       sync.Mutex
	Items    []map[string]any
	States   []map[string]any
	Comments map[string][]map[string]any
	Requests []string
}

const (
	ws      = "acme"
	project = "p-1"
)

func newFakePlane(token string) *fakePlane {
	f := &fakePlane{
		Token: token,
		Me:    map[string]any{"id": "u-agent", "email": "agent@example.test", "display_name": "agent"},
		States: []map[string]any{
			{"id": "s-todo", "name": "Todo", "group": "unstarted"},
			{"id": "s-doing", "name": "In Progress", "group": "started"},
			{"id": "s-done", "name": "Done", "group": "completed"},
		},
		Comments: map[string][]map[string]any{},
	}
	f.Server = httptest.NewServer(http.HandlerFunc(f.handle))
	return f
}

func (f *fakePlane) item(id string) map[string]any {
	for _, it := range f.Items {
		if it["id"] == id {
			return it
		}
	}
	return nil
}

func page(w http.ResponseWriter, r *http.Request, rows []map[string]any) {
	n, _ := strconv.Atoi(r.URL.Query().Get("per_page"))
	off, _ := strconv.Atoi(r.URL.Query().Get("offset"))
	if n <= 0 {
		n = 20
	}
	end := min(off+n, len(rows))
	if off > len(rows) {
		off = len(rows)
	}
	_ = json.NewEncoder(w).Encode(map[string]any{"data": rows[off:end], "total_count": len(rows)})
}

func (f *fakePlane) handle(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.Requests = append(f.Requests, r.Method+" "+r.URL.Path)
	w.Header().Set("Content-Type", "application/json")
	if f.Throttle > 0 {
		f.Throttle--
		w.Header().Set("Retry-After", "1")
		w.WriteHeader(http.StatusTooManyRequests)
		return
	}
	if r.Header.Get("X-Api-Key") != f.Token {
		w.WriteHeader(http.StatusUnauthorized)
		_ = json.NewEncoder(w).Encode(map[string]any{"detail": "Invalid token"})
		return
	}
	notFound := func() { w.WriteHeader(http.StatusNotFound); _, _ = w.Write([]byte(`{"error":"not found"}`)) }
	p := strings.TrimPrefix(r.URL.Path, "/api/v2")
	proj := "/workspaces/" + ws + "/projects/" + project
	switch {
	case p == "/users/me/":
		_ = json.NewEncoder(w).Encode(f.Me)
	case p == proj+"/":
		_ = json.NewEncoder(w).Encode(map[string]any{"id": project, "identifier": "ABC"})
	case p == proj+"/states/":
		page(w, r, f.States)
	case p == proj+"/work-items/" && r.Method == http.MethodGet:
		page(w, r, f.Items)
	case strings.HasPrefix(p, "/workspaces/"+ws+"/work-items/"):
		ref := strings.Trim(strings.TrimPrefix(p, "/workspaces/"+ws+"/work-items/"), "/")
		for _, it := range f.Items {
			if fmt.Sprintf("ABC-%v", it["sequence_id"]) == ref {
				_ = json.NewEncoder(w).Encode(it)
				return
			}
		}
		notFound()
	case strings.HasPrefix(p, proj+"/work-items/"):
		rest := strings.Split(strings.Trim(strings.TrimPrefix(p, proj+"/work-items/"), "/"), "/")
		it := f.item(rest[0])
		if it == nil {
			notFound()
			return
		}
		switch {
		case len(rest) == 1 && r.Method == http.MethodGet:
			_ = json.NewEncoder(w).Encode(it)
		case len(rest) == 1 && r.Method == http.MethodPatch:
			var in map[string]any
			_ = json.NewDecoder(r.Body).Decode(&in)
			if f.Deny {
				w.WriteHeader(http.StatusForbidden)
				_, _ = w.Write([]byte(`{"error":"transition not allowed","code":"workflow_transition_denied"}`))
				return
			}
			for _, s := range f.States {
				if strings.EqualFold(s["name"].(string), fmt.Sprint(in["state"])) {
					it["state_id"] = s["id"]
					_ = json.NewEncoder(w).Encode(it)
					return
				}
			}
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"error":"unknown state"}`))
		case len(rest) == 2 && rest[1] == "comments" && r.Method == http.MethodGet:
			page(w, r, f.Comments[rest[0]])
		case len(rest) == 2 && rest[1] == "comments" && r.Method == http.MethodPost:
			var in map[string]any
			_ = json.NewDecoder(r.Body).Decode(&in)
			access, _ := in["access"].(string)
			if access == "" || f.Public {
				access = "EXTERNAL"
			}
			c := map[string]any{"id": fmt.Sprintf("c-%d", len(f.Comments[rest[0]])+1), "comment_html": in["comment_html"], "access": access,
				"actor_id": f.Me["id"], "actor": map[string]any{"id": f.Me["id"], "display_name": f.Me["display_name"]},
				"created_at": time.Date(2026, 12, 12, 10, 0, 0, 123000, time.UTC).Format("2006-01-02T15:04:05.999999Z07:00")}
			f.Comments[rest[0]] = append(f.Comments[rest[0]], c)
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(c)
		default:
			notFound()
		}
	default:
		notFound()
	}
}
