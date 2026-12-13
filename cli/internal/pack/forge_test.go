package pack

import (
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestForgesRender renders the agent's .devcontainer for every forge. With
// HDF_RENDER_DIR set it keeps each in HDF_RENDER_DIR/<forge>, for CI to
// build the image of every forge.
func TestForgesRender(t *testing.T) {
	for name, f := range forges {
		if f.TokenEnv == "" || f.TokenHelp == nil || len(f.Hosts) == 0 || f.Image == "" {
			t.Fatalf("forge %s: every field is needed", name)
		}
		dir := t.TempDir()
		if out := os.Getenv("HDF_RENDER_DIR"); out != "" {
			dir = filepath.Join(out, name)
		}
		g := &Gosite{Out: io.Discard}
		data := tmplData{Name: "site-a", GoVersion: "1.26", Network: "net", MongoHost: "mongo", RedisHost: "redis", Forge: name, ForgeImage: f.Image}
		if err := g.render(dir, data, true); err != nil {
			t.Fatalf("forge %s: %v", name, err)
		}
		b, err := os.ReadFile(filepath.Join(dir, ".devcontainer", "Dockerfile"))
		if err != nil || strings.Contains(string(b), "{{") || !strings.Contains(string(b), f.Image) {
			t.Fatalf("forge %s: Dockerfile %v\n%s", name, err, b)
		}
	}
	if _, err := forgeOf("bitbucket"); err == nil || !strings.Contains(err.Error(), "hdf supports github") {
		t.Fatalf("unknown forge: %v", err)
	}
}
