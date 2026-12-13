// Package infra runs the shared agent infrastructure: one Mongo and one Redis
// on the Docker network hdf-agents, separate from any developer stack, with
// one Mongo user and one Redis ACL user per project.
package infra

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/Avanxo-Technology/hdf/cli/internal/config"
	"github.com/Avanxo-Technology/hdf/cli/internal/engine"
	"github.com/Avanxo-Technology/hdf/cli/internal/sys"
)

// Pinned images and admin user names of the shared infrastructure.
const (
	MongoImage = "mongo:8.0.38"
	RedisImage = "redis:7.4.12-alpine"
	mongoRoot  = "hdfroot"
	redisAdmin = "hdfadmin"
)

// Names are the Docker names of the infrastructure. Projects reach Mongo and
// Redis by these container names on the network.
type Names struct {
	Network, Mongo, Redis, MongoVolume, RedisVolume string
}

// DefaultNames is what agent stacks expect (see the gosite pack templates).
var DefaultNames = NamesWithPrefix("hdf")

// NamesWithPrefix gives the names of an infrastructure set apart by prefix,
// so a test can run next to the real one.
func NamesWithPrefix(p string) Names {
	return Names{
		Network: p + "-agents", Mongo: p + "-agent-mongo", Redis: p + "-agent-redis",
		MongoVolume: p + "-agent-mongo-data", RedisVolume: p + "-agent-redis-data",
	}
}

// NamesFromEnv uses HDF_INFRA_PREFIX when set, else the default names.
func NamesFromEnv() (Names, error) {
	p := os.Getenv("HDF_INFRA_PREFIX")
	if p == "" {
		return DefaultNames, nil
	}
	if !prefixRE.MatchString(p) {
		return Names{}, fmt.Errorf("HDF_INFRA_PREFIX %q: use lowercase letters, digits and dashes", p)
	}
	return NamesWithPrefix(p), nil
}

var prefixRE = regexp.MustCompile(`^[a-z][a-z0-9-]{0,20}$`)

// Infra manages the shared agent infrastructure.
type Infra struct {
	R   sys.Runner
	Dir string // config directory holding infra.env
	Out io.Writer
	// Wait bounds how long Up waits for the services (default 90s).
	Wait time.Duration
	// Names defaults to DefaultNames.
	Names *Names
	// Engine runs the containers; the zero value is engine.Default.
	Engine engine.Engine
}

func (i *Infra) n() Names {
	if i.Names != nil {
		return *i.Names
	}
	return DefaultNames
}

// Project is one project's slice of the infrastructure.
type Project struct {
	Name          string
	DB            string
	KeyPrefix     string // Redis keys the project may use: <KeyPrefix>*
	MongoUser     string
	MongoPassword string
	RedisUser     string
	RedisPassword string
}

func (i *Infra) secrets() (*config.EnvFile, error) {
	path := filepath.Join(i.Dir, "infra.env")
	e, err := config.ReadEnv(path)
	if err != nil {
		return nil, err
	}
	if len(e.Header) == 0 {
		e.Header = []string{"# Shared agent infrastructure (hdf). Admin credentials: never give them to an agent."}
	}
	e.Default("HDF_MONGO_ROOT_PASSWORD", config.Secret(24))
	e.Default("HDF_REDIS_ADMIN_PASSWORD", config.Secret(24))
	return e, e.Write(path)
}

func (i *Infra) docker(ctx context.Context, stdin io.Reader, args ...string) (string, error) {
	return i.R.Run(ctx, stdin, i.Engine.Or().Bin, args...)
}

func (i *Infra) exists(ctx context.Context, kind, name string) bool {
	_, err := i.docker(ctx, nil, kind, "inspect", name)
	return err == nil
}

func (i *Infra) running(ctx context.Context, name string) (exists, running bool) {
	out, err := i.docker(ctx, nil, "container", "inspect", "-f", "{{.State.Running}}", name)
	if err != nil {
		return false, false
	}
	return true, strings.TrimSpace(out) == "true"
}

