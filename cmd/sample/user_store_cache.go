package main

import (
	"context"
	"encoding/json"
	"log/slog"
	"time"

	"github.com/redis/go-redis/v9"
)

const (
	// userCacheTTL is how long a cached user is kept.
	userCacheTTL = 5 * time.Minute
	// userGenTTL is how long a user's generation is kept after its last
	// change. The guard below holds only while Redis keeps the generation
	// from a read's start to its fill: a read in flight longer than this
	// (nothing bounds one unless the timeout middleware is on), an eviction
	// or a restart without the data loses it, and a late fill can then
	// write the old user back for a full userCacheTTL.
	userGenTTL = time.Hour
)

// The cache keeps, besides each user's entry, the user's generation, which
// every change bumps. A read notes the generation before it reads the
// store and fills the cache only if it is unchanged by then, in one
// script; a change bumps it and deletes the entry, in another. Once a
// change has dropped the entry, a fill of what was read before it can
// therefore no longer land, in any process.
const (
	// fillScript sets KEYS[1] to ARGV[2] for ARGV[3] ms if the generation
	// KEYS[2] is still ARGV[1] ("" for none).
	fillScript = `if (redis.call('GET', KEYS[2]) or '') == ARGV[1] then
	redis.call('SET', KEYS[1], ARGV[2], 'PX', ARGV[3])
	return 1
end
return 0`
	// dropScript bumps the generation KEYS[2], keeping it ARGV[1] ms, and
	// deletes the entry KEYS[1].
	dropScript = `redis.call('INCR', KEYS[2])
redis.call('PEXPIRE', KEYS[2], ARGV[1])
redis.call('DEL', KEYS[1])
return 1`
)

// cachedUserStore is a userStore that reads users through a Redis cache in
// front of another store. Get returns a cached user as cached and caches a
// user it reads from the store; Update and Delete drop the cached entry
// once the store has changed. Every process sharing the store and Redis
// uses the same keys, sample:user:<id> and sample:user:<id>:gen, so a
// change made by one is seen by all. When Redis fails, the store answers
// and the failure is logged.
type cachedUserStore struct {
	userStore
	cache *redis.Client
}

func newCachedUserStore(store userStore, cache *redis.Client) *cachedUserStore {
	return &cachedUserStore{userStore: store, cache: cache}
}

func userCacheKey(id string) string { return "sample:user:" + id }

func userGenKey(id string) string { return "sample:user:" + id + ":gen" }

func (s *cachedUserStore) Get(ctx context.Context, id string) (User, error) {
	if _, ok := parseID(id); !ok {
		return s.userStore.Get(ctx, id) // names no user; nor any cache key
	}
	keys := []string{userCacheKey(id), userGenKey(id)}
	vals, err := s.cache.MGet(ctx, keys...).Result()
	if err != nil {
		cacheFailed(ctx, "user cache read failed", err)
		return s.userStore.Get(ctx, id)
	}
	if b, ok := vals[0].(string); ok {
		var u User
		err := json.Unmarshal([]byte(b), &u)
		if err == nil {
			return u, nil
		}
		slog.WarnContext(ctx, "user cache entry unreadable", "error", err.Error())
	}
	gen, _ := vals[1].(string)
	u, err := s.userStore.Get(ctx, id)
	if err != nil {
		return User{}, err
	}
	b, _ := json.Marshal(u) // a User always marshals
	if err := s.cache.Eval(ctx, fillScript, keys, gen, b, userCacheTTL.Milliseconds()).Err(); err != nil {
		cacheFailed(ctx, "user cache write failed", err)
	}
	return u, nil
}

func (s *cachedUserStore) Update(ctx context.Context, u User) error {
	if err := s.userStore.Update(ctx, u); err != nil {
		return err
	}
	s.drop(ctx, u.ID)
	return nil
}

func (s *cachedUserStore) Delete(ctx context.Context, id string) error {
	if err := s.userStore.Delete(ctx, id); err != nil {
		return err
	}
	s.drop(ctx, id)
	return nil
}

// drop bumps the generation of the user with id and deletes the cached
// entry. The store has changed by now, so this goes ahead even when the
// request has ended meanwhile (go-redis's own timeouts bound it). Should it
// fail, the old entry is read until it expires, userCacheTTL at most.
func (s *cachedUserStore) drop(ctx context.Context, id string) {
	err := s.cache.Eval(context.WithoutCancel(ctx), dropScript, []string{userCacheKey(id), userGenKey(id)}, userGenTTL.Milliseconds()).Err()
	if err != nil {
		slog.WarnContext(ctx, "user cache delete failed", "error", err.Error())
	}
}

// cacheFailed logs a failed cache call, unless the request had already
// ended: that is not the cache's fault.
func cacheFailed(ctx context.Context, msg string, err error) {
	if ctx.Err() == nil {
		slog.WarnContext(ctx, msg, "error", err.Error())
	}
}
