package main

import (
	"time"

	"github.com/gin-gonic/gin"

	"github.com/hongling2511/corekit/auth"
	"github.com/hongling2511/corekit/httpx"
)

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
	ExpiresAt time.Time `json:"expires_at" format:"date-time"`
} //	@name	Token

type loginRequest struct {
	UserID   string `json:"user_id" binding:"required"`
	Password string `json:"password" binding:"required"`
} //	@name	LoginRequest

// login exchanges a user ID and password for a token.
//
//	@Summary	Log in
//	@ID			login
//	@Tags		tokens
//	@Accept		json
//	@Produce	json
//	@Param		body	body		loginRequest	true	"Log in"
//	@Success	200		{object}	Envelope{data=tokenResponse}
//	@Failure	400		{object}	Failure	"100002 invalid request parameters"
//	@Failure	401		{object}	Failure	"100003 unauthenticated"
//	@Failure	default	{object}	Failure	"any other failure"
//	@Router		/login [post]
func (h *authHandler) login(c *gin.Context) {
	var req loginRequest
	if err := httpx.BindJSON(c, &req); err != nil {
		httpx.Fail(c, err)
		return
	}
	ctx := c.Request.Context()
	id, stamp, err := h.users.Login(ctx, req.UserID, req.Password)
	if err != nil {
		httpx.Fail(c, err)
		return
	}
	tok, err := h.jwt.Issue(ctx, id, stamp)
	if err != nil {
		httpx.Fail(c, err)
		return
	}
	httpx.OK(c, tokenResponse{Token: tok.Value, ExpiresAt: tok.ExpiresAt.UTC()})
}

type refreshRequest struct {
	Token string `json:"token" binding:"required"`
} //	@name	RefreshRequest

// refresh exchanges a token for a fresh one.
//
//	@Summary		Exchange a token for a fresh one
//	@Description	Also within the refresh window after the token expired; not once the user is deleted or their password changed.
//	@ID				refresh
//	@Tags			tokens
//	@Accept			json
//	@Produce		json
//	@Param			body	body		refreshRequest	true	"Exchange a token for a fresh one"
//	@Success		200		{object}	Envelope{data=tokenResponse}
//	@Failure		400		{object}	Failure	"100002 invalid request parameters"
//	@Failure		401		{object}	Failure	"100003 unauthenticated"
//	@Failure		default	{object}	Failure	"any other failure"
//	@Router			/refresh [post]
func (h *authHandler) refresh(c *gin.Context) {
	var req refreshRequest
	if err := httpx.BindJSON(c, &req); err != nil {
		httpx.Fail(c, err)
		return
	}
	// Only while the user still exists and their password is unchanged.
	tok, err := h.jwt.Refresh(c.Request.Context(), req.Token, h.users.CredentialStamp)
	if err != nil {
		httpx.Fail(c, err)
		return
	}
	httpx.OK(c, tokenResponse{Token: tok.Value, ExpiresAt: tok.ExpiresAt.UTC()})
}