// Up creates or starts the network, Mongo and Redis, and waits until both answer.
func (i *Infra) Up(ctx context.Context) error {
	sec, err := i.secrets()
	if err != nil {
		return err
	}
	if !i.exists(ctx, "network", i.n().Network) {
		// internal: Mongo and Redis cannot reach the internet. Agent containers
		// also join their own network for outbound traffic.
		if _, err := i.docker(ctx, nil, "network", "create", "--internal", "--label", "hdf.infra=1", i.n().Network); err != nil {
			return err
		}
		i.say("created network %s", i.n().Network)
	}
	mongoEnv := filepath.Join(i.Dir, "mongo-init.env")
	init := &config.EnvFile{Values: map[string]string{}, Header: []string{"# Read by docker for the first start of hdf-agent-mongo."}}
	init.Set("MONGO_INITDB_ROOT_USERNAME", mongoRoot)
	init.Set("MONGO_INITDB_ROOT_PASSWORD", sec.Values["HDF_MONGO_ROOT_PASSWORD"])
	if err := init.Write(mongoEnv); err != nil {
		return err
	}
	if err := i.ensure(ctx, i.n().Mongo, []string{
		"run", "-d", "--name", i.n().Mongo, "--network", i.n().Network, "--restart", "unless-stopped",
		"--label", "hdf.infra=1", "-v", i.n().MongoVolume + ":/data/db", "--env-file", mongoEnv, MongoImage,
	}); err != nil {
		return err
	}
	if exists, _ := i.running(ctx, i.n().Redis); !exists {
		acl := fmt.Sprintf("user default off\nuser %s on #%s ~* &* +@all\n", redisAdmin, sha(sec.Values["HDF_REDIS_ADMIN_PASSWORD"]))
		if _, err := i.docker(ctx, strings.NewReader(acl), "run", "--rm", "-i", "-v", i.n().RedisVolume+":/data", "--entrypoint", "sh", RedisImage,
			"-c", "test -s /data/users.acl || cat > /data/users.acl"); err != nil {
			return err
		}
	}
	if err := i.ensure(ctx, i.n().Redis, []string{
		"run", "-d", "--name", i.n().Redis, "--network", i.n().Network, "--restart", "unless-stopped",
		"--label", "hdf.infra=1", "-v", i.n().RedisVolume + ":/data", RedisImage,
		"redis-server", "--aclfile", "/data/users.acl", "--appendonly", "yes",
	}); err != nil {
		return err
	}
	return i.waitReady(ctx, sec)
}

func (i *Infra) ensure(ctx context.Context, name string, run []string) error {
	exists, running := i.running(ctx, name)
	switch {
	case running:
		return nil
	case exists:
		_, err := i.docker(ctx, nil, "start", name)
		if err == nil {
			i.say("started %s", name)
		}
		return err
	}
	_, err := i.docker(ctx, nil, run...)
	if err == nil {
		i.say("created %s", name)
	}
	return err
}

func (i *Infra) waitReady(ctx context.Context, sec *config.EnvFile) error {
	wait := i.Wait
	if wait == 0 {
		wait = 90 * time.Second
	}
	deadline := time.Now().Add(wait)
	var last error
	for time.Now().Before(deadline) {
		last = i.mongoFinal(ctx)
		if last == nil {
			_, last = i.mongo(ctx, sec, `print("HDF_OK");`)
		}
		if last == nil {
			_, last = i.redis(ctx, sec, "PING")
		}
		if last == nil {
			return nil
		}
		// Mongo also rejects the root user while its first start creates it,
		// so an authentication error is only final at the deadline.
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(time.Second):
		}
	}
	if strings.Contains(last.Error(), "Authentication failed") || strings.Contains(last.Error(), "WRONGPASS") {
		return fmt.Errorf("the infrastructure answers but rejects the credentials in %s (were its volumes created with other passwords?): %w",
			filepath.Join(i.Dir, "infra.env"), last)
	}
	return fmt.Errorf("the agent infrastructure did not answer in %s: %w", wait, last)
}

// Down stops Mongo and Redis. Volumes and data stay.
func (i *Infra) Down(ctx context.Context) error {
	for _, n := range []string{i.n().Redis, i.n().Mongo} {
		if exists, running := i.running(ctx, n); exists && running {
			if _, err := i.docker(ctx, nil, "stop", n); err != nil {
				return err
			}
			i.say("stopped %s", n)
		}
	}
	return nil
}

// Status prints whether each piece exists and runs.
func (i *Infra) Status(ctx context.Context) (allUp bool) {
	allUp = true
	if i.exists(ctx, "network", i.n().Network) {
		i.say("network %s: present", i.n().Network)
	} else {
		i.say("network %s: missing", i.n().Network)
		allUp = false
	}
	for _, n := range []string{i.n().Mongo, i.n().Redis} {
		exists, running := i.running(ctx, n)
		state := "missing"
		if exists {
			state = "stopped"
		}
		if running {
			state = "running"
		}
		if !running {
			allUp = false
		}
		i.say("%s: %s", n, state)
	}
	return allUp
}

