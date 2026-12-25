package redisx

import (
	"context"

	"github.com/redis/go-redis/v9"
)

// Notifier tells the processes sharing a Redis server that something has
// changed, over a pub/sub channel. A notice carries nothing, and one sent
// while a process is not connected is lost to it: Listen makes up for that
// by reporting a possible change each time it connects. Pub/sub channels
// are not kept apart by redis.db: programs sharing a server need channel
// names of their own.
type Notifier struct {
	client  *Client
	channel string
}

// NewNotifier returns a Notifier on the channel named channel of the
// server of client, which it borrows.
func NewNotifier(client *Client, channel string) *Notifier {
	return &Notifier{client: client, channel: channel}
}

// Notify sends a notice to every process listening, this one included.
func (n *Notifier) Notify(ctx context.Context) error {
	return n.client.Publish(ctx, n.channel, "").Err()
}

// Listen calls changed on every notice, and each time it starts to receive
// them: at first, and once reconnected after an outage. It holds one
// connection of its own, reconnects by itself for as long as it takes, and
// returns once ctx is done. changed must not block.
func (n *Notifier) Listen(ctx context.Context, changed func()) {
	sub := n.client.Subscribe(ctx, n.channel) // a failure to connect is retried below
	defer func() { _ = sub.Close() }()
	events := sub.ChannelWithSubscriptions() // a *redis.Subscription each time it (re)connects
	for {
		select {
		case <-ctx.Done():
			return
		case e, ok := <-events:
			if !ok {
				return // closed with the client
			}
			switch e.(type) {
			case *redis.Subscription, *redis.Message:
				changed()
			}
		}
	}
}
