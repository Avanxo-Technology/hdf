# Agent files

A project tells hdf what its agent needs in `hdf/agent/`. People write these
files and commit them. The HDF core's guard stops Claude from changing `hdf/`,
but not a program that the agent runs: with `agent_workspace: checkout`, look
at the changes in `hdf/`. `hdf project init` reads them and generates
`.devcontainer/`.

| File | | |
| --- | --- | --- |
| `hdf/agent/Dockerfile` | required | the project's tools |
| `hdf/agent/compose.yml` | optional | the project's services, and what the agent needs from them |
| `hdf/agent/seed` | optional | loads test data |

After you change a file, run `hdf project init` and commit `hdf/agent/` and
`.devcontainer/` together. `hdf project check` fails while `.devcontainer/`
does not match `hdf/agent/`.

## Dockerfile

hdf builds a base image with the firewall, Claude Code, the forge's tool,
Chromium, Playwright MCP, Node.js and git. The project's Dockerfile adds its
tools on top. Its last `FROM` must be the base image:

```dockerfile
ARG HDF_AGENT_BASE
FROM ${HDF_AGENT_BASE}
```

Earlier stages are fine, for tools you build or copy. Declare
`ARG HDF_AGENT_BASE` before the first `FROM`: an `ARG` after a `FROM` belongs
to that stage only, and the build stops with "base name should not be blank".

```dockerfile
ARG HDF_AGENT_BASE
FROM golang:1.26-bookworm AS go

FROM ${HDF_AGENT_BASE}
COPY --from=go /usr/local/go /usr/local/go
ENV PATH=/usr/local/go/bin:/home/agente/go/bin:$PATH GOPATH=/home/agente/go
```

The build runs as `root`. The agent runs as `agente` (home `/home/agente`),
without sudo. hdf sets the entrypoint and mounts it read-only, so the
Dockerfile cannot change the firewall.

## compose.yml