// Provision creates or updates the project's Mongo user (readWrite on its own
// database only) and Redis ACL user (its own key prefix only). It is safe to
// run again with the same passwords.
func (i *Infra) Provision(ctx context.Context, p Project) error {
	if err := p.validate(); err != nil {
		return err
	}
	sec, err := i.secrets()
	if err != nil {
		return err
	}
	script := fmt.Sprintf(`
const roles = [{ role: "readWrite", db: %q }];
if (admin.getUser(%q)) { admin.updateUser(%q, { pwd: %q, roles: roles }); }
else { admin.createUser({ user: %q, pwd: %q, roles: roles }); }
print("HDF_OK");`, p.DB, p.MongoUser, p.MongoUser, p.MongoPassword, p.MongoUser, p.MongoPassword)
	if _, err := i.mongo(ctx, sec, script); err != nil {
		return fmt.Errorf("mongo user %s: %w", p.MongoUser, err)
	}
	if _, err := i.redis(ctx, sec,
		fmt.Sprintf("ACL SETUSER %s reset on #%s ~%s* resetchannels +@all -@dangerous", p.RedisUser, sha(p.RedisPassword), p.KeyPrefix),
		"ACL SAVE"); err != nil {
		return fmt.Errorf("redis user %s: %w", p.RedisUser, err)
	}
	return nil
}

// Deprovision removes the project's users, and its data when dropData is set.
func (i *Infra) Deprovision(ctx context.Context, p Project, dropData bool) error {
	if err := p.validate(); err != nil {
		return err
	}
	sec, err := i.secrets()
	if err != nil {
		return err
	}
	drop := ""
	if dropData {
		drop = fmt.Sprintf(`admin.getSiblingDB(%q).dropDatabase();`, p.DB)
	}
	script := fmt.Sprintf(`if (admin.getUser(%q)) { admin.dropUser(%q); } %s print("HDF_OK");`, p.MongoUser, p.MongoUser, drop)
	if _, err := i.mongo(ctx, sec, script); err != nil {
		return err
	}
	cmds := []string{"ACL DELUSER " + p.RedisUser, "ACL SAVE"}
	if dropData {
		cmds = append(cmds, fmt.Sprintf(`EVAL "local n=0 for _,k in ipairs(redis.call('KEYS', ARGV[1])) do redis.call('DEL', k) n=n+1 end return n" 0 %s*`, p.KeyPrefix))
	}
	_, err = i.redis(ctx, sec, cmds...)
	return err
}

// Seed replaces the project's collections with documents in hdf seed format:
// one JSON line per document, {"c": collection, "d": canonical EJSON}.
func (i *Infra) Seed(ctx context.Context, p Project, data string) (int, error) {
	if err := p.validate(); err != nil {
		return 0, err
	}
	name := "/tmp/hdf-seed-" + config.Secret(8) + ".ndjson"
	if _, err := i.docker(ctx, strings.NewReader(data), "exec", "-i", i.n().Mongo, "sh", "-c", "umask 077; cat > "+name); err != nil {
		return 0, err
	}
	// The import runs as the project's own user: it can only write its database.
	script := fmt.Sprintf(`
const c = connect("mongodb://" + encodeURIComponent(%q) + ":" + encodeURIComponent(%q) + "@localhost:27017/admin");
const t = c.getSiblingDB(%q);
const by = {};
const fs = require("fs");
const lines = fs.readFileSync(%q, "utf8").split("\n");
fs.unlinkSync(%q);
for (const l of lines) { if (!l.trim()) continue; const o = EJSON.parse(l); (by[o.c] = by[o.c] || []).push(o.d); }
for (const n of Object.keys(by)) { t.getCollection(n).drop(); t.getCollection(n).insertMany(by[n]); }
print("HDF_OK " + Object.keys(by).length);`, p.MongoUser, p.MongoPassword, p.DB, name, name)
	out, err := i.mongoAs(ctx, script)
	if err != nil {
		_, _ = i.docker(ctx, nil, "exec", i.n().Mongo, "rm", "-f", name)
		return 0, err
	}
	var n int
	_, _ = fmt.Sscanf(out[strings.Index(out, "HDF_OK"):], "HDF_OK %d", &n)
	return n, nil
}

// Export reads a database from another Mongo container (one without auth,
// such as a local gosite-mongo) in hdf seed format.
func (i *Infra) Export(ctx context.Context, container, db string) (string, error) {
	script := fmt.Sprintf(`const d = db.getSiblingDB(%q);
for (const n of d.getCollectionNames()) { if (n.startsWith("system.")) continue;
  d.getCollection(n).find().forEach(doc => print(EJSON.stringify({ c: n, d: doc }, { relaxed: false }))); }`, db)
	out, err := i.docker(ctx, nil, "exec", container, "mongosh", "--quiet", "mongodb://localhost:27017/"+db, "--eval", script)
	if err != nil {
		return "", err
	}
	var b strings.Builder
	for _, l := range strings.Split(out, "\n") {
		if strings.HasPrefix(l, `{"c":`) {
			b.WriteString(l + "\n")
		}
	}
	return b.String(), nil
}

