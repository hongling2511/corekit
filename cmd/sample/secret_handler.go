package main

import (
	"github.com/gin-gonic/gin"

	"github.com/hongling2511/corekit/httpx"
)

// secretHandler adapts HTTP to the secret service; gin.Context stops here.
type secretHandler struct {
	svc *secretService
}

func (h *secretHandler) routes(r gin.IRouter) {
	r.GET("/secrets", h.list)
	r.GET("/secrets/:id", h.get)
	r.POST("/secrets", h.create)
	r.PUT("/secrets/:id", h.rename)
	r.DELETE("/secrets/:id", h.delete)
}

func (h *secretHandler) list(c *gin.Context) {
	secrets, err := h.svc.List(c.Request.Context())
	if err != nil {
		httpx.Fail(c, err)
		return
	}
	httpx.List(c, secrets, len(secrets))
}

func (h *secretHandler) get(c *gin.Context) {
	secret, err := h.svc.Get(c.Request.Context(), c.Param("id"))
	if err != nil {
		httpx.Fail(c, err)
		return
	}
	httpx.OK(c, secret)
}

type createSecretRequest struct {
	UserID string `json:"user_id" binding:"required"`
	Name   string `json:"name" binding:"required,max=255"` // the secrets.name column holds 255 characters
}

func (h *secretHandler) create(c *gin.Context) {
	var req createSecretRequest
	if err := httpx.BindJSON(c, &req); err != nil {
		httpx.Fail(c, err)
		return
	}
	secret, err := h.svc.Create(c.Request.Context(), CreateSecret(req))
	if err != nil {
		httpx.Fail(c, err)
		return
	}
	httpx.OK(c, secret)
}

type renameSecretRequest struct {
	Name string `json:"name" binding:"required,max=255"`
}

func (h *secretHandler) rename(c *gin.Context) {
	var req renameSecretRequest
	if err := httpx.BindJSON(c, &req); err != nil {
		httpx.Fail(c, err)
		return
	}
	secret, err := h.svc.Rename(c.Request.Context(), c.Param("id"), RenameSecret(req))
	if err != nil {
		httpx.Fail(c, err)
		return
	}
	httpx.OK(c, secret)
}

func (h *secretHandler) delete(c *gin.Context) {
	if err := h.svc.Delete(c.Request.Context(), c.Param("id")); err != nil {
		httpx.Fail(c, err)
		return
	}
	httpx.OK(c, nil)
}
