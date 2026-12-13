package config

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"gopkg.in/yaml.v3"
)

// Hosts are what the profiles say about the hosts the agent may reach. The
// organization decides them in its profile; the HDF core only says that a
// project may not reach more than its organization allows (rule 38).
type Hosts struct {
	// OrgBound is true when the organization profile sets
	// isolation.network_allowlist: then each host of the project must equal
	// or match one of OrgEntries (`*` = any characters), as the core's
	// check-profile does (subset_glob). Without it a project adds any host.
	OrgBound   bool
	OrgEntries []string
	// Org and Project are the exact hosts of isolation.network_allowlist and
	// data.authorized_destinations of each profile. Patterns are left out:
	// they bound what projects may add, they open nothing.
	Org, Project []string
	// ProjectList is the project's isolation.network_allowlist as written.
	ProjectList []string
}

// rawHosts reads the two lists. A node, so that REQUIRED and a missing key
// can be told apart from a list.
type rawHosts struct {
	Isolation struct {
		NetworkAllowlist yaml.Node `yaml:"network_allowlist"`
	} `yaml:"isolation"`
	Data struct {
		AuthorizedDestinations yaml.Node `yaml:"authorized_destinations"`
	} `yaml:"data"`
}

func listOf(n yaml.Node) (list []string, set bool) {
	if n.Kind != yaml.SequenceNode {
		return nil, false
	}
	_ = n.Decode(&list)
	return list, true
}

// exact returns the hosts of entries that are hosts, not patterns.
func exact(entries ...[]string) []string {
	var out []string
	for _, l := range entries {
		for _, e := range l {
			if h, err := HostOf(e); err == nil && !slices.Contains(out, h) {
				out = append(out, h)
			}
		}
	}
	slices.Sort(out)
	return out
}

// LoadHosts reads the hosts of hdf/org-profile.yml and hdf/profile.yml.
func LoadHosts(projectDir string) (Hosts, error) {
	var org, proj rawHosts
	if err := readYAML(filepath.Join(projectDir, "hdf", "org-profile.yml"), &org); err != nil {
		return Hosts{}, err
	}
	if err := readYAML(filepath.Join(projectDir, "hdf", "profile.yml"), &proj); err != nil {
		return Hosts{}, err
	}
	var h Hosts
	h.OrgEntries, h.OrgBound = listOf(org.Isolation.NetworkAllowlist)
	orgDest, _ := listOf(org.Data.AuthorizedDestinations)
	h.ProjectList, _ = listOf(proj.Isolation.NetworkAllowlist)
	projDest, _ := listOf(proj.Data.AuthorizedDestinations)
	h.Org = exact(h.OrgEntries, orgDest)
	h.Project = exact(h.ProjectList, projDest)
	return h, nil
}

// Allows reports whether the organization lets a project add host, and the
// entry that allows it.
func (h Hosts) Allows(host string) (bool, string) {
	if !h.OrgBound {
		return true, ""
	}
	for _, e := range h.OrgEntries {
		re := "^" + strings.ReplaceAll(regexp.QuoteMeta(e), `\*`, ".*") + "$"
		if ok, _ := regexp.MatchString(re, host); ok {
			return true, e
		}
	}
	return false, ""
}

var hostRE = regexp.MustCompile(`^([a-z0-9]([a-z0-9-]*[a-z0-9])?\.)+[a-z]([a-z0-9-]*[a-z0-9])?$`)

// HostOf returns the host of a URL or host name: scheme, user, path, query
// and port removed, in lower case. A pattern (`*`) is not a host.
func HostOf(s string) (string, error) {
	h := strings.ToLower(strings.TrimSpace(s))
	if _, rest, ok := strings.Cut(h, "://"); ok {
		h = rest
	}
	if i := strings.IndexAny(h, "/?#"); i >= 0 {
		h = h[:i]
	}
	if i := strings.LastIndex(h, "@"); i >= 0 {
		h = h[i+1:]
	}
	if i := strings.Index(h, ":"); i >= 0 {
		h = h[:i]
	}
	h = strings.TrimSuffix(h, ".")
	if strings.Contains(h, "*") {
		return "", fmt.Errorf("%q is a pattern, not a host", s)
	}
	if !hostRE.MatchString(h) {
		return "", fmt.Errorf("%q is not a host name such as cdn.example.com", s)
	}
	return h, nil
}

const allowlistNote = "  # hosts the agent may reach (hdf firewall)"

// SetProjectHosts writes list as isolation.network_allowlist of
// hdf/profile.yml. It keeps the rest of the file as it is, comments
// included, and checks the result.
func SetProjectHosts(projectDir string, list []string) error {
	path := filepath.Join(projectDir, "hdf", "profile.yml")
	b, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("profile: %w", err)
	}
	text, ok := setListLines(string(b), list)
	if !ok {
		if text, err = setListNode(b, list); err != nil {
			return fmt.Errorf("%s: %w", path, err)
		}
	}
	st, err := os.Stat(path)
	if err != nil {
		return err
	}
	if err := os.WriteFile(path, []byte(text), st.Mode().Perm()); err != nil {
		return err
	}
	got, err := LoadHosts(projectDir)
	if err == nil && !slices.Equal(got.ProjectList, list) && !(len(got.ProjectList) == 0 && len(list) == 0) {
		err = fmt.Errorf("the list reads back as %q", got.ProjectList)
	}
	if err != nil {
		_ = os.WriteFile(path, b, st.Mode().Perm())
		return fmt.Errorf("%s: could not write isolation.network_allowlist (%v): add it by hand", path, err)
	}
	return nil
}

