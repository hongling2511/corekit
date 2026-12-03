package main_test

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/hongling2511/corekit/testkit"
)

// authzArgs are the arguments that enable the auth middleware and, after
// it, the authorization middleware.
var authzArgs = []string{"--middleware.enabled=auth,authz", "--auth.jwt.key=" + testJWTKey}

// authzed is a sample serving with authorization on, and the users it was
// started with.
type authzed struct {
	s         *serving
	open      string // a sample without authentication on the same database, to create users
	base      string // the sample with authentication and authorization
	dsn       string
	d         *driver
	users     map[string]user     // by name
	passwords map[string]string   // by name
	headers   map[string][]string // by name: a Bearer token of the user
}

// startAuthz creates the named users on a fresh database of d, grants
// each the role roles names for it (none for ""), straight in the
// database, as an operator grants the first admin, and then starts the
// sample with authorization on and args. Every user's password is its name
// twice.
func startAuthz(t *testing.T, d *driver, roles map[string]string, args ...string) *authzed {
	t.Helper()
	z := &authzed{d: d, dsn: d.migratedDatabase(t), users: map[string]user{}, passwords: map[string]string{}, headers: map[string][]string{}}
	_, z.open = startHTTPOn(t, z.dsn, nil, d.args(z.dsn)...)
	for name, role := range roles {
		z.passwords[name] = name + name
		z.users[name] = createUserWithPassword(t, z.open, name, z.passwords[name])
		if role != "" {
			d.exec(t, z.dsn, "INSERT INTO authz_rules (type, v0, v1) VALUES ('g', '"+z.users[name].ID+"', '"+role+"')")
		}
	}
	z.s, z.base = startHTTPOn(t, z.dsn, nil, append(append(d.args(z.dsn), authzArgs...), args...)...)
	for name, u := range z.users {
		z.headers[name] = bearer(login(t, z.base, u.ID, z.passwords[name]))
	}
	return z
}

// as sends method path with body as the user name.
func (z *authzed) as(t *testing.T, name, method, path, body string) testkit.Response {
	t.Helper()
	return request(t, method, z.base+path, body, z.headers[name]...)
}

// assertPermissionDenied checks r is the permission-denied failure: 403,
// the envelope with code 100004 and null data.
func assertPermissionDenied(t *testing.T, r testkit.Response) {
	t.Helper()
	testkit.AssertFail(t, r, http.StatusForbidden, 100004, "permission denied")
}

func TestRolesLetOneUserThroughAndDenyAnotherOnTheSameRoute(t *testing.T) {
	t.Parallel()
	forEachDriver(t, func(t *testing.T, d *driver) {
		z := startAuthz(t, d, map[string]string{"root": "admin", "ada": "member", "bob": "member"})
		bob := z.users["bob"].ID

		// Both roles may list the users.
		testkit.AssertOK(t, z.as(t, "ada", http.MethodGet, "/users", ""), nil)
		testkit.AssertOK(t, z.as(t, "root", http.MethodGet, "/users", ""), nil)
		// Deleting a user: the member is denied, the admin let through.
		assertPermissionDenied(t, z.as(t, "ada", http.MethodDelete, "/users/"+bob, ""))
		testkit.AssertOK(t, request(t, http.MethodGet, z.open+"/users/"+bob, ""), nil) // still there
		testkit.AssertOK(t, z.as(t, "root", http.MethodDelete, "/users/"+bob, ""), nil)
	})
}

func TestAUserWithoutARoleIsDeniedAndOneWithoutCredentialsUnauthenticated(t *testing.T) {
	t.Parallel()
	z := startAuthz(t, mysqlDriver, map[string]string{"ada": ""})

	for _, route := range []string{"/me", "/users", "/authz/rules"} {
		assertPermissionDenied(t, z.as(t, "ada", http.MethodGet, route, ""))
		assertUnauthenticated(t, request(t, http.MethodGet, z.base+route, ""))
	}
	testkit.AssertOK(t, request(t, http.MethodPost, z.base+"/login", `{"user_id": "`+z.users["ada"].ID+`", "password": "adaada"}`), nil)
}

