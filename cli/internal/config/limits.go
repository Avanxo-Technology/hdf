package config

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

// Limits is isolation.limits: the memory, processors, processes and time one
// agent environment may use. An empty field is not set.
type Limits struct {
	Memory     string `yaml:"memory" json:"memory"`           // such as 4g or 512m
	CPUs       string `yaml:"cpus" json:"cpus"`               // such as 2 or 1.5
	Processes  string `yaml:"processes" json:"processes"`     // a whole number
	MaxMinutes string `yaml:"max_minutes" json:"max_minutes"` // a whole number
}

// limit is one field: its key, how to read it, and an example.
type limit struct {
	key, example string
	field        func(*Limits) *string
	amount       func(string) (float64, bool)
}

var memoryRE = regexp.MustCompile(`^([1-9][0-9]*)([mg])$`)

func memory(s string) (float64, bool) {
	m := memoryRE.FindStringSubmatch(s)
	if m == nil {
		return 0, false
	}
	n, err := strconv.ParseFloat(m[1], 64)
	if m[2] == "g" {
		n *= 1024
	}
	return n, err == nil
}

func whole(s string) (float64, bool) {
	n, err := strconv.Atoi(s)
	return float64(n), err == nil && n > 0 && n <= 1_000_000
}

var decimalRE = regexp.MustCompile(`^[0-9]+(\.[0-9]+)?$`)

func decimal(s string) (float64, bool) {
	n, err := strconv.ParseFloat(s, 64)
	return n, err == nil && n > 0 && decimalRE.MatchString(s)
}

var limits = []limit{
	{"memory", "4g", func(l *Limits) *string { return &l.Memory }, memory},
	{"cpus", "2", func(l *Limits) *string { return &l.CPUs }, decimal},
	{"processes", "512", func(l *Limits) *string { return &l.Processes }, whole},
	{"max_minutes", "120", func(l *Limits) *string { return &l.MaxMinutes }, whole},
}

// mergeLimits takes each limit from the project, else from the organization.
// A project can only be stricter.
func mergeLimits(org, proj Limits) (Limits, error) {
	var out Limits
	for _, l := range limits {
		o, p := strings.TrimSpace(*l.field(&org)), strings.TrimSpace(*l.field(&proj))
		if o == "REQUIRED" {
			o = ""
		}
		if p == "REQUIRED" {
			p = ""
		}
		var amount [2]float64
		for i, v := range []string{o, p} {
			if v == "" {
				continue
			}
			n, ok := l.amount(v)
			if !ok {
				return out, fmt.Errorf("profile: isolation.limits.%s %q: use a value such as %s", l.key, v, l.example)
			}
			amount[i] = n
		}
		if o != "" && p != "" && amount[1] > amount[0] {
			return out, fmt.Errorf("profile: isolation.limits.%s %s is above the organization's %s: a project can only be stricter", l.key, p, o)
		}
		*l.field(&out) = firstStr(p, o)
	}
	return out, nil
}

// Missing names the limits that no profile sets, with an example of each.
func (l Limits) Missing() []string {
	var out []string
	for _, f := range limits {
		if *f.field(&l) == "" {
			out = append(out, f.key)
		}
	}
	return out
}

// Minutes is MaxMinutes as a number.
func (l Limits) Minutes() int { n, _ := strconv.Atoi(l.MaxMinutes); return n }
