package main

import (
	"slices"

	"github.com/gin-gonic/gin"

	"github.com/hongling2511/corekit/auth"
	"github.com/hongling2511/corekit/httpx"
	"github.com/hongling2511/corekit/middleware"
)

// authorize is the optional middleware "authz": after auth, it lets a
// request through only when a allows its user the request's method (the
// action) on its path (the object). The routes in public, which auth also
// lets through, and requests that match no route (answered 404) pass
// unchecked.
func authorize(a auth.Authorizer, public []string, fail middleware.FailFunc) gin.HandlerFunc {
	return func(c *gin.Context) {
		if route := c.FullPath(); route == "" || slices.Contains(public, route) {
			c.Next()
			return
		}
		if err := auth.Authorize(c.Request.Context(), a, c.Request.URL.Path, c.Request.Method); err != nil {
			fail(c, err)
			return
		}
		c.Next()
	}
}

// authzHandler manages the authorization rules; the rules themselves
// decide who may call it (the seeded admin role).
type authzHandler struct {
	svc *authzService
}

func (h *authzHandler) routes(r gin.IRouter) {
	r.GET("/authz/rules", h.list)
	r.POST("/authz/rules", h.create)
	r.DELETE("/authz/rules/:id", h.delete)
}

func (h *authzHandler) list(c *gin.Context) {
	rules, err := h.svc.List(c.Request.Context())
	if err != nil {
		httpx.Fail(c, err)
		return
	}
	httpx.List(c, rules, len(rules))
}

type authzRuleRequest struct {
	Type   string   `json:"type" binding:"required,max=16"`
	Values []string `json:"values" binding:"required,min=1,max=3,dive,required,max=255"` // the columns of authz_rules
}

func (h *authzHandler) create(c *gin.Context) {
	var req authzRuleRequest
	if err := httpx.BindJSON(c, &req); err != nil {
		httpx.Fail(c, err)
		return
	}
	rule, err := h.svc.Add(c.Request.Context(), AuthzRule{Type: req.Type, Values: req.Values})
	if err != nil {
		httpx.Fail(c, err)
		return
	}
	httpx.OK(c, rule)
}

func (h *authzHandler) delete(c *gin.Context) {
	if err := h.svc.Delete(c.Request.Context(), c.Param("id")); err != nil {
		httpx.Fail(c, err)
		return
	}
	httpx.OK(c, nil)
}
