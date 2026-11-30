package testkit

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"fmt"
	"net/url"
	"testing"
	"time"

	_ "github.com/jackc/pgx/v5/stdlib" // the driver of exec
	"github.com/testcontainers/testcontainers-go"
	tcpostgres "github.com/testcontainers/testcontainers-go/modules/postgres"
)

// PostgresImage is the image StartPostgres runs.
const PostgresImage = "postgres:17"

// Postgres is a PostgreSQL server running in a container, for integration
// tests. It needs a Docker daemon. Create databases on it with NewDatabase.
type Postgres struct {
	container *tcpostgres.PostgresContainer
	root      string // DSN of the postgres user, on its own database
}

// StartPostgres starts a PostgreSQL server in a container and waits until
// it accepts connections. Terminate it when done; a test process that dies
// first leaves it to the testcontainers reaper.
func StartPostgres(ctx context.Context) (*Postgres, error) {
	c, err := tcpostgres.Run(ctx, PostgresImage,
		tcpostgres.WithUsername("postgres"), tcpostgres.WithPassword("test"), tcpostgres.WithDatabase("postgres"),
		tcpostgres.BasicWaitStrategies())
	if err != nil {
		if c != nil {
			_ = testcontainers.TerminateContainer(c)
		}
		return nil, fmt.Errorf("start postgres: %w", err)
	}
	p := &Postgres{container: c}
	if p.root, err = p.dsn(ctx, "postgres"); err != nil {
		_ = testcontainers.TerminateContainer(c)
		return nil, err
	}
	return p, nil
}

// dsn returns the postgres user's DSN for database.
func (p *Postgres) dsn(ctx context.Context, database string) (string, error) {
	endpoint, err := p.container.PortEndpoint(ctx, "5432/tcp", "")
	if err != nil {
		return "", fmt.Errorf("postgres endpoint: %w", err)
	}
	u := url.URL{
		Scheme:   "postgres",
		User:     url.UserPassword("postgres", "test"),
		Host:     endpoint,
		Path:     "/" + database,
		RawQuery: "sslmode=disable",
	}
	return u.String(), nil
}

// NewDatabase creates an empty database with a unique name and returns the
// DSN that connects to it, failing t when that fails or ctx is done. The
// database is dropped when t ends, along with any connection still open to
// it; if the server has been stopped by then, it goes with the container.
func (p *Postgres) NewDatabase(ctx context.Context, t testing.TB) string {
	t.Helper()
	suffix := make([]byte, 6)
	_, _ = rand.Read(suffix)
	name := "test_" + hex.EncodeToString(suffix)
	if err := p.exec(ctx, "CREATE DATABASE "+name); err != nil {
		t.Fatalf("create database: %v", err)
	}
	t.Cleanup(func() {
		// ctx may be done by the time cleanups run.
		if err := p.exec(context.Background(), "DROP DATABASE IF EXISTS "+name+" WITH (FORCE)"); err != nil {
			t.Logf("drop database %s: %v", name, err)
		}
	})
	dsn, err := p.dsn(ctx, name)
	if err != nil {
		t.Fatal(err)
	}
	return dsn
}

func (p *Postgres) exec(ctx context.Context, query string) error {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	db, err := sql.Open("pgx", p.root)
	if err != nil {
		return err
	}
	defer func() { _ = db.Close() }()
	_, err = db.ExecContext(ctx, query)
	return err
}

// Stop stops the server, as an outage would: connections to it fail from
// then on.
func (p *Postgres) Stop(ctx context.Context) error {
	return p.container.Stop(ctx, nil)
}

// Terminate stops the server and removes its container.
func (p *Postgres) Terminate(ctx context.Context) error {
	return p.container.Terminate(ctx)
}
