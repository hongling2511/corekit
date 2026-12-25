package main

import (
	"encoding/json"
	"fmt"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/hongling2511/corekit/errx"
)

type openAPIDoc struct {
	Paths map[string]map[string]struct {
		Responses map[string]struct {
			Description string `json:"description"`
		} `json:"responses"`
	} `json:"paths"`
}

func readOpenAPIDoc(t *testing.T) openAPIDoc {
	t.Helper()
	b, err := os.ReadFile("openapi.json")
	require.NoError(t, err)
	var doc openAPIDoc
	require.NoError(t, json.Unmarshal(b, &doc))
	return doc
}

// The annotations name each route a second time; this keeps the two equal.
func TestOpenAPIDocumentsExactlyTheRoutesServed(t *testing.T) {
	t.Parallel()
	r := gin.New()
	(&authHandler{}).routes(r)
	(&authzHandler{}).routes(r)
	(&userHandler{}).routes(r)
	(&secretHandler{}).routes(r)
	(&taskHandler{}).routes(r)
	var served, documented []string
	for _, route := range r.Routes() {
		served = append(served, route.Method+" "+regexp.MustCompile(`:(\w+)`).ReplaceAllString(route.Path, "{$1}"))
	}
	for path, ops := range readOpenAPIDoc(t).Paths {
		for method := range ops {
			documented = append(documented, strings.ToUpper(method)+" "+path)
		}
	}

	assert.ElementsMatch(t, served, documented)
}

// Failures are documented as "<code> <message>" under their HTTP status.
func TestOpenAPIFailuresAreRegisteredErrorCodes(t *testing.T) {
	t.Parallel()
	registered := strings.Split(errx.Markdown(), "\n")
	for path, ops := range readOpenAPIDoc(t).Paths {
		for method, op := range ops {
			for status, r := range op.Responses {
				if status == "200" || status == "default" {
					continue
				}
				code, message, _ := strings.Cut(r.Description, " ")
				assert.True(t, slices.ContainsFunc(registered, func(row string) bool {
					return strings.HasPrefix(row, fmt.Sprintf("| %s | %s | ", code, status)) && strings.HasSuffix(row, " | "+message+" |")
				}), "%s %s: %s %s is not a registered code", method, path, status, r.Description)
			}
		}
	}
}