type authzRule struct {
	ID     string   `json:"id"`
	Type   string   `json:"type"`
	Values []string `json:"values"`
}

// addRule adds the rule of type typ with values as the user name and returns it.
func (z *authzed) addRule(t *testing.T, name, typ string, values ...string) authzRule {
	t.Helper()
	body, err := json.Marshal(map[string]any{"type": typ, "values": values})
	require.NoError(t, err)
	var r authzRule
	require.True(t, testkit.AssertOK(t, z.as(t, name, http.MethodPost, "/authz/rules", string(body)), &r))
	return r
}

func TestRuleChangesTakeEffectOnTheNextRequest(t *testing.T) {
	t.Parallel()
	z := startAuthz(t, mysqlDriver, map[string]string{"root": "admin", "ada": "", "bob": ""})
	ada, bob := z.users["ada"].ID, z.users["bob"].ID
	assertPermissionDenied(t, z.as(t, "ada", http.MethodGet, "/users", ""))

	// Granting a role.
	grant := z.addRule(t, "root", "g", ada, "member")
	assert.Equal(t, authzRule{ID: grant.ID, Type: "g", Values: []string{ada, "member"}}, grant)
	testkit.AssertOK(t, z.as(t, "ada", http.MethodGet, "/users", ""), nil)
	assertPermissionDenied(t, z.as(t, "ada", http.MethodDelete, "/users/"+bob, ""))

	// Giving the role a permission.
	perm := z.addRule(t, "root", "p", "member", "/users/:id", "DELETE")
	testkit.AssertOK(t, z.as(t, "ada", http.MethodDelete, "/users/"+bob, ""), nil)

	// The rules list, the seeded ones first.
	var rules struct {
		Items []authzRule `json:"items"`
		Total int         `json:"total"`
	}
	require.True(t, testkit.AssertOK(t, z.as(t, "root", http.MethodGet, "/authz/rules", ""), &rules))
	assert.Equal(t, len(rules.Items), rules.Total)
	assert.Contains(t, rules.Items, authzRule{ID: rules.Items[0].ID, Type: "p", Values: []string{"admin", "/*", "*"}})
	assert.Equal(t, []authzRule{grant, perm}, rules.Items[len(rules.Items)-2:])

	// Taking the permission and then the role away.
	testkit.AssertOK(t, z.as(t, "root", http.MethodDelete, "/authz/rules/"+perm.ID, ""), nil)
	assertPermissionDenied(t, z.as(t, "ada", http.MethodDelete, "/users/"+z.users["root"].ID, ""))
	testkit.AssertOK(t, z.as(t, "ada", http.MethodGet, "/users", ""), nil)
	testkit.AssertOK(t, z.as(t, "root", http.MethodDelete, "/authz/rules/"+grant.ID, ""), nil)
	assertPermissionDenied(t, z.as(t, "ada", http.MethodGet, "/users", ""))

	// A rule that is gone, or never was.
	for _, id := range []string{grant.ID, "424242", "x"} {
		testkit.AssertFail(t, z.as(t, "root", http.MethodDelete, "/authz/rules/"+id, ""), http.StatusNotFound, 110003, "authorization rule not found")
	}
}

func TestOnlyAdminsManageTheRules(t *testing.T) {
	t.Parallel()
	z := startAuthz(t, mysqlDriver, map[string]string{"root": "admin", "ada": "member"})
	ada := z.users["ada"].ID

	assertPermissionDenied(t, z.as(t, "ada", http.MethodGet, "/authz/rules", ""))
	assertPermissionDenied(t, z.as(t, "ada", http.MethodPost, "/authz/rules", `{"type": "g", "values": ["`+ada+`", "admin"]}`))
	assertPermissionDenied(t, z.as(t, "ada", http.MethodDelete, "/users/"+z.users["root"].ID, "")) // the member did not make itself admin
	assertUnauthenticated(t, request(t, http.MethodPost, z.base+"/authz/rules", `{"type": "g", "values": ["`+ada+`", "admin"]}`))

	// An admin may make another.
	z.addRule(t, "root", "g", ada, "admin")
	testkit.AssertOK(t, z.as(t, "ada", http.MethodGet, "/authz/rules", ""), nil)
}

