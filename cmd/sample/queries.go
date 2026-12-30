package main

import (
	"context"
	"math"

	"github.com/hongling2511/corekit/cmd/sample/internal/mysqldb"
	"github.com/hongling2511/corekit/cmd/sample/internal/pgdb"
	"github.com/hongling2511/corekit/db"
)

// queries returns the queries sqlc generates from the directory queries/,
// for the database tx is on. They run on the connection tx.SQL gives: in
// the caller's transaction if there is one. The stores know the types of
// package mysqldb alone; pgQueries fits PostgreSQL's to them.
//
// A service on one database needs neither pgQueries nor this choice: its
// stores call the generated package's New directly.
func queries(ctx context.Context, tx *db.TxManager) mysqldb.Querier {
	if tx.Driver() == "postgres" {
		return pgQueries{pgdb.New(tx.SQL(ctx))}
	}
	return mysqldb.New(tx.SQL(ctx))
}

// pgQueries is mysqldb.Querier over PostgreSQL. The methods whose
// signatures are the same in both packages come from pgdb.Queries; those
// below convert the parameters and rows. It compiles only while the two
// directories of queries agree: on the queries there are, and on the names,
// types and order of their parameters and columns.
type pgQueries struct{ *pgdb.Queries }

var _ mysqldb.Querier = pgQueries{}

func (q pgQueries) ListUsers(ctx context.Context, arg mysqldb.ListUsersParams) ([]mysqldb.ListUsersRow, error) {
	rows, err := q.Queries.ListUsers(ctx, pgdb.ListUsersParams(arg))
	return convertRows(rows, func(r pgdb.ListUsersRow) mysqldb.ListUsersRow { return mysqldb.ListUsersRow(r) }), err
}

func (q pgQueries) GetUser(ctx context.Context, id uint64) (mysqldb.GetUserRow, error) {
	r, err := q.Queries.GetUser(ctx, id)
	return mysqldb.GetUserRow(r), err
}

func (q pgQueries) CreateUser(ctx context.Context, name string) (int64, error) {
	id, err := q.Queries.CreateUser(ctx, name)
	return int64(id), err
}

func (q pgQueries) UpdateUserName(ctx context.Context, arg mysqldb.UpdateUserNameParams) (int64, error) {
	return q.Queries.UpdateUserName(ctx, pgdb.UpdateUserNameParams(arg))
}

func (q pgQueries) SetUserPasswordHash(ctx context.Context, arg mysqldb.SetUserPasswordHashParams) (int64, error) {
	return q.Queries.SetUserPasswordHash(ctx, pgdb.SetUserPasswordHashParams(arg))
}

func (q pgQueries) ListSecrets(ctx context.Context, arg mysqldb.ListSecretsParams) ([]mysqldb.ListSecretsRow, error) {
	rows, err := q.Queries.ListSecrets(ctx, pgdb.ListSecretsParams(arg))
	return convertRows(rows, func(r pgdb.ListSecretsRow) mysqldb.ListSecretsRow { return mysqldb.ListSecretsRow(r) }), err
}

func (q pgQueries) GetSecret(ctx context.Context, id uint64) (mysqldb.GetSecretRow, error) {
	r, err := q.Queries.GetSecret(ctx, id)
	return mysqldb.GetSecretRow(r), err
}

func (q pgQueries) GetSigningKey(ctx context.Context, arg mysqldb.GetSigningKeyParams) (mysqldb.GetSigningKeyRow, error) {
	r, err := q.Queries.GetSigningKey(ctx, pgdb.GetSigningKeyParams(arg))
	return mysqldb.GetSigningKeyRow(r), err
}

func (q pgQueries) CreateSecret(ctx context.Context, arg mysqldb.CreateSecretParams) (int64, error) {
	id, err := q.Queries.CreateSecret(ctx, pgdb.CreateSecretParams(arg))
	return int64(id), err
}

func (q pgQueries) RenameSecret(ctx context.Context, arg mysqldb.RenameSecretParams) (int64, error) {
	return q.Queries.RenameSecret(ctx, pgdb.RenameSecretParams(arg))
}

func (q pgQueries) ListAllAuthzRules(ctx context.Context) ([]mysqldb.AuthzRule, error) {
	rows, err := q.Queries.ListAllAuthzRules(ctx)
	return convertRows(rows, func(r pgdb.AuthzRule) mysqldb.AuthzRule { return mysqldb.AuthzRule(r) }), err
}

func (q pgQueries) ListAuthzRules(ctx context.Context, arg mysqldb.ListAuthzRulesParams) ([]mysqldb.AuthzRule, error) {
	rows, err := q.Queries.ListAuthzRules(ctx, pgdb.ListAuthzRulesParams(arg))
	return convertRows(rows, func(r pgdb.AuthzRule) mysqldb.AuthzRule { return mysqldb.AuthzRule(r) }), err
}

func (q pgQueries) CreateAuthzRule(ctx context.Context, arg mysqldb.CreateAuthzRuleParams) (int64, error) {
	id, err := q.Queries.CreateAuthzRule(ctx, pgdb.CreateAuthzRuleParams(arg))
	return int64(id), err
}

// convertRows returns rows, each converted by fn.
func convertRows[From, To any](rows []From, fn func(From) To) []To {
	out := make([]To, len(rows))
	for i, r := range rows {
		out[i] = fn(r)
	}
	return out
}

// clamp32 returns n as the int32 the generated queries take for a limit or
// an offset, the largest one when n is larger: a page that far on is empty.
func clamp32(n int) int32 { return int32(min(n, math.MaxInt32)) }
