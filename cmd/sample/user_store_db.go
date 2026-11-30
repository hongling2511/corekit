package main

import (
	"context"
	"errors"
	"strconv"

	"gorm.io/gorm"

	"github.com/hongling2511/corekit/errx"
)

// userRow is a row of the users table.
type userRow struct {
	ID   uint64 `gorm:"primaryKey"`
	Name string
}

func (userRow) TableName() string { return "users" }

func (r userRow) user() User { return User{ID: strconv.FormatUint(r.ID, 10), Name: r.Name} }

// userDBStore is the userStore over MySQL. Database errors come back as
// errx.ErrDatabase wrapping the cause: the cause reaches the log, never
// the response.
type userDBStore struct {
	db *gorm.DB
}

func newUserDBStore(db *gorm.DB) *userDBStore { return &userDBStore{db: db} }

func (s *userDBStore) List(ctx context.Context) ([]User, error) {
	var rows []userRow
	if err := s.db.WithContext(ctx).Order("id").Find(&rows).Error; err != nil {
		return nil, errx.ErrDatabase.Wrap(err, "list users")
	}
	users := make([]User, len(rows))
	for i, r := range rows {
		users[i] = r.user()
	}
	return users, nil
}

func (s *userDBStore) Get(ctx context.Context, id string) (User, error) {
	key, ok := parseID(id)
	if !ok {
		return User{}, ErrUserNotFound.Wrap(nil, "user "+id)
	}
	var r userRow
	err := s.db.WithContext(ctx).Take(&r, key).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return User{}, ErrUserNotFound.Wrap(nil, "user "+id)
	}
	if err != nil {
		return User{}, errx.ErrDatabase.Wrap(err, "get user "+id)
	}
	return r.user(), nil
}

func (s *userDBStore) Create(ctx context.Context, name string) (User, error) {
	r := userRow{Name: name}
	if err := s.db.WithContext(ctx).Create(&r).Error; err != nil {
		return User{}, errx.ErrDatabase.Wrap(err, "create user")
	}
	return r.user(), nil
}

func (s *userDBStore) Update(ctx context.Context, u User) error {
	key, ok := parseID(u.ID)
	if !ok {
		return ErrUserNotFound.Wrap(nil, "user "+u.ID)
	}
	db := s.db.WithContext(ctx)
	res := db.Model(&userRow{ID: key}).Update("name", u.Name)
	if res.Error != nil {
		return errx.ErrDatabase.Wrap(res.Error, "update user "+u.ID)
	}
	if res.RowsAffected > 0 {
		return nil
	}
	// MySQL reports zero rows affected both for a missing row and for an
	// unchanged one: tell them apart.
	err := db.Select("id").Take(&userRow{}, key).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return ErrUserNotFound.Wrap(nil, "user "+u.ID)
	}
	if err != nil {
		return errx.ErrDatabase.Wrap(err, "update user "+u.ID)
	}
	return nil
}

func (s *userDBStore) Delete(ctx context.Context, id string) error {
	key, ok := parseID(id)
	if !ok {
		return ErrUserNotFound.Wrap(nil, "user "+id)
	}
	res := s.db.WithContext(ctx).Delete(&userRow{}, key)
	if res.Error != nil {
		return errx.ErrDatabase.Wrap(res.Error, "delete user "+id)
	}
	if res.RowsAffected == 0 {
		return ErrUserNotFound.Wrap(nil, "user "+id)
	}
	return nil
}

// parseID turns a user ID into its key; an ID that is not one names no user.
func parseID(id string) (uint64, bool) {
	key, err := strconv.ParseUint(id, 10, 64)
	return key, err == nil && key > 0
}