func TestABroadRuleForAnotherRoleDoesNotOpenTheRuleManagement(t *testing.T) {
	t.Parallel()
	z := startAuthz(t, mysqlDriver, map[string]string{"root": "admin", "ada": "member", "bob": ""})
	ada := z.users["ada"].ID

	// Every path, every method, for members.
	z.addRule(t, "root", "p", "member", "/*", "*")
	testkit.AssertOK(t, z.as(t, "ada", http.MethodDelete, "/users/"+z.users["bob"].ID, ""), nil) // the rule is in force

	assertPermissionDenied(t, z.as(t, "ada", http.MethodGet, "/authz/rules", ""))
	assertPermissionDenied(t, z.as(t, "ada", http.MethodPost, "/authz/rules", `{"type": "g", "values": ["`+ada+`", "admin"]}`))
	assertPermissionDenied(t, z.as(t, "ada", http.MethodDelete, "/authz/rules/1", ""))
	testkit.AssertOK(t, z.as(t, "root", http.MethodGet, "/authz/rules", ""), nil)
}

func TestARuleTheModelDoesNotTakeIsRejectedAndNotStored(t *testing.T) {
	t.Parallel()
	z := startAuthz(t, mysqlDriver, map[string]string{"root": "admin"})
	before := z.as(t, "root", http.MethodGet, "/authz/rules", "")
	testkit.AssertOK(t, before, nil)

	for name, body := range map[string]string{
		"too few for p": `{"type": "p", "values": ["member", "/x"]}`,
		"too few for g": `{"type": "g", "values": ["member"]}`,
		"unknown type":  `{"type": "x", "values": ["a", "b"]}`,
		"no values":     `{"type": "p", "values": []}`,
		"too many":      `{"type": "p", "values": ["a", "b", "c", "d"]}`,
		"empty value":   `{"type": "p", "values": ["a", "", "GET"]}`,
		"missing type":  `{"values": ["a", "/x", "GET"]}`,
		"not json":      `{`,
	} {
		t.Run(name, func(t *testing.T) {
			testkit.AssertFail(t, z.as(t, "root", http.MethodPost, "/authz/rules", body), http.StatusBadRequest, 100002, "invalid request parameters")
		})
	}
	after := z.as(t, "root", http.MethodGet, "/authz/rules", "")
	assert.JSONEq(t, string(before.Body.Data), string(after.Body.Data), "no rule stored")
	testkit.AssertOK(t, z.as(t, "root", http.MethodGet, "/users", ""), nil) // the rules still load
}

// abacModel is a casbin model that decides by attributes instead of
// roles: a user may read the user resource that is themselves, and nothing
// else. It holds the rule types of the seeded rules (p), not role grants.
const abacModel = `
[request_definition]
r = sub, obj, act

[policy_definition]
p = sub, obj, act

[policy_effect]
e = some(where (p.eft == allow))

[matchers]
m = r.obj == "/users/" + r.sub && r.act == "GET"
`

func TestAnotherModelFileSwitchesToAttributeBasedAuthorization(t *testing.T) {
	t.Parallel()
	model := filepath.Join(t.TempDir(), "abac_model.conf")
	require.NoError(t, os.WriteFile(model, []byte(abacModel), 0o600))
	z := startAuthz(t, mysqlDriver, map[string]string{"ada": "", "bob": ""}, "--authz.model="+model)
	ada, bob := z.users["ada"].ID, z.users["bob"].ID

	testkit.AssertOK(t, z.as(t, "ada", http.MethodGet, "/users/"+ada, ""), nil)
	testkit.AssertOK(t, z.as(t, "bob", http.MethodGet, "/users/"+bob, ""), nil)
	assertPermissionDenied(t, z.as(t, "ada", http.MethodGet, "/users/"+bob, ""))
	assertPermissionDenied(t, z.as(t, "ada", http.MethodPut, "/users/"+ada, `{"name": "eve"}`))
	assertPermissionDenied(t, z.as(t, "ada", http.MethodGet, "/users", ""))

	// The same users, rules and code under the default role-based model:
	// neither holds a role, so neither reads even themselves.
	_, rbac := startHTTPOn(t, z.dsn, nil, authzArgs...)
	assertPermissionDenied(t, request(t, http.MethodGet, rbac+"/users/"+ada, "", z.headers["ada"]...))
}

