package main

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"errors"
	"strconv"
	"strings"
	"time"

	"github.com/go-sql-driver/mysql"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/hongling2511/corekit/cmd/sample/internal/mysqldb"
	"github.com/hongling2511/corekit/db"
)

// secretUserFK is the foreign key from a secret to its user, as the
// migrations name it.
const secretUserFK = "fk_secrets_user"

// violatesSecretUserFK reports whether err is the database refusing a row
// whose user does not exist: a violation of secretUserFK, and of no other
// foreign key.
func violatesSecretUserFK(err error) bool {
	// MySQL's ER_NO_REFERENCED_ROW_2 names the constraint only in its message.
	if me := (*mysql.MySQLError)(nil); errors.As(err, &me) {
		return me.Number == 1452 && strings.Contains(me.Message, "CONSTRAINT `"+secretUserFK+"` ")
	}
	// PostgreSQL's foreign_key_violation names it in a field of its own.
	if pe := (*pgconn.PgError)(nil); errors.As(err, &pe) {
		return pe.Code == "23503" && pe.ConstraintName == secretUserFK
	}
	return false
}

// secretDBStore is the secretStore over the database, MySQL or PostgreSQL
// alike, with the queries of queries/<driver>/secrets.sql. They run in the
// caller's transaction if there is one (see queries). Database errors come
// back as in userDBStore.
type secretDBStore struct {
	tx *db.TxManager
}

func newSecretDBStore(tx *db.TxManager) *secretDBStore { return &secretDBStore{tx: tx} }

// newSecret returns the secret with key id of the user with key userID.
func newSecret(id, userID uint64, name string) Secret {
	return Secret{ID: strconv.FormatUint(id, 10), UserID: strconv.FormatUint(userID, 10), Name: name}
}

func (s *secretDBStore) List(ctx context.Context, limit, offset int) ([]Secret, int, error) {
	q := queries(ctx, s.tx)
	// One after the other: rows added or deleted in between can show in one only.
	total, err := q.CountSecrets(ctx)
	if err != nil {
		return nil, 0, dbError(ctx, err, "count secrets")
	}
	rows, err := q.ListSecrets(ctx, mysqldb.ListSecretsParams{Limit: clamp32(limit), Offset: clamp32(offset)})
	if err != nil {
		return nil, 0, dbError(ctx, err, "list secrets")
	}
	return convertRows(rows, func(r mysqldb.ListSecretsRow) Secret { return newSecret(r.ID, r.UserID, r.Name) }), int(total), nil
}

func (s *secretDBStore) Get(ctx context.Context, id string) (Secret, error) {
	key, ok := parseID(id)
	if !ok {
		return Secret{}, ErrSecretNotFound.Wrap(nil, "secret "+id)
	}
	r, err := queries(ctx, s.tx).GetSecret(ctx, key)
	if errors.Is(err, sql.ErrNoRows) {
		return Secret{}, ErrSecretNotFound.Wrap(nil, "secret "+id)
	}
	if err != nil {
		return Secret{}, dbError(ctx, err, "get secret "+id)
	}
	return newSecret(r.ID, r.UserID, r.Name), nil
}

func (s *secretDBStore) Create(ctx context.Context, userID, name string) (Secret, error) {
	owner, ok := parseID(userID)
	if !ok {
		return Secret{}, ErrUserNotFound.Wrap(nil, "user "+userID)
	}
	signingKey := newSigningKey()
	id, err := queries(ctx, s.tx).CreateSecret(ctx, mysqldb.CreateSecretParams{UserID: owner, Name: name, SigningKey: signingKey})
	if err != nil {
		// The user's row is gone: deleted, maybe, since the caller checked.
		if violatesSecretUserFK(err) {
			return Secret{}, ErrUserNotFound.Wrap(err, "user "+userID)
		}
		return Secret{}, dbError(ctx, err, "create secret")
	}
	created := newSecret(uint64(id), owner, name)
	created.Key = signingKey // shown once, at creation
	return created, nil
}

// newSigningKey returns a new random signing key: 32 bytes, in hex.
func newSigningKey() string {
	b := make([]byte, 32)
	_, _ = rand.Read(b) // never fails; see crypto/rand.Read
	return hex.EncodeToString(b)
}

// SigningKey returns the user and signing key of the secret with id, or
// ErrSecretNotFound when there is none, it has expired by now or it has no
// key.
func (s *secretDBStore) SigningKey(ctx context.Context, id string, now time.Time) (userID, key string, err error) {
	pk, ok := parseID(id)
	if !ok {
		return "", "", ErrSecretNotFound.Wrap(nil, "secret "+id)
	}
	r, err := queries(ctx, s.tx).GetSigningKey(ctx, mysqldb.GetSigningKeyParams{ID: pk, ExpiresAt: sql.NullTime{Time: now, Valid: true}})
	if errors.Is(err, sql.ErrNoRows) {
		return "", "", ErrSecretNotFound.Wrap(nil, "secret "+id)
	}
	if err != nil {
		return "", "", dbError(ctx, err, "get signing key of secret "+id)
	}
	return strconv.FormatUint(r.UserID, 10), r.SigningKey, nil
}

func (s *secretDBStore) Rename(ctx context.Context, id, name string) error {
	key, ok := parseID(id)
	if !ok {
		return ErrSecretNotFound.Wrap(nil, "secret "+id)
	}
	n, err := queries(ctx, s.tx).RenameSecret(ctx, mysqldb.RenameSecretParams{Name: name, ID: key})
	if err != nil {
		return dbError(ctx, err, "rename secret "+id)
	}
	if n == 0 {
		return ErrSecretNotFound.Wrap(nil, "secret "+id)
	}
	return nil
}

func (s *secretDBStore) Delete(ctx context.Context, id string) error {
	key, ok := parseID(id)
	if !ok {
		return ErrSecretNotFound.Wrap(nil, "secret "+id)
	}
	n, err := queries(ctx, s.tx).DeleteSecret(ctx, key)
	if err != nil {
		return dbError(ctx, err, "delete secret "+id)
	}
	if n == 0 {
		return ErrSecretNotFound.Wrap(nil, "secret "+id)
	}
	return nil
}

func (s *secretDBStore) DeleteExpired(ctx context.Context, now time.Time) (int64, error) {
	n, err := queries(ctx, s.tx).DeleteExpiredSecrets(ctx, sql.NullTime{Time: now, Valid: true})
	if err != nil {
		return 0, dbError(ctx, err, "delete expired secrets")
	}
	return n, nil
}
