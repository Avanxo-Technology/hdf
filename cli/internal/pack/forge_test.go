package pack

import (
	"os"

	"github.com/Avanxo-Technology/hdf/cli/internal/config"
	"path/filepath"
	"strings"
	"testing"
)

// TestForgesRender renders the agent's base image for every forge. With
// HDF_RENDER_DIR set it keeps each in HDF_RENDER_DIR/<forge>, for CI to
// build the base image of every forge.
func TestForgesRender(t *testing.T) {
	for name, f := range forges {
		if f.TokenEnv == "" || f.TokenHelp == nil || len(f.Hosts) == 0 || f.Image == "" {
			t.Fatalf("forge %s: every field is needed", name)
		}
		files, base, err := renderAgent("site-a", name, AgentSpec{}, config.Hosts{})
		if err != nil {
			t.Fatalf("forge %s: %v", name, err)
		}
		if !strings.HasPrefix(base, "hdf-agent-base:"+name+"-") {
			t.Fatalf("forge %s: base tag %s", name, base)
		}
		df := string(files["base/Dockerfile"])
		if strings.Contains(df, "{{") || !strings.Contains(df, f.Image) {
			t.Fatalf("forge %s: Dockerfile\n%s", name, df)
		}
		if out := os.Getenv("HDF_RENDER_DIR"); out != "" {
			for rel, b := range files {
				if !strings.HasPrefix(rel, "base/") {
					continue
				}
				p := filepath.Join(out, name, rel)
				if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(p, b, 0o644); err != nil {
					t.Fatal(err)
				}
			}
		}
	}
	if _, err := forgeOf("bitbucket"); err == nil || !strings.Contains(err.Error(), "hdf supports github") {
		t.Fatalf("unknown forge: %v", err)
	}
}
