package pack

import (
	"fmt"
	"sort"
	"strings"
)

// Forge is what the agent's environment needs from the forge that hosts the
// code (repository.forge): its token, the hosts its firewall lets through and
// the image steps that install its tool and give git its credentials. A new
// forge is one entry in forges; the HDF core's guard and audit decide what
// the agent may do with it.
type Forge struct {
	// TokenEnv is the agent.env key of the agent's forge token.
	TokenEnv string
	// TokenHelp says where a person creates the token for repo.
	TokenHelp func(repo string) string
	// Hosts are the forge's hosts for the agent's firewall.
	Hosts []string
	// KeyHosts are the hosts that take the token, on the https port.
	KeyHosts []string
	// BasicUser is the user that goes with the token in Basic credentials.
	BasicUser string
	// Image is the Dockerfile steps of the forge, run as root after the
	// system packages: the forge's command line tool and git over HTTPS
	// with TokenEnv (the agent has no SSH key).
	Image string
}

var forges = map[string]Forge{
	"github": {
		TokenEnv: "GH_TOKEN",
		TokenHelp: func(repo string) string {
			return "GitHub token of the agent: a fine-grained token with the organization as owner and access only to " + repo + ".\n" +
				"    Permissions: Contents and Pull requests read and write; Actions, Commit statuses and Metadata read.\n" +
				"    Create it at https://github.com/settings/personal-access-tokens/new. If you are not an admin of the\n" +
				"    organization, the request waits until an admin approves it."
		},
		KeyHosts:  []string{"github.com", "api.github.com", "uploads.github.com"},
		BasicUser: "x-access-token",
		Hosts:     []string{"github.com", "api.github.com", "codeload.github.com", "objects.githubusercontent.com"},
		Image: `# gh from its release, not Debian (2.23): --attach (PR evidence) needs 2.99+.
# Checksums from gh_${GH_VERSION}_checksums.txt of the release.
ARG GH_VERSION=2.102.0
RUN case "$TARGETARCH" in \
      amd64) sha=bb766f710eef8ede859c18578c72c327597cd4c8a85b06001b1f3843c6019386 ;; \
      arm64) sha=7862c86c72f43df3a2d93ddde6f473285b4e2af61b494849846827e513ef6484 ;; \
      *) echo "unsupported architecture: $TARGETARCH" >&2; exit 1 ;; \
    esac \
 && curl -fsSL -o /tmp/gh.tgz "https://github.com/cli/cli/releases/download/v${GH_VERSION}/gh_${GH_VERSION}_linux_${TARGETARCH}.tar.gz" \
 && echo "${sha}  /tmp/gh.tgz" | sha256sum -c - \
 && tar -xzf /tmp/gh.tgz -C /tmp \
 && install -m 0755 "/tmp/gh_${GH_VERSION}_linux_${TARGETARCH}/bin/gh" /usr/local/bin/gh \
 && rm -rf /tmp/gh.tgz "/tmp/gh_${GH_VERSION}_linux_${TARGETARCH}"
# Git inside the container only (/etc/gitconfig; the project's .git/config is
# shared with the developer's machine and stays as it is): GitHub over HTTPS
# with GH_TOKEN through gh.
RUN git config --system url."https://github.com/".insteadOf "git@github.com:" \
 && git config --system --add url."https://github.com/".insteadOf "ssh://git@github.com/" \
 && git config --system credential."https://github.com".helper "" \
 && git config --system --add credential."https://github.com".helper "!gh auth git-credential"`,
	},
}

// forgeOf returns the forge named in repository.forge.
func forgeOf(name string) (Forge, error) {
	if f, ok := forges[name]; ok {
		return f, nil
	}
	known := make([]string, 0, len(forges))
	for n := range forges {
		known = append(known, n)
	}
	sort.Strings(known)
	return Forge{}, fmt.Errorf("repository.forge is %s: hdf supports %s", name, strings.Join(known, ", "))
}

// forgeHosts is the HDF_FORGE_HOSTS value for a forge.
func forgeHosts(f Forge) string { return strings.Join(f.Hosts, " ") }
