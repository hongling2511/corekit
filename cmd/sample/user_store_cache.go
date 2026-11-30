package main

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"time"

	"github.com/redis/go-redis/v9"
)

// userCacheTTL is how long a cached user is kept.
const userCacheTTL = 5 * time.Minute

// cachedUserStore is a userStore that reads users through a Redis cache in
// front of another store. Get returns a cached user as cached and caches a
// user it reads from the store; Update and Delete drop the cached entry
// once the store has changed. Every process sharing the store and Redis
// uses the same keys, sample:user:<id>, so a change made by one is seen by
// all. When Redis fails, the store answers and the failure is logged.
type cachedUserStore struct {
	userStore
	cache *redis.Client
}

func newCachedUserStore(store userStore, cache *redis.Client) *cachedUserStore {
	return &cachedUserStore{userStore: store, cache: cache}
}

func userCacheKey(id string) string { return "sample:user:" + id }

func (s *cachedUserStore) Get(ctx context.Context, id string) (User, error) {
	if u, ok := s.cached(ctx, id); ok {
		return u, nil
	}
	u, err := s.userStore.Get(ctx, id)
	if err != nil {
		return User{}, err
	}
	b, _ := json.Marshal(u) // a User always marshals
	if err := s.cache.Set(ctx, userCacheKey(id), b, userCacheTTL).Err(); err != nil {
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

// cached returns the cached user with id, if any.
func (s *cachedUserStore) cached(ctx context.Context, id string) (User, bool) {
	b, err := s.cache.Get(ctx, userCacheKey(id)).Bytes()
	if err != nil {
		if !errors.Is(err, redis.Nil) {
			cacheFailed(ctx, "user cache read failed", err)
		}
		return User{}, false
	}
	var u User
	if err := json.Unmarshal(b, &u); err != nil {
		slog.WarnContext(ctx, "user cache entry unreadable", "error", err.Error())
		return User{}, false
	}
	return u, true
}

// drop deletes the cached entry of the user with id. The store has
// changed by now, so the delete goes ahead even when the request has ended
// meanwhile (go-redis's own timeouts bound it). Should it fail, the old
// entry is read until it expires.
func (s *cachedUserStore) drop(ctx context.Context, id string) {
	if err := s.cache.Del(context.WithoutCancel(ctx), userCacheKey(id)).Err(); err != nil {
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
