package main

import (
	"context"
	"strconv"

	"github.com/hongling2511/corekit/db"
)

// authzRuleRow is a row of the authz_rules table: a rule's type and its
// values in v0, v1 and v2, empty past the last.
type authzRuleRow struct {
	ID         uint64 `gorm:"primaryKey"`
	Type       string
	V0, V1, V2 string
}

func (authzRuleRow) TableName() string { return "authz_rules" }

func (r authzRuleRow) rule() AuthzRule {
	values := []string{r.V0, r.V1, r.V2}
	for len(values) > 0 && values[len(values)-1] == "" {
		values = values[:len(values)-1]
	}
	return AuthzRule{ID: strconv.FormatUint(r.ID, 10), Type: r.Type, Values: values}
}

// authzRuleDBStore is the authzRuleStore over the database, in the caller's
// transaction if there is one.
type authzRuleDBStore struct {
	tx *db.TxManager
}

func newAuthzRuleDBStore(tx *db.TxManager) *authzRuleDBStore { return &authzRuleDBStore{tx: tx} }

func (s *authzRuleDBStore) All(ctx context.Context) ([]AuthzRule, error) {
	var rows []authzRuleRow
	if err := s.tx.Conn(ctx).Order("id").Find(&rows).Error; err != nil {
		return nil, dbError(ctx, err, "list authorization rules")
	}
	rules := make([]AuthzRule, len(rows))
	for i, r := range rows {
		rules[i] = r.rule()
	}
	return rules, nil
}

func (s *authzRuleDBStore) List(ctx context.Context, limit, offset int) ([]AuthzRule, int, error) {
	rows, total, err := listPage[authzRuleRow](s.tx.Conn(ctx), limit, offset)
	if err != nil {
		return nil, 0, dbError(ctx, err, "list authorization rules")
	}
	rules := make([]AuthzRule, len(rows))
	for i, r := range rows {
		rules[i] = r.rule()
	}
	return rules, total, nil
}

// Create stores r, whose values are at most three: the table has three columns for them.
func (s *authzRuleDBStore) Create(ctx context.Context, r AuthzRule) (AuthzRule, error) {
	row := authzRuleRow{Type: r.Type}
	for i, field := range []*string{&row.V0, &row.V1, &row.V2} {
		if i < len(r.Values) {
			*field = r.Values[i]
		}
	}
	if err := s.tx.Conn(ctx).Create(&row).Error; err != nil {
		return AuthzRule{}, dbError(ctx, err, "create authorization rule")
	}
	return row.rule(), nil
}

func (s *authzRuleDBStore) Delete(ctx context.Context, id string) error {
	key, ok := parseID(id)
	if !ok {
		return ErrAuthzRuleNotFound.Wrap(nil, "rule "+id)
	}
	res := s.tx.Conn(ctx).Delete(&authzRuleRow{}, key)
	if res.Error != nil {
		return dbError(ctx, res.Error, "delete authorization rule "+id)
	}
	if res.RowsAffected == 0 {
		return ErrAuthzRuleNotFound.Wrap(nil, "rule "+id)
	}
	return nil
}
