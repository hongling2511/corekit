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

// manageObject and manageAction are the permission the rule management
// routes require besides that of their path: an object no path matches, so
// a rule that grants a role every path does not grant it. The seeded admin
// role holds it.
const (
	manageObject = "authz:rules"
	manageAction = "manage"
)

// authzHandler manages the authorization rules; only users the authorizer
// grants manageAction on manageObject may call it.
type authzHandler struct {
	svc        *authzService
	authorizer auth.Authorizer
	fail       middleware.FailFunc
}

func (h *authzHandler) routes(r gin.IRouter) {
	g := r.Group("/authz/rules", h.requireManage)
	g.GET("", h.list)
	g.POST("", h.create)
	g.DELETE("/:id", h.delete)
}

// requireManage lets through only users granted the management permission.
func (h *authzHandler) requireManage(c *gin.Context) {
	if err := auth.Authorize(c.Request.Context(), h.authorizer, manageObject, manageAction); err != nil {
		h.fail(c, err)
		return
	}
	c.Next()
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
