package main

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/go-sql-driver/mysql"
	"github.com/jackc/pgx/v5/pgconn"
	"gorm.io/gorm"

	"github.com/hongling2511/corekit/db"
	"github.com/hongling2511/corekit/errx"
)

// userRow is a row of the users table.
type userRow struct {
	ID           uint64 `gorm:"primaryKey"`
	Name         string
	PasswordHash string // a bcrypt hash; "" when the user has no password
}

func (userRow) TableName() string { return "users" }

func (r userRow) user() User { return User{ID: strconv.FormatUint(r.ID, 10), Name: r.Name} }

// userDBStore is the userStore over the database, MySQL or PostgreSQL
// alike. It runs its statements on the connection tx.Conn gives, in the
// caller's transaction if there is one. Database errors come back as
// errx.ErrDatabase wrapping the cause (see dbError): the cause reaches the
// log, never the response.
type userDBStore struct {
	tx *db.TxManager
}

func newUserDBStore(tx *db.TxManager) *userDBStore { return &userDBStore{tx: tx} }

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
	rows, total, err := listPage[userRow](s.tx.Conn(ctx), limit, offset)
	if err != nil {
		return nil, 0, dbError(ctx, err, "list users")
	}
	users := make([]User, len(rows))
	for i, r := range rows {
		users[i] = r.user()
	}
	return users, total, nil
}

func (s *userDBStore) Get(ctx context.Context, id string) (User, error) {
	key, ok := parseID(id)
	if !ok {
		return User{}, ErrUserNotFound.Wrap(nil, "user "+id)
	}
	var r userRow
	err := s.tx.Conn(ctx).Take(&r, key).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return User{}, ErrUserNotFound.Wrap(nil, "user "+id)
	}
	if err != nil {
		return User{}, dbError(ctx, err, "get user "+id)
	}
	return r.user(), nil
}

func (s *userDBStore) Create(ctx context.Context, name string) (User, error) {
	r := userRow{Name: name}
	if err := s.tx.Conn(ctx).Create(&r).Error; err != nil {
		return User{}, userWriteError(ctx, err, "create user")
	}
	return r.user(), nil
}

func (s *userDBStore) Update(ctx context.Context, u User) error {
	key, ok := parseID(u.ID)
	if !ok {
		return ErrUserNotFound.Wrap(nil, "user "+u.ID)
	}
	conn := s.tx.Conn(ctx)
	res := conn.Model(&userRow{ID: key}).Update("name", u.Name)
	if res.Error != nil {
		return userWriteError(ctx, res.Error, "update user "+u.ID)
	}
	if res.RowsAffected > 0 {
		return nil
	}
	// MySQL reports zero rows affected both for a missing row and for an
	// unchanged one (PostgreSQL counts the unchanged one): tell them apart.
	err := conn.Select("id").Take(&userRow{}, key).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return ErrUserNotFound.Wrap(nil, "user "+u.ID)
	}
	if err != nil {
		return dbError(ctx, err, "update user "+u.ID)
	}
	return nil
}

func (s *userDBStore) Delete(ctx context.Context, id string) error {
	key, ok := parseID(id)
	if !ok {
		return ErrUserNotFound.Wrap(nil, "user "+id)
	}
	res := s.tx.Conn(ctx).Delete(&userRow{}, key)
	if res.Error != nil {
		return dbError(ctx, res.Error, "delete user "+id)
	}
	if res.RowsAffected == 0 {
		return ErrUserNotFound.Wrap(nil, "user "+id)
	}
	return nil
}

func (s *userDBStore) SetPasswordHash(ctx context.Context, userID, hash string) error {
	key, ok := parseID(userID)
	if !ok {
		return ErrUserNotFound.Wrap(nil, "user "+userID)
	}
	conn := s.tx.Conn(ctx)
	res := conn.Model(&userRow{ID: key}).Update("password_hash", hash)
	if res.Error != nil {
		return dbError(ctx, res.Error, "set password of user "+userID)
	}
	if res.RowsAffected > 0 {
		return nil
	}
	// As in Update: zero rows also for an unchanged row on MySQL.
	err := conn.Select("id").Take(&userRow{}, key).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return ErrUserNotFound.Wrap(nil, "user "+userID)
	}
	if err != nil {
		return dbError(ctx, err, "set password of user "+userID)
	}
	return nil
}

func (s *userDBStore) PasswordHash(ctx context.Context, userID string) (string, error) {
	key, ok := parseID(userID)
	if !ok {
		return "", ErrUserNotFound.Wrap(nil, "user "+userID)
	}
	var r userRow
	err := s.tx.Conn(ctx).Select("password_hash").Take(&r, key).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return "", ErrUserNotFound.Wrap(nil, "user "+userID)
	}
	if err != nil {
		return "", dbError(ctx, err, "get password of user "+userID)
	}
	return r.PasswordHash, nil
}

// listPage returns up to limit rows of R's table in the order of their IDs,
// after the first offset, and how many rows the table has. The two are read
// one after the other: rows added or deleted in between can show in one only.
func listPage[R any](conn *gorm.DB, limit, offset int) (rows []R, total int, err error) {
	var count int64
	if err := conn.Model(new(R)).Count(&count).Error; err != nil {
		return nil, 0, err
	}
	err = conn.Order("id").Limit(limit).Offset(offset).Find(&rows).Error
	return rows, int(count), err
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
	// gorm's write transaction reports the context error with %v, joined to
	// the rollback's, so errors.Is cannot find it: a call that failed once
	// the context was done is put down to the context.
	if ctxErr := ctx.Err(); ctxErr != nil {
		return fmt.Errorf("%s: %w (%v)", detail, ctxErr, err)
	}
	return errx.ErrDatabase.Wrap(err, detail)
}
