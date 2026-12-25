package main_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/hongling2511/corekit/testkit"
)

// listPage is the data of a list answer, its items by their IDs.
type listPage struct {
	ids   []string
	total int
}

// getPage lists the page query asks for at url, whose items must be an
// array even when there are none.
func getPage(t *testing.T, url, query string, header ...string) listPage {
	t.Helper()
	r := request(t, http.MethodGet, url+query, "", header...)
	var data struct {
		Items json.RawMessage `json:"items"`
		Total int             `json:"total"`
	}
	require.True(t, testkit.AssertOK(t, r, &data), url+query)
	require.True(t, strings.HasPrefix(string(data.Items), "["), "items is an array: %s", data.Items)
	var items []struct{ ID string }
	require.NoError(t, json.Unmarshal(data.Items, &items))
	p := listPage{total: data.Total}
	for _, i := range items {
		p.ids = append(p.ids, i.ID)
	}
	return p
}

// assertPaged checks how url, a list of total items (over 20 and no
// multiple of 7), answers page and page_size.
func assertPaged(t *testing.T, url string, total int, header ...string) {
	t.Helper()
	first := getPage(t, url, "", header...)
	assert.Len(t, first.ids, 20, "the default page")
	assert.Equal(t, total, first.total)
	assert.Equal(t, first, getPage(t, url, "?page=1&page_size=20", header...))

	var all []string
	for page := 1; ; page++ {
		p := getPage(t, url, fmt.Sprintf("?page=%d&page_size=7", page), header...)
		assert.Equal(t, total, p.total)
		all = append(all, p.ids...)
		if len(p.ids) < 7 {
			break
		}
	}
	assert.Len(t, all, total, "page by page, none missing")
	seen := map[string]bool{}
	for _, id := range all {
		assert.False(t, seen[id], "%s is on two pages", id)
		seen[id] = true
	}
	assert.Equal(t, first.ids, all[:20], "the same order whatever the page size")

	for _, page := range []string{"1000", "9223372036854775807"} {
		assert.Equal(t, listPage{total: total}, getPage(t, url, "?page="+page, header...), "past the end")
	}
	for _, query := range []string{"page=0", "page=-1", "page=x", "page_size=0", "page_size=101", "page_size=1.5"} {
		testkit.AssertFail(t, request(t, http.MethodGet, url+"?"+query, "", header...), http.StatusBadRequest, 100002, "invalid request parameters")
	}
}

// insertMany inserts n rows into table, with values giving the i-th's.
func insertMany(t *testing.T, d *driver, dsn, table string, n int, values func(i int) string) {
	t.Helper()
	rows := make([]string, n)
	for i := range rows {
		rows[i] = "(" + values(i) + ")"
	}
	d.exec(t, dsn, "INSERT INTO "+table+" VALUES "+strings.Join(rows, ", "))
}

func TestListsAnswerAPageAndTheTotal(t *testing.T) {
	t.Parallel()
	forEachDriver(t, func(t *testing.T, d *driver) {
		z := startAuthz(t, d, map[string]string{"root": "admin"})
		root := z.users["root"].ID
		insertMany(t, d, z.dsn, "users (name)", 24, func(i int) string { return fmt.Sprintf("'user %d'", i) })
		insertMany(t, d, z.dsn, "secrets (user_id, name)", 24, func(i int) string { return fmt.Sprintf("%s, 'secret %d'", root, i) })
		insertMany(t, d, z.dsn, "authz_rules (type, v0, v1)", 20, func(i int) string { return fmt.Sprintf("'g', 'nobody %d', 'member'", i) })

		// Besides those inserted: root, root's default secret, and the five
		// seeded rules with root's grant.
		for path, total := range map[string]int{"/users": 25, "/secrets": 25, "/authz/rules": 26} {
			t.Run(path, func(t *testing.T) { assertPaged(t, z.base+path, total, z.headers["root"]...) })
		}
	})
}

func TestDeadTasksArePagedWithTheirTotal(t *testing.T) {
	t.Parallel()
	base, _ := startQueue(t, "--worker.max_retry=0")
	const total = 104 // more than the largest page
	for range total {
		queueDemo(t, base, `{"id":"doomed","fail":100}`)
	}
	require.Eventually(t, func() bool { return getPage(t, base+"/tasks/dead", "").total == total }, 30*time.Second, 100*time.Millisecond)

	assertPaged(t, base+"/tasks/dead", total)
	assert.Len(t, getPage(t, base+"/tasks/dead", "?page_size=100").ids, 100)
}

// The rules in force are all of them, not the first page.
func TestEveryAuthorizationRuleIsInForceWhateverTheirNumber(t *testing.T) {
	t.Parallel()
	forEachDriver(t, func(t *testing.T, d *driver) {
		z := startAuthz(t, d, map[string]string{"root": "admin", "ada": ""})
		assertPermissionDenied(t, z.as(t, "ada", http.MethodGet, "/users", ""))
		insertMany(t, d, z.dsn, "authz_rules (type, v0, v1)", 150, func(i int) string { return fmt.Sprintf("'g', 'nobody %d', 'member'", i) })

		z.addRule(t, "root", "g", z.users["ada"].ID, "member") // the 157th; a change loads every rule

		testkit.AssertOK(t, z.as(t, "ada", http.MethodGet, "/users", ""), nil)
		_, base := startHTTPOn(t, z.dsn, nil, append(d.args(z.dsn), authzArgs...)...) // as does a start
		testkit.AssertOK(t, request(t, http.MethodGet, base+"/users", "", bearer(login(t, base, z.users["ada"].ID, z.passwords["ada"]))...), nil)
	})
}
