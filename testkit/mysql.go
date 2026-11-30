package testkit

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"fmt"
	"testing"
	"time"

	"github.com/go-sql-driver/mysql"
	"github.com/testcontainers/testcontainers-go"
	tcmysql "github.com/testcontainers/testcontainers-go/modules/mysql"
)

// MySQLImage is the image StartMySQL runs.
const MySQLImage = "mysql:8.4"

// MySQL is a MySQL server running in a container, for integration tests.
// It needs a Docker daemon. Create databases on it with NewDatabase.
type MySQL struct {
	container *tcmysql.MySQLContainer
	root      string // DSN of the root user, without a database
}

// StartMySQL starts a MySQL server in a container and waits until it
// accepts connections. Terminate it when done; a test process that dies
// first leaves it to the testcontainers reaper.
func StartMySQL(ctx context.Context) (*MySQL, error) {
	c, err := tcmysql.Run(ctx, MySQLImage, tcmysql.WithUsername("root"), tcmysql.WithPassword("test"))
	if err != nil {
		if c != nil {
			_ = testcontainers.TerminateContainer(c)
		}
		return nil, fmt.Errorf("start mysql: %w", err)
	}
	m := &MySQL{container: c}
	if m.root, err = m.dsn(ctx, ""); err != nil {
		_ = testcontainers.TerminateContainer(c)
		return nil, err
	}
	return m, nil
}

// dsn returns the root user's DSN for database (none when empty).
func (m *MySQL) dsn(ctx context.Context, database string) (string, error) {
	endpoint, err := m.container.PortEndpoint(ctx, "3306/tcp", "")
	if err != nil {
		return "", fmt.Errorf("mysql endpoint: %w", err)
	}
	cfg := mysql.NewConfig()
	cfg.User, cfg.Passwd, cfg.Net, cfg.Addr, cfg.DBName = "root", "test", "tcp", endpoint, database
	cfg.ParseTime = true
	return cfg.FormatDSN(), nil
}

// NewDatabase creates an empty database with a unique name and returns the
// DSN that connects to it, failing t when that fails or ctx is done. The
// database is dropped when t ends; if the server has been stopped by then,
// it goes with the container.
func (m *MySQL) NewDatabase(ctx context.Context, t testing.TB) string {
	t.Helper()
	suffix := make([]byte, 6)
	_, _ = rand.Read(suffix)
	name := "test_" + hex.EncodeToString(suffix)
	if err := m.exec(ctx, "CREATE DATABASE "+name); err != nil {
		t.Fatalf("create database: %v", err)
	}
	t.Cleanup(func() {
		// ctx may be done by the time cleanups run.
		if err := m.exec(context.Background(), "DROP DATABASE IF EXISTS "+name); err != nil {
			t.Logf("drop database %s: %v", name, err)
		}
	})
	dsn, err := m.dsn(ctx, name)
	if err != nil {
		t.Fatal(err)
	}
	return dsn
}

func (m *MySQL) exec(ctx context.Context, query string) error {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	db, err := sql.Open("mysql", m.root)
	if err != nil {
		return err
	}
	defer func() { _ = db.Close() }()
	_, err = db.ExecContext(ctx, query)
	return err
}

// Stop stops the server, as an outage would: connections to it fail from
// then on.
func (m *MySQL) Stop(ctx context.Context) error {
	return m.container.Stop(ctx, nil)
}

// Terminate stops the server and removes its container.
func (m *MySQL) Terminate(ctx context.Context) error {
	return m.container.Terminate(ctx)
}