func TestAuthorizationConfigurationIsChecked(t *testing.T) {
	t.Parallel()
	t.Run("authz needs auth before it", func(t *testing.T) {
		for _, enabled := range []string{"authz", "authz,auth"} {
			r := run(t, nil, "config", "print", "--middleware.enabled="+enabled, "--auth.jwt.key="+testJWTKey)

			assert.NotEqual(t, 0, r.code, enabled)
			assert.Contains(t, r.stderr, "middleware.enabled: authz needs auth before it", enabled)
		}
	})
	t.Run("a model file that cannot be read", func(t *testing.T) {
		dsn := migratedDatabase(t)
		r := run(t, nil, append([]string{"serve", "--http.addr=127.0.0.1:0", "--admin.addr=127.0.0.1:0", "--db.dsn=" + dsn, "--authz.model=/nonexistent/model.conf"}, authzArgs...)...)

		assert.NotEqual(t, 0, r.code)
		assert.Contains(t, r.stderr, "authz.model: open /nonexistent/model.conf")
	})
	t.Run("a stored rule the model does not take", func(t *testing.T) {
		model := filepath.Join(t.TempDir(), "abac_model.conf")
		require.NoError(t, os.WriteFile(model, []byte(abacModel), 0o600))
		dsn := migratedDatabase(t)
		mysqlDriver.exec(t, dsn, "INSERT INTO authz_rules (type, v0, v1) VALUES ('g', '1', 'admin')") // the ABAC model has no role grants
		r := run(t, nil, append([]string{"serve", "--http.addr=127.0.0.1:0", "--admin.addr=127.0.0.1:0", "--db.dsn=" + dsn, "--authz.model=" + model}, authzArgs...)...)

		assert.NotEqual(t, 0, r.code)
		assert.Contains(t, r.stderr, `load authorization rules: the model defines no rule type "g"`)
	})
}

// TestRulesChangeSafelyUnderConcurrentRequests runs requests and rule
// changes at once; when the tests run with -race, so does the sample, and
// a data race makes it exit non-zero.
func TestRulesChangeSafelyUnderConcurrentRequests(t *testing.T) {
	t.Parallel()
	z := startAuthz(t, mysqlDriver, map[string]string{"root": "admin", "ada": ""})
	ada := z.users["ada"].ID

	var wg sync.WaitGroup
	for range 4 {
		wg.Go(func() {
			for range 20 {
				// Granted or not, depending on the moment: never anything else.
				// Not testkit.Do: it would stop the test from this goroutine.
				req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, z.base+"/users", nil)
				if !assert.NoError(t, err) {
					return
				}
				req.Header.Set("Authorization", z.headers["ada"][1])
				resp, err := http.DefaultClient.Do(req)
				if !assert.NoError(t, err) {
					return
				}
				_ = resp.Body.Close()
				assert.Contains(t, []int{http.StatusOK, http.StatusForbidden}, resp.StatusCode)
			}
		})
	}
	for range 10 {
		grant := z.addRule(t, "root", "g", ada, "member")
		testkit.AssertOK(t, z.as(t, "root", http.MethodDelete, "/authz/rules/"+grant.ID, ""), nil)
	}
	wg.Wait()
	final := z.addRule(t, "root", "g", ada, "member")
	testkit.AssertOK(t, z.as(t, "ada", http.MethodGet, "/users", ""), nil)
	assert.NotEmpty(t, final.ID)

	stop(t, z.s)
	assert.NotContains(t, z.s.Stderr(), "DATA RACE")
}
