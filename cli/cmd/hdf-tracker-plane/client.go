package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// client calls the Plane REST API v2 with a personal token (X-Api-Key).
type client struct {
	Base  string // https://<host>/api/v2
	Token string
	HTTP  *http.Client
	// Sleep waits before a retry (time.Sleep when nil).
	Sleep func(time.Duration)
}

// apiError is an answer of Plane other than 2xx.
type apiError struct {
	Status int
	Code   string
	Msg    string
}

func (e *apiError) Error() string {
	s := fmt.Sprintf("plane: HTTP %d", e.Status)
	if e.Code != "" {
		s += " " + e.Code
	}
	if e.Msg != "" {
		s += ": " + e.Msg
	}
	return s
}

func (c *client) do(ctx context.Context, method, path string, q url.Values, in, out any) error {
	if c.Token == "" {
		return errors.New("no Plane token: set " + tokenEnv)
	}
	var body []byte
	if in != nil {
		b, err := json.Marshal(in)
		if err != nil {
			return err
		}
		body = b
	}
	u := c.Base + path
	if len(q) > 0 {
		u += "?" + q.Encode()
	}
	for try := 0; ; try++ {
		req, err := http.NewRequestWithContext(ctx, method, u, bytes.NewReader(body))
		if err != nil {
			return err
		}
		req.Header.Set("X-Api-Key", c.Token)
		req.Header.Set("Accept", "application/json")
		if in != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		resp, err := c.HTTP.Do(req)
		if err != nil {
			return fmt.Errorf("plane: %w", err)
		}
		raw, err := io.ReadAll(io.LimitReader(resp.Body, 16<<20))
		resp.Body.Close()
		if err != nil {
			return fmt.Errorf("plane: %w", err)
		}
		if resp.StatusCode == http.StatusTooManyRequests && try < 3 {
			wait := 5 * time.Second
			if s, err := strconv.Atoi(resp.Header.Get("Retry-After")); err == nil && s >= 0 && s <= 60 {
				wait = time.Duration(s) * time.Second
			}
			c.sleep(wait)
			continue
		}
		if resp.StatusCode < 200 || resp.StatusCode > 299 {
			e := &apiError{Status: resp.StatusCode}
			var m struct {
				Error  string `json:"error"`
				Detail string `json:"detail"`
				Code   string `json:"code"`
			}
			if json.Unmarshal(raw, &m) == nil {
				e.Code, e.Msg = m.Code, strings.TrimSpace(m.Error+" "+m.Detail)
			}
			return e
		}
		if out == nil || len(raw) == 0 {
			return nil
		}
		if err := json.Unmarshal(raw, out); err != nil {
			return fmt.Errorf("plane %s %s: unexpected reply: %w", method, path, err)
		}
		return nil
	}
}

func (c *client) sleep(d time.Duration) {
	if c.Sleep != nil {
		c.Sleep(d)
		return
	}
	time.Sleep(d)
}

const perPage = 100

// list reads every page of a list endpoint and gives each row to add.
// Plane answers {data|results, total_count} pages, or a plain array.
func (c *client) list(ctx context.Context, path string, q url.Values, add func(json.RawMessage) error) error {
	if q == nil {
		q = url.Values{}
	}
	q.Set("per_page", strconv.Itoa(perPage))
	for offset, page := 0, 0; page < 200; page++ {
		q.Set("offset", strconv.Itoa(offset))
		var raw json.RawMessage
		if err := c.do(ctx, http.MethodGet, path, q, nil, &raw); err != nil {
			return err
		}
		var rows []json.RawMessage
		total := -1
		if err := json.Unmarshal(raw, &rows); err != nil {
			var env struct {
				Data    []json.RawMessage `json:"data"`
				Results []json.RawMessage `json:"results"`
				Total   *int              `json:"total_count"`
			}
			if err := json.Unmarshal(raw, &env); err != nil {
				return fmt.Errorf("plane %s: unexpected list: %w", path, err)
			}
			rows = append(env.Data, env.Results...)
			if env.Total != nil {
				total = *env.Total
			}
		} else {
			total = len(rows) // a plain array is the whole list
		}
		for _, r := range rows {
			if err := add(r); err != nil {
				return err
			}
		}
		offset += len(rows)
		if len(rows) < perPage || (total >= 0 && offset >= total) {
			return nil
		}
	}
	return fmt.Errorf("plane %s: more than %d pages", path, 200)
}
