package sandbox

import (
	"slices"
	"testing"
)

func TestRedisInfo(t *testing.T) {
	t.Parallel()
	out := "# Replication\r\nrole:slave\r\nmaster_link_status:up\r\n\r\n# Keyspace\r\ndb7:keys=2,expires=2,avg_ttl=19000\r\ndb0:keys=1,expires=0\r\n"
	info := RedisInfo(out)
	if info["role"] != "slave" || info["master_link_status"] != "up" || info["db7"] != "keys=2,expires=2,avg_ttl=19000" {
		t.Fatalf("info %v", info)
	}
	if got := RedisKeyspaceDBs(info); !slices.Equal(got, []string{"0", "7"}) {
		t.Fatalf("databases %v, want [0 7]", got)
	}
	if got := RedisKeyspaceDBs(RedisInfo("# Keyspace\r\n")); got != nil {
		t.Fatalf("empty keyspace: %v", got)
	}
}

func TestNewKeys(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		before, after, want []string
	}{
		"one added":      {[]string{"7/a"}, []string{"7/a", "7/b"}, []string{"7/b"}},
		"expired, added": {[]string{"7/a"}, []string{"7/b"}, []string{"7/b"}},
		"nothing new":    {[]string{"7/a", "7/b"}, []string{"7/a"}, nil},
		"from no keys":   {nil, []string{"0/x"}, []string{"0/x"}},
	} {
		if got := NewKeys(c.before, c.after); !slices.Equal(got, c.want) {
			t.Errorf("%s: %v, want %v", name, got, c.want)
		}
	}
}
