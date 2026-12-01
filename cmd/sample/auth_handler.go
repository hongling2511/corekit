package main

import (
	"time"

	"github.com/gin-gonic/gin"

	"github.com/hongling2511/corekit/auth"
	"github.com/hongling2511/corekit/httpx"
)

// publicRoutes are the routes the auth middleware lets through: those that
// hand out tokens.
var publicRoutes = []string{"/login", "/refresh"}

// authHandler exchanges a user's ID and password for a token, and a token
// for a fresh one.
type authHandler struct {
	users *userService
	jwt   *auth.JWT
}

func (h *authHandler) routes(r gin.IRouter) {
	r.POST("/login", h.login)
	r.POST("/refresh", h.refresh)
}

// tokenResponse is the data of a login or refresh.
type tokenResponse struct {
	Token     string    `json:"token"`
	ExpiresAt time.Time `json:"expires_at"`
}

type loginRequest struct {
	UserID   string `json:"user_id" binding:"required"`
	Password string `json:"password" binding:"required"`
}

func (h *authHandler) login(c *gin.Context) {
	var req loginRequest
	if err := httpx.BindJSON(c, &req); err != nil {
		httpx.Fail(c, err)
		return
	}
	ctx := c.Request.Context()
	id, err := h.users.CheckPassword(ctx, req.UserID, req.Password)
	if err != nil {
		httpx.Fail(c, err)
		return
	}
	tok, err := h.jwt.Issue(ctx, id)
	if err != nil {
		httpx.Fail(c, err)
		return
	}
	httpx.OK(c, tokenResponse{Token: tok.Value, ExpiresAt: tok.ExpiresAt.UTC()})
}

type refreshRequest struct {
	Token string `json:"token" binding:"required"`
}

func (h *authHandler) refresh(c *gin.Context) {
	var req refreshRequest
	if err := httpx.BindJSON(c, &req); err != nil {
		httpx.Fail(c, err)
		return
	}
	tok, err := h.jwt.Refresh(c.Request.Context(), req.Token)
	if err != nil {
		httpx.Fail(c, err)
		return
	}
	httpx.OK(c, tokenResponse{Token: tok.Value, ExpiresAt: tok.ExpiresAt.UTC()})
}
