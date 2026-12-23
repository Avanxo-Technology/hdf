package config

import (
	"strings"
	"testing"
)

func TestLimits(t *testing.T) {
	org := Limits{Memory: "4g", CPUs: "2", Processes: "512", MaxMinutes: "120"}
	for _, c := range []struct {
		name      string
		org, proj Limits
		want      Limits
		err       string
	}{
		{"organization only", org, Limits{}, org, ""},
		{"stricter project", org, Limits{Memory: "512m", CPUs: "1.5"}, Limits{Memory: "512m", CPUs: "1.5", Processes: "512", MaxMinutes: "120"}, ""},
		{"above the organization", org, Limits{Memory: "8g"}, Limits{}, "a project can only be stricter"},
		{"not a size", Limits{}, Limits{Memory: "lots"}, Limits{}, "isolation.limits.memory"},
		{"no time", Limits{}, Limits{MaxMinutes: "0"}, Limits{}, "isolation.limits.max_minutes"},
		{"not a number", Limits{}, Limits{CPUs: "NaN"}, Limits{}, "isolation.limits.cpus"},
		{"not set yet", Limits{Memory: "REQUIRED"}, Limits{}, Limits{}, ""},
	} {
		got, err := mergeLimits(c.org, c.proj)
		if c.err != "" {
			if err == nil || !strings.Contains(err.Error(), c.err) {
				t.Errorf("%s: %v", c.name, err)
			}
			continue
		}
		if err != nil || got != c.want {
			t.Errorf("%s: %+v, %v", c.name, got, err)
		}
	}
	if m := (Limits{Memory: "4g"}).Missing(); strings.Join(m, " ") != "cpus processes max_minutes" {
		t.Errorf("missing %v", m)
	}
}
