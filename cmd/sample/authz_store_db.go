package main

import (
	"context"
	"strconv"

	"github.com/hongling2511/corekit/cmd/sample/internal/mysqldb"
	"github.com/hongling2511/corekit/db"
)

// newAuthzRule returns the rule in row r: its type and its values in v0,
// v1 and v2, empty past the last.
func newAuthzRule(r mysqldb.AuthzRule) AuthzRule {
	values := []string{r.V0, r.V1, r.V2}
	for len(values) > 0 && values[len(values)-1] == "" {
		values = values[:len(values)-1]
	}
	return AuthzRule{ID: strconv.FormatUint(r.ID, 10), Type: r.Type, Values: values}
}

// authzRuleDBStore is the authzRuleStore over the database, with the
// queries of queries/<driver>/authz_rules.sql, in the caller's transaction
// if there is one (see queries).
type authzRuleDBStore struct {
	tx *db.TxManager
}

func newAuthzRuleDBStore(tx *db.TxManager) *authzRuleDBStore { return &authzRuleDBStore{tx: tx} }

func (s *authzRuleDBStore) All(ctx context.Context) ([]AuthzRule, error) {
	rows, err := queries(ctx, s.tx).ListAllAuthzRules(ctx)
	if err != nil {
		return nil, dbError(ctx, err, "list authorization rules")
	}
	return convertRows(rows, newAuthzRule), nil
}

func (s *authzRuleDBStore) List(ctx context.Context, limit, offset int) ([]AuthzRule, int, error) {
	q := queries(ctx, s.tx)
	// One after the other: rows added or deleted in between can show in one only.
	total, err := q.CountAuthzRules(ctx)
	if err != nil {
		return nil, 0, dbError(ctx, err, "count authorization rules")
	}
	rows, err := q.ListAuthzRules(ctx, mysqldb.ListAuthzRulesParams{Limit: clamp32(limit), Offset: clamp32(offset)})
	if err != nil {
		return nil, 0, dbError(ctx, err, "list authorization rules")
	}
	return convertRows(rows, newAuthzRule), int(total), nil
}

// Create stores r, whose values are at most three: the table has three columns for them.
func (s *authzRuleDBStore) Create(ctx context.Context, r AuthzRule) (AuthzRule, error) {
	row := mysqldb.CreateAuthzRuleParams{Type: r.Type}
	for i, field := range []*string{&row.V0, &row.V1, &row.V2} {
		if i < len(r.Values) {
			*field = r.Values[i]
		}
	}
	id, err := queries(ctx, s.tx).CreateAuthzRule(ctx, row)
	if err != nil {
		return AuthzRule{}, dbError(ctx, err, "create authorization rule")
	}
	return newAuthzRule(mysqldb.AuthzRule{ID: uint64(id), Type: row.Type, V0: row.V0, V1: row.V1, V2: row.V2}), nil
}

func (s *authzRuleDBStore) Delete(ctx context.Context, id string) error {
	key, ok := parseID(id)
	if !ok {
		return ErrAuthzRuleNotFound.Wrap(nil, "rule "+id)
	}
	n, err := queries(ctx, s.tx).DeleteAuthzRule(ctx, key)
	if err != nil {
		return dbError(ctx, err, "delete authorization rule "+id)
	}
	if n == 0 {
		return ErrAuthzRuleNotFound.Wrap(nil, "rule "+id)
	}
	return nil
}
