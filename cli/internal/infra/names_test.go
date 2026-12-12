package infra

import "testing"

func TestNamesFromEnv(t *testing.T) {
	t.Setenv("HDF_INFRA_PREFIX", "")
	if n, err := NamesFromEnv(); err != nil || n != DefaultNames || n.Mongo != "hdf-agent-mongo" {
		t.Fatalf("default: %+v %v", n, err)
	}
	t.Setenv("HDF_INFRA_PREFIX", "hdfe2e")
	if n, err := NamesFromEnv(); err != nil || n.Network != "hdfe2e-agents" || n.RedisVolume != "hdfe2e-agent-redis-data" {
		t.Fatalf("prefix: %+v %v", n, err)
	}
	for _, bad := range []string{"HDF", "-x", "a b", "a;rm"} {
		t.Setenv("HDF_INFRA_PREFIX", bad)
		if _, err := NamesFromEnv(); err == nil {
			t.Fatalf("%q must be refused", bad)
		}
	}
}
