package auth

import (
	"context"
	"log/slog"
	"sync"
	"time"
)

const (
	// reloadTimeout bounds one reload, so a store that hangs does not stop
	// the later ones.
	reloadTimeout = 10 * time.Second
	// reloadRetry is the wait after a failed reload, when the interval is
	// longer.
	reloadRetry = 5 * time.Second
)

// Changes tells the replicas of a program that the authorization rules have
// changed. It carries no rules, only word that there are new ones to load;
// redisx.Notifier is one.
type Changes interface {
	// Listen calls changed whenever a replica, this one included, may have
	// changed the rules: on every notice, and each time it starts to
	// receive them, at first and after an outage, since notices sent
	// before are lost. It returns once ctx is done. changed does not block.
	Listen(ctx context.Context, changed func())
}

// Syncer keeps the rules a replica holds in memory up to date with those
// the replicas share: it reloads them all when changes tells they changed,
// and every authz.reload_interval in any case, so a notice that is lost
// only delays a change. A reload that fails is logged and tried again
// soon; the rules in force stay so meanwhile. It is a lifecycle component.
type Syncer struct {
	interval time.Duration
	load     func(ctx context.Context) error
	changes  Changes
}

// NewSyncer returns a Syncer that reloads the rules with load, such as one
// that reads them from the database into Casbin.Load, at the interval of
// opts. A nil changes leaves only the interval.
func NewSyncer(opts *AuthzOptions, load func(ctx context.Context) error, changes Changes) *Syncer {
	return &Syncer{interval: opts.ReloadInterval, load: load, changes: changes}
}

// Name returns "authz sync".
func (s *Syncer) Name() string { return "authz sync" }

// Start reloads the rules, one reload at a time, until ctx is cancelled,
// which also cancels a reload in progress.
func (s *Syncer) Start(ctx context.Context) error {
	// One pending notice is enough: the reload that takes it starts after
	// every notice it stands for.
	pending := make(chan struct{}, 1)
	var listening sync.WaitGroup
	if s.changes != nil {
		listening.Go(func() {
			s.changes.Listen(ctx, func() {
				select {
				case pending <- struct{}{}:
				default:
				}
			})
		})
	}
	defer listening.Wait()

	timer := time.NewTimer(s.interval)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-pending:
		case <-timer.C:
		}
		timer.Reset(s.reload(ctx))
	}
}

// Stop does nothing: cancelling Start's context ends it.
func (s *Syncer) Stop(context.Context) error { return nil }

// reload reloads the rules once and returns how long to wait for the next
// reload when no notice comes first.
func (s *Syncer) reload(ctx context.Context) time.Duration {
	loadCtx, cancel := context.WithTimeout(ctx, reloadTimeout)
	defer cancel()
	if err := s.load(loadCtx); err != nil {
		if ctx.Err() != nil {
			return s.interval // stopping, not failing
		}
		slog.ErrorContext(ctx, "authorization rules not reloaded", "error", err.Error())
		return min(s.interval, reloadRetry)
	}
	return s.interval
}
