package infra

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/Avanxo-Technology/hdf/cli/internal/sys"
)

// Runs against the local Docker with hdftest-* names. Enable with HDF_DOCKER_TESTS=1.
func TestInfraDocker(t *testing.T) {
	if os.Getenv("HDF_DOCKER_TESTS") != "1" {
		t.Skip("set HDF_DOCKER_TESTS=1 to run against Docker")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	names := Names{Network: "hdftest-agents", Mongo: "hdftest-mongo", Redis: "hdftest-redis",
		MongoVolume: "hdftest-mongo-data", RedisVolume: "hdftest-redis-data"}
	cleanup := func() {
		for _, a := range [][]string{
			{"rm", "-f", names.Mongo, names.Redis, "hdftest-src"},
			{"volume", "rm", "-f", names.MongoVolume, names.RedisVolume},
			{"network", "rm", names.Network},
		} {
			_ = exec.Command("docker", a...).Run()
		}
	}
	cleanup()
	t.Cleanup(cleanup)

	out := &bytes.Buffer{}
	in := &Infra{R: sys.Exec{}, Dir: t.TempDir(), Out: out, Names: &names}
	logs := func() string {
		var b strings.Builder
		for _, c := range []string{names.Mongo, names.Redis} {
			o, _ := exec.Command("docker", "logs", "--tail", "30", c).CombinedOutput()
			b.WriteString("--- " + c + "\n" + string(o))
		}
		return b.String()
	}
	if err := in.Up(ctx); err != nil {
		t.Fatalf("up: %v\n%s\n%s", err, out, logs())
	}
	if err := in.Up(ctx); err != nil {
		t.Fatalf("second up: %v\n%s", err, logs())
	}
	internal, _ := exec.Command("docker", "network", "inspect", "-f", "{{.Internal}}", names.Network).Output()
	if strings.TrimSpace(string(internal)) != "true" {
		t.Fatalf("network must be internal, got %q", internal)
	}

	a := Project{Name: "proj-a", DB: "proj-a", KeyPrefix: "proj-a:", MongoUser: "proj-a-agent", MongoPassword: "pa1", RedisUser: "proj-a-agent", RedisPassword: "ra1"}
	b := Project{Name: "proj-b", DB: "proj-b", KeyPrefix: "proj-b:", MongoUser: "proj-b-agent", MongoPassword: "pb1", RedisUser: "proj-b-agent", RedisPassword: "rb1"}
	for _, p := range []Project{a, b, a} {
		if err := in.Provision(ctx, p); err != nil {
			t.Fatalf("provision %s: %v", p.Name, err)
		}
	}

	redisAs := func(user, pass string, cmds ...string) string {
		input := "AUTH " + user + " " + pass + "\n" + strings.Join(cmds, "\n") + "\n"
		cmd := exec.Command("docker", "exec", "-i", names.Redis, "redis-cli")
		cmd.Stdin = strings.NewReader(input)
		o, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("redis-cli: %v %s", err, o)
		}
		return string(o)
	}
	got := redisAs("proj-a-agent", "ra1", "SET proj-a:agent:page:home x", "GET proj-a:agent:page:home", "SET proj-b:x y", "FLUSHALL", "KEYS *")
	for _, want := range []string{"OK", "x", "NOPERM"} {
		if !strings.Contains(got, want) {
			t.Fatalf("redis as proj-a: missing %q in\n%s", want, got)
		}
	}
	if strings.Count(got, "NOPERM") != 3 {
		t.Fatalf("other prefix, FLUSHALL and KEYS must all be denied:\n%s", got)
	}
	if got := redisAs("default", "", "PING"); !strings.Contains(got, "WRONGPASS") {
		t.Fatalf("the default user must be off:\n%s", got)
	}
	// ACL SAVE persisted the users: they survive a restart.
	if err := exec.Command("docker", "restart", names.Redis).Run(); err != nil {
		t.Fatal(err)
	}
	time.Sleep(2 * time.Second)
	if got := redisAs("proj-b-agent", "rb1", "SET proj-b:k v"); !strings.Contains(got, "OK") {
		t.Fatalf("proj-b user lost after restart:\n%s", got)
	}

	mongoAs := func(user, pass, script string) string {
		full := `const c = connect("mongodb://` + user + `:` + pass + `@localhost:27017/admin");` + "\n" + script
		cmd := exec.Command("docker", "exec", "-i", names.Mongo, "sh", "-c", `f=$(mktemp); cat > "$f"; mongosh --nodb --quiet "$f" 2>&1; rm -f "$f"`)
		cmd.Stdin = strings.NewReader(full)
		o, _ := cmd.CombinedOutput()
		return string(o)
	}
	got = mongoAs("proj-a-agent", "pa1", `c.getSiblingDB("proj-a").pages.insertOne({p:1}); print("A_OK " + c.getSiblingDB("proj-a").pages.countDocuments());
try { c.getSiblingDB("proj-b").pages.findOne(); print("B_READ"); } catch (e) { print("B_DENIED " + e.codeName); }`)
	if !strings.Contains(got, "A_OK 1") || !strings.Contains(got, "B_DENIED Unauthorized") {
		t.Fatalf("mongo isolation:\n%s", got)
	}

	// Seed from a source Mongo without auth, as a local gosite-mongo runs.
	if o, err := exec.Command("docker", "run", "-d", "--name", "hdftest-src", MongoImage).CombinedOutput(); err != nil {
		t.Fatalf("source mongo: %v %s", err, o)
	}
	var data string
	for i := 0; i < 60; i++ {
		_ = exec.Command("docker", "exec", "hdftest-src", "mongosh", "--quiet", "mongodb://localhost:27017/src", "--eval",
			`db.items.deleteMany({}); db.items.insertMany([{_id: 1, when: new Date("2026-12-01T00:00:00Z")}, {_id: 2, n: NumberLong(5)}]); db.tags.insertOne({t: "x"})`).Run()
		var err error
		data, err = in.Export(ctx, "hdftest-src", "src")
		if err == nil && strings.Count(data, "\n") == 3 {
			break
		}
		time.Sleep(time.Second)
	}
	if strings.Count(data, "\n") != 3 {
		t.Fatalf("export: %q", data)
	}
	n, err := in.Seed(ctx, a, data)
	if err != nil || n != 2 {
		t.Fatalf("seed: n=%d err=%v", n, err)
	}
	got = mongoAs("proj-a-agent", "pa1", `const d = c.getSiblingDB("proj-a"); const i = d.items.findOne({_id: 1});
print("SEED " + d.items.countDocuments() + " " + d.tags.countDocuments() + " " + (i.when instanceof Date) + " " + d.pages.countDocuments());`)
	if !strings.Contains(got, "SEED 2 1 true 1") {
		t.Fatalf("seeded data (types must survive; other collections stay):\n%s", got)
	}
	// Seeding proj-b with proj-a's user is impossible: Seed uses the target's own user.
	if _, err := in.Seed(ctx, Project{Name: "proj-b", DB: "proj-b", KeyPrefix: "proj-b:", MongoUser: "proj-a-agent", MongoPassword: "pa1", RedisUser: "x", RedisPassword: "y"}, data); err == nil {
		t.Fatal("seeding another project's database with this user must fail")
	}

	if err := in.Deprovision(ctx, a, true); err != nil {
		t.Fatalf("deprovision: %v", err)
	}
	if got := mongoAs("proj-a-agent", "pa1", `print("CONNECTED");`); strings.Contains(got, "CONNECTED") {
		t.Fatalf("proj-a mongo user must be gone:\n%s", got)
	}
	if got := redisAs("proj-a-agent", "ra1", "PING"); !strings.Contains(got, "WRONGPASS") {
		t.Fatalf("proj-a redis user must be gone:\n%s", got)
	}
	if err := in.Deprovision(ctx, a, true); err != nil {
		t.Fatalf("second deprovision must be a no-op: %v", err)
	}
	if !in.Status(ctx) {
		t.Fatalf("status:\n%s", out)
	}
	if err := in.Down(ctx); err != nil {
		t.Fatal(err)
	}
	if in.Status(ctx) {
		t.Fatal("status must report stopped services after down")
	}
	if err := in.Up(ctx); err != nil {
		t.Fatalf("up after down: %v", err)
	}
	if got := redisAs("proj-b-agent", "rb1", "GET proj-b:k"); !strings.Contains(got, "v") {
		t.Fatalf("data must survive down/up:\n%s", got)
	}
}