A Compose file with the project's services: its database, cache, CMS. hdf
includes it in the stack of each agent environment, so each environment has its
own services and new, empty volumes, and the agent reaches them by service name.
hdf deletes them at the end: load test data with [`seed`](#seed). The
firewall lets the agent through to these services and to nothing else on the
machine.

Relative paths in this file start at `hdf/agent/`: the project's root is
`../..`.

The `x-hdf-agent` section says what the agent needs:

| Key | | |
| --- | --- | --- |
| `port` | number | the port the project's app listens on in the agent. hdf publishes it on a free local port (`http://localhost:<port>`) and sets `HDF_APP_PORT` |
| `environment` | map | variables for the agent, such as the services' addresses. Names that start with `HDF_`, `ANTHROPIC_` or `CLAUDE_`, and `NODE_EXTRA_CA_CERTS`, are hdf's. A value can use `${HDF_APP_PORT}` |
| `volumes` | list | `name:/home/agente/path`: named volumes declared under `volumes:`, for what `prepare` fetches. They are new in each environment. Not folders of this machine, not `/home/agente/.claude` |
| `depends_on` | list | services of this file that start before the agent |
| `prepare` | list | a command that hdf runs before the agent starts, in a container **without** the firewall and the agent's keys, such as fetching dependencies from a registry the agent cannot reach |

A service can use these fields: `image`, `build`, `command`, `entrypoint`,
`environment`, `env_file`, `volumes`, `networks`, `ports`, `expose`,
`depends_on`, `healthcheck`, `restart`, `user`, `working_dir`, `tmpfs`,
`shm_size`, `ulimits`, `init`, `platform`, `labels`, `logging`,
`stop_grace_period`, `stop_signal`, `mem_limit`, `mem_reservation`,
`memswap_limit`, `cpus`, `pids_limit`, `read_only`, `cap_drop`, `hostname`,
`pull_policy`, `tty` and `stdin_open`. Others, such as `privileged`,
`network_mode`, `pid`, `extends` or `secrets`, could reach the agent's keys or
this machine, and hdf refuses them.

The file can have `services`, `volumes`, `networks` and `x-hdf-agent`, in one
YAML document. `build` takes `context`, `dockerfile`, `dockerfile_inline`,
`args`, `target`, `labels`, `shm_size`, `platforms`, `pull` and `no_cache`.
A volume takes `labels` and `driver: local`; a network takes `labels`,
`driver: bridge`, `internal`, `ipam` and `enable_ipv6`. Declare each volume and
network that a service uses.

The folders and files that a service uses must be in the project, with a path
relative to `hdf/agent/` and without variables. The variables of your terminal
are not available in this file, nor to the engine's credential helpers: if a
private image needs one, such as `AWS_PROFILE`, pull the image first.

hdf refuses a file with a service named `agent`, `prepare` or `hdf-keys`, a
volume named `claude` or `hdf-keys-ca`, or a network named `hdf-keys` (they are
hdf's),
volumes or networks with `name` or `external` (each environment has its own),
an `include`, and the
`x-hdf-agent` values the table does not allow.

The project's services run with the rights the file gives them, outside the
agent's firewall. Review changes to `hdf/agent/` as you review code that runs
on your machine.

Passwords in this file are for the agent's own services only. Do not put
real credentials here: they go in the agent's keys (`hdf project keys`) or
the developer's `.env`.

## seed

An executable script that `hdf project seed [ARG...]` runs on this machine,
with its arguments, into the running environment. `hdf agent up --seed` and
`hdf agent run --seed` run it without arguments in each new one. It gets:

| Variable | |
| --- | --- |
| `HDF_PROJECT` | the project's name |
| `HDF_COMPOSE_FILE` | the stack's compose file |
| `HDF_ENGINE` | the container engine's command, such as `docker` |
| `HDF_WORKSPACE` | the agent's folder |
| `COMPOSE_PROJECT_NAME` | the environment's compose project: `compose -f "$HDF_COMPOSE_FILE"` uses it |

```sh
#!/bin/sh
# Loads a dump of the developer's database into the agent's.
set -eu
"$HDF_ENGINE" compose -f "$HDF_COMPOSE_FILE" exec -T db sh -c 'mongorestore --archive --drop' < "${1:?usage: hdf project seed DUMP}"
```

## Hosts

The agent reaches Anthropic, the forge, the tracker and the project's
services. Add the project's other hosts (fonts, a CDN its pages load) with
`hdf firewall add`, within what the organization allows. See
[The agent's firewall](firewall.md).

```
hdf firewall add https://cdn.jsdelivr.net/npm/some-lib
```

## Example: a Go site with Mongo, Redis and a PHP CMS

`hdf/agent/Dockerfile`:

```dockerfile
ARG HDF_AGENT_BASE
FROM golang:1.26-bookworm AS go

FROM ${HDF_AGENT_BASE}
COPY --from=go /usr/local/go /usr/local/go
ENV PATH=/usr/local/go/bin:/home/agente/go/bin:$PATH GOPATH=/home/agente/go
```

`hdf/agent/compose.yml`:

```yaml
services:
  mongo:
    image: mongo:8
    environment:
      MONGO_INITDB_ROOT_USERNAME: agent
      MONGO_INITDB_ROOT_PASSWORD: agent-only
    volumes: [mongo-data:/data/db]
  redis:
    image: redis:7-alpine
  cms:
    build:
      context: ../..
      dockerfile: deploy/Dockerfile.cms
    environment:
      MONGO_URL: mongodb://agent:agent-only@mongo:27017
      APP_URL: http://agent:8080
    volumes: [cms-storage:/var/www/html/storage]
    depends_on: [mongo]

volumes:
  mongo-data: {}
  cms-storage: {}
  gomod: {}

x-hdf-agent:
  port: 8080
  environment:
    PORT: "8080"
    MONGO_URL: mongodb://agent:agent-only@mongo:27017
    REDIS_URL: redis://redis:6379/0
    CMS_URL: http://cms:80
    SITE_URL: "http://localhost:${HDF_APP_PORT}"
  # prepare fills it before the agent starts.
  volumes: ["gomod:/home/agente/go"]
  depends_on: [mongo, redis, cms]
  # proxy.golang.org sends downloads to storage.googleapis.com, which the
  # agent cannot reach: fetch the modules before it starts.
  prepare: [go, mod, download]
```

To see the CMS on your machine, publish its port in its service, such as
`ports: ["127.0.0.1:8015:80"]`. Pick a port no other project uses.

In the container, the agent runs the site with `go run ./cmd/server`, and you
open it at `http://localhost:<port>` (`HDF_APP_PORT` in
`.devcontainer/.env`).