// mongoFinal reports whether the final mongod runs. On its first start the
// image runs a temporary mongod to create the root user, then restarts: during
// that time PID 1 is the entrypoint script, not mongod.
func (i *Infra) mongoFinal(ctx context.Context) error {
	out, err := i.docker(ctx, nil, "exec", i.n().Mongo, "cat", "/proc/1/cmdline")
	if err != nil {
		return err
	}
	argv0, _, _ := strings.Cut(out, "\x00")
	if filepath.Base(argv0) != "mongod" {
		return errors.New("mongo is still initializing")
	}
	return nil
}

// mongo runs a mongosh script connected as the root user as `admin`.
func (i *Infra) mongo(ctx context.Context, sec *config.EnvFile, script string) (string, error) {
	head := fmt.Sprintf(`const admin = connect("mongodb://%s:" + encodeURIComponent(%q) + "@localhost:27017/admin");`+"\n",
		mongoRoot, sec.Values["HDF_MONGO_ROOT_PASSWORD"])
	return i.mongoAs(ctx, head+script)
}

// mongoAs runs a script that makes its own connection. The script travels on
// stdin into a private temp file, so no password shows in a process list.
func (i *Infra) mongoAs(ctx context.Context, script string) (string, error) {
	var out string
	var err error
	// A restarting mongod refuses connections for a moment: retry those only.
	for attempt := 0; attempt < 15; attempt++ {
		out, err = i.docker(ctx, strings.NewReader(script), "exec", "-i", i.n().Mongo, "sh", "-c",
			`umask 077; f=$(mktemp); cat > "$f"; mongosh --nodb --quiet "$f"; s=$?; rm -f "$f"; exit $s`)
		if err == nil || !(strings.Contains(err.Error(), "ECONNREFUSED") || strings.Contains(err.Error(), "is restarting")) {
			break
		}
		select {
		case <-ctx.Done():
			return out, ctx.Err()
		case <-time.After(time.Second):
		}
	}
	if err != nil {
		return out, err
	}
	if !strings.Contains(out, "HDF_OK") {
		return out, fmt.Errorf("mongosh: %s", lastLine(out))
	}
	return out, nil
}

// redis sends commands as the admin user. redis-cli exits 0 on command
// errors, so each reply is checked.
func (i *Infra) redis(ctx context.Context, sec *config.EnvFile, cmds ...string) ([]string, error) {
	in := fmt.Sprintf("AUTH %s %s\n%s\n", redisAdmin, sec.Values["HDF_REDIS_ADMIN_PASSWORD"], strings.Join(cmds, "\n"))
	out, err := i.docker(ctx, strings.NewReader(in), "exec", "-i", i.n().Redis, "redis-cli")
	if err != nil {
		return nil, err
	}
	var replies []string
	for _, l := range strings.Split(out, "\n") {
		l = strings.TrimSpace(l)
		if l == "" {
			continue
		}
		for _, bad := range []string{"ERR", "WRONGPASS", "NOAUTH", "NOPERM", "WRONGTYPE", "LOADING"} {
			if strings.HasPrefix(l, bad) {
				return nil, errors.New("redis: " + l)
			}
		}
		replies = append(replies, l)
	}
	return replies, nil
}

func (p Project) validate() error {
	if err := config.ValidName(p.Name); err != nil {
		return err
	}
	for _, v := range []string{p.DB, p.MongoUser, p.RedisUser, p.KeyPrefix} {
		if v == "" || strings.ContainsAny(v, " \"'\n\\*") {
			return fmt.Errorf("project %s: empty or unsafe value %q", p.Name, v)
		}
	}
	if p.MongoPassword == "" || p.RedisPassword == "" {
		return fmt.Errorf("project %s: missing passwords", p.Name)
	}
	return nil
}

func sha(s string) string {
	h := sha256.Sum256([]byte(s))
	return hex.EncodeToString(h[:])
}

func lastLine(s string) string {
	s = strings.TrimSpace(s)
	if i := strings.LastIndex(s, "\n"); i >= 0 {
		return s[i+1:]
	}
	return s
}

func (i *Infra) say(format string, a ...any) {
	if i.Out != nil {
		fmt.Fprintf(i.Out, format+"\n", a...)
	}
}