func flowList(list []string) string {
	q := make([]string, len(list))
	for i, h := range list {
		q[i] = h
		if strings.ContainsAny(h, "*:#,[]{}") {
			q[i] = `"` + h + `"`
		}
	}
	return "[" + strings.Join(q, ", ") + "]"
}

// setListLines edits the file's lines for the usual layouts: an isolation
// block (or none) with the list on one line, as a block list, or missing.
// It reports false for a layout it does not handle.
func setListLines(text string, list []string) (string, bool) {
	lines := strings.Split(text, "\n")
	at := -1
	for i, l := range lines {
		if rest, found := strings.CutPrefix(l, "isolation:"); found {
			if rest = strings.TrimSpace(rest); rest != "" && !strings.HasPrefix(rest, "#") {
				return "", false // a flow mapping
			}
			at = i
			break
		}
	}
	if at < 0 {
		return strings.TrimRight(text, "\n") + "\n\nisolation:\n  network_allowlist: " + flowList(list) + allowlistNote + "\n", true
	}
	end, indent := len(lines), ""
	for i := at + 1; i < len(lines); i++ {
		t := strings.TrimLeft(lines[i], " ")
		if t == "" || strings.HasPrefix(t, "#") {
			continue
		}
		n := len(lines[i]) - len(t)
		if n == 0 {
			end = i
			break
		}
		if indent == "" {
			indent = lines[i][:n]
		}
	}
	if indent == "" {
		indent = "  "
	}
	key := -1
	for i := at + 1; i < end; i++ {
		if strings.HasPrefix(lines[i], indent+"network_allowlist:") {
			key = i
			break
		}
	}
	out := append([]string{}, lines[:at+1]...)
	if key < 0 {
		out = append(out, indent+"network_allowlist: "+flowList(list)+allowlistNote)
		out = append(out, lines[at+1:]...)
		return strings.Join(out, "\n"), true
	}
	rest := strings.TrimSpace(strings.TrimPrefix(lines[key], indent+"network_allowlist:"))
	value, comment, _ := strings.Cut(rest, "#")
	value = strings.TrimSpace(value)
	if comment != "" {
		comment = "  #" + comment
	}
	stop := key + 1
	switch {
	case strings.HasPrefix(value, "[") && strings.HasSuffix(value, "]"):
	case value == "":
		// A block list: its items are the deeper lines that follow.
		for stop < end {
			t := strings.TrimLeft(lines[stop], " ")
			if t != "" && !strings.HasPrefix(t, "#") && (len(lines[stop])-len(t) < len(indent) || !strings.HasPrefix(t, "-")) {
				break
			}
			stop++
		}
	default:
		return "", false
	}
	out = append(out, lines[at+1:key]...)
	out = append(out, indent+"network_allowlist: "+flowList(list)+comment)
	out = append(out, lines[stop:]...)
	return strings.Join(out, "\n"), true
}

// setListNode edits the YAML tree: for layouts setListLines does not handle.
// Comments stay; spacing may change.
func setListNode(b []byte, list []string) (string, error) {
	var doc yaml.Node
	if err := yaml.Unmarshal(b, &doc); err != nil {
		return "", err
	}
	if doc.Kind != yaml.DocumentNode || len(doc.Content) == 0 || doc.Content[0].Kind != yaml.MappingNode {
		return "", errors.New("the profile is not a mapping")
	}
	child := func(m *yaml.Node, key string, kind yaml.Kind) *yaml.Node {
		for i := 0; i+1 < len(m.Content); i += 2 {
			if m.Content[i].Value == key {
				return m.Content[i+1]
			}
		}
		n := &yaml.Node{Kind: kind}
		m.Content = append(m.Content, &yaml.Node{Kind: yaml.ScalarNode, Value: key}, n)
		return n
	}
	iso := child(doc.Content[0], "isolation", yaml.MappingNode)
	if iso.Kind != yaml.MappingNode {
		return "", errors.New("isolation is not a mapping")
	}
	seq := child(iso, "network_allowlist", yaml.SequenceNode)
	seq.Kind, seq.Tag, seq.Value, seq.Style = yaml.SequenceNode, "!!seq", "", yaml.FlowStyle
	seq.Content = nil
	for _, h := range list {
		seq.Content = append(seq.Content, &yaml.Node{Kind: yaml.ScalarNode, Value: h})
	}
	var out bytes.Buffer
	enc := yaml.NewEncoder(&out)
	enc.SetIndent(2)
	if err := enc.Encode(&doc); err != nil {
		return "", err
	}
	return out.String(), nil
}
