package main

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/go-sql-driver/mysql"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/hongling2511/corekit/cmd/sample/internal/mysqldb"
	"github.com/hongling2511/corekit/db"
	"github.com/hongling2511/corekit/errx"
)

// userDBStore is the userStore over the database, MySQL or PostgreSQL
// alike, with the queries of queries/<driver>/users.sql. They run in the
// caller's transaction if there is one (see queries). Database errors come
// back as errx.ErrDatabase wrapping the cause (see dbError): the cause
// reaches the log, never the response.
type userDBStore struct {
	tx *db.TxManager
}

func newUserDBStore(tx *db.TxManager) *userDBStore { return &userDBStore{tx: tx} }

// newUser returns the user with key id.
func newUser(id uint64, name string) User { return User{ID: strconv.FormatUint(id, 10), Name: name} }

// userNameIndex is the unique index on users' names, ignoring case, as the
// migrations name it.
const userNameIndex = "uq_users_name"

// violatesUserNameIndex reports whether err is the database refusing a name
// another user has: a violation of userNameIndex, and of no other index.
func violatesUserNameIndex(err error) bool {
	// MySQL's ER_DUP_ENTRY names the index only at the end of its message,
	// after the value, which is the caller's.
	if me := (*mysql.MySQLError)(nil); errors.As(err, &me) {
		return me.Number == 1062 && strings.HasSuffix(me.Message, userNameIndex+"'")
	}
	// PostgreSQL's unique_violation names it in a field of its own.
	if pe := (*pgconn.PgError)(nil); errors.As(err, &pe) {
		return pe.Code == "23505" && pe.ConstraintName == userNameIndex
	}
	return false
}

// userWriteError is dbError for a statement that writes a user's name: one
// already taken is ErrUserNameTaken.
func userWriteError(ctx context.Context, err error, detail string) error {
	if violatesUserNameIndex(err) {
		return ErrUserNameTaken.Wrap(err, detail)
	}
	return dbError(ctx, err, detail)
}

func (s *userDBStore) List(ctx context.Context, limit, offset int) ([]User, int, error) {
	q := queries(ctx, s.tx)
	// One after the other: rows added or deleted in between can show in one only.
	total, err := q.CountUsers(ctx)
	if err != nil {
		return nil, 0, dbError(ctx, err, "count users")
	}
	rows, err := q.ListUsers(ctx, mysqldb.ListUsersParams{Limit: clamp32(limit), Offset: clamp32(offset)})
	if err != nil {
		return nil, 0, dbError(ctx, err, "list users")
	}
	return convertRows(rows, func(r mysqldb.ListUsersRow) User { return newUser(r.ID, r.Name) }), int(total), nil
}

func (s *userDBStore) Get(ctx context.Context, id string) (User, error) {
	key, ok := parseID(id)
	if !ok {
		return User{}, ErrUserNotFound.Wrap(nil, "user "+id)
	}
	r, err := queries(ctx, s.tx).GetUser(ctx, key)
	if errors.Is(err, sql.ErrNoRows) {
		return User{}, ErrUserNotFound.Wrap(nil, "user "+id)
	}
	if err != nil {
		return User{}, dbError(ctx, err, "get user "+id)
	}
	return newUser(r.ID, r.Name), nil
}

func (s *userDBStore) Create(ctx context.Context, name string) (User, error) {
	id, err := queries(ctx, s.tx).CreateUser(ctx, name)
	if err != nil {
		return User{}, userWriteError(ctx, err, "create user")
	}
	return newUser(uint64(id), name), nil
}

func (s *userDBStore) Update(ctx context.Context, u User) error {
	key, ok := parseID(u.ID)
	if !ok {
		return ErrUserNotFound.Wrap(nil, "user "+u.ID)
	}
	n, err := queries(ctx, s.tx).UpdateUserName(ctx, mysqldb.UpdateUserNameParams{Name: u.Name, ID: key})
	if err != nil {
		return userWriteError(ctx, err, "update user "+u.ID)
	}
	if n == 0 { // on MySQL too: db counts the rows matched, not those changed
		return ErrUserNotFound.Wrap(nil, "user "+u.ID)
	}
	return nil
}

func (s *userDBStore) Delete(ctx context.Context, id string) error {
	key, ok := parseID(id)
	if !ok {
		return ErrUserNotFound.Wrap(nil, "user "+id)
	}
	n, err := queries(ctx, s.tx).DeleteUser(ctx, key)
	if err != nil {
		return dbError(ctx, err, "delete user "+id)
	}
	if n == 0 {
		return ErrUserNotFound.Wrap(nil, "user "+id)
	}
	return nil
}

func (s *userDBStore) SetPasswordHash(ctx context.Context, userID, hash string) error {
	key, ok := parseID(userID)
	if !ok {
		return ErrUserNotFound.Wrap(nil, "user "+userID)
	}
	n, err := queries(ctx, s.tx).SetUserPasswordHash(ctx, mysqldb.SetUserPasswordHashParams{PasswordHash: hash, ID: key})
	if err != nil {
		return dbError(ctx, err, "set password of user "+userID)
	}
	if n == 0 {
		return ErrUserNotFound.Wrap(nil, "user "+userID)
	}
	return nil
}

func (s *userDBStore) PasswordHash(ctx context.Context, userID string) (string, error) {
	key, ok := parseID(userID)
	if !ok {
		return "", ErrUserNotFound.Wrap(nil, "user "+userID)
	}
	hash, err := queries(ctx, s.tx).GetUserPasswordHash(ctx, key)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrUserNotFound.Wrap(nil, "user "+userID)
	}
	if err != nil {
		return "", dbError(ctx, err, "get password of user "+userID)
	}
	return hash, nil
}

// parseID turns a user or secret ID into its key. An ID that is not one, or not in
// the form the store gives out ("01" for "1"), names no row.
func parseID(id string) (uint64, bool) {
	key, err := strconv.ParseUint(id, 10, 64)
	return key, err == nil && key > 0 && strconv.FormatUint(key, 10) == id
}

// dbError classifies a failed database call. When the call ended because
// the caller's context did (the request's deadline passed or its client
// left), that error goes up unchanged, so the response says so (a timeout
// answers 504 100008); any other failure is errx.ErrDatabase, whose cause
// reaches the log, never the response.
func dbError(ctx context.Context, err error, detail string) error {
	// A driver may report the context's end as an error of its own, where
	// errors.Is does not find it: a call that failed once the context was
	// done is put down to the context.
	if ctxErr := ctx.Err(); ctxErr != nil {
		return fmt.Errorf("%s: %w (%v)", detail, ctxErr, err)
	}
	return errx.ErrDatabase.Wrap(err, detail)
}
