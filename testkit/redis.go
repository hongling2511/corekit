package testkit

import (
	"context"
	"strings"
	"testing"

	"github.com/testcontainers/testcontainers-go"
	tcredis "github.com/testcontainers/testcontainers-go/modules/redis"
)

// redisImage is the image StartRedis runs.
const redisImage = "redis:7-alpine"

// Redis is a Redis server running in a container for one test.
type Redis struct {
	container *tcredis.RedisContainer
	addr      string
}

// StartRedis starts a Redis server for t and returns it once it accepts
// connections. The server is removed when t and its subtests finish; t
// fails at once if it cannot be started.
func StartRedis(ctx context.Context, t testing.TB) *Redis {
	t.Helper()
	c, err := tcredis.Run(ctx, redisImage)
	t.Cleanup(func() {
		if err := testcontainers.TerminateContainer(c); err != nil {
			t.Errorf("remove the Redis container: %v", err)
		}
	})
	if err != nil {
		t.Fatalf("start Redis: %v", err)
	}
	uri, err := c.ConnectionString(ctx)
	if err != nil {
		t.Fatalf("Redis address: %v", err)
	}
	return &Redis{container: c, addr: strings.TrimPrefix(uri, "redis://")}
}

// Addr returns the server's address, host:port.
func (r *Redis) Addr() string { return r.addr }

// Stop stops the server, keeping its container, so a test can check what
// a process does once Redis is gone.
func (r *Redis) Stop(ctx context.Context, t testing.TB) {
	t.Helper()
	if err := r.container.Stop(ctx, nil); err != nil {
		t.Fatalf("stop Redis: %v", err)
	}
}
