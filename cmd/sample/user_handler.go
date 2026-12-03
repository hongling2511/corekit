package main

import (
	"github.com/gin-gonic/gin"

	"github.com/hongling2511/corekit/httpx"
)

// userHandler adapts HTTP to the user service; gin.Context stops here.
type userHandler struct {
	svc *userService
}

func (h *userHandler) routes(r gin.IRouter) {
	r.GET("/users", h.list)
	r.GET("/users/:id", h.get)
	r.POST("/users", h.create)
	r.PUT("/users/:id", h.update)
	r.DELETE("/users/:id", h.delete)
	r.GET("/me", h.me)
}

func (h *userHandler) list(c *gin.Context) {
	users, err := h.svc.List(c.Request.Context())
	if err != nil {
		httpx.Fail(c, err)
		return
	}
	httpx.List(c, users, len(users))
}

func (h *userHandler) get(c *gin.Context) {
	user, err := h.svc.Get(c.Request.Context(), c.Param("id"))
	if err != nil {
		httpx.Fail(c, err)
		return
	}
	httpx.OK(c, user)
}

type userRequest struct {
	Name string `json:"name" binding:"required,max=255"` // the users.name column holds 255 characters
}

type createUserRequest struct {
	Name     string `json:"name" binding:"required,max=255"`
	Password string `json:"password" binding:"max=72"` // characters here; the service also checks bcrypt's 72 bytes
}

func (h *userHandler) create(c *gin.Context) {
	var req createUserRequest
	if err := httpx.BindJSON(c, &req); err != nil {
		httpx.Fail(c, err)
		return
	}
	user, err := h.svc.Create(c.Request.Context(), CreateUser(req))
	if err != nil {
		httpx.Fail(c, err)
		return
	}
	httpx.OK(c, user)
}

func (h *userHandler) update(c *gin.Context) {
	var req userRequest
	if err := httpx.BindJSON(c, &req); err != nil {
		httpx.Fail(c, err)
		return
	}
	user, err := h.svc.Update(c.Request.Context(), c.Param("id"), UpdateUser(req))
	if err != nil {
		httpx.Fail(c, err)
		return
	}
	httpx.OK(c, user)
}

func (h *userHandler) delete(c *gin.Context) {
	if err := h.svc.Delete(c.Request.Context(), c.Param("id")); err != nil {
		httpx.Fail(c, err)
		return
	}
	httpx.OK(c, nil)
}

func (h *userHandler) me(c *gin.Context) {
	user, err := h.svc.Me(c.Request.Context())
	if err != nil {
		httpx.Fail(c, err)
		return
	}
	httpx.OK(c, user)
}
