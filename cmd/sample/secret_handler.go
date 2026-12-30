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

// list answers a page of the secrets, without the keys.
//
//	@Summary		List the secrets
//	@Description	A page of them, in creation order, without their keys.
//	@ID				listSecrets
//	@Tags			secrets
//	@Produce		json
//	@Param			page		query	int	false	"counts from 1"				minimum(1)	default(1)
//	@Param			page_size	query	int	false	"the most items in a page"	minimum(1)	maximum(100)	default(20)
//	@Security		Bearer
//	@Success		200		{object}	Envelope{data=object{items=[]Secret,total=int}}
//	@Failure		400		{object}	Failure	"100002 invalid request parameters"
//	@Failure		401		{object}	Failure	"100003 unauthenticated"
//	@Failure		403		{object}	Failure	"100004 permission denied"
//	@Failure		default	{object}	Failure	"any other failure"
//	@Router			/secrets [get]
func (h *secretHandler) list(c *gin.Context) {
	page, err := httpx.BindPage(c)
	if err != nil {
		httpx.Fail(c, err)
		return
	}
	secrets, total, err := h.svc.List(c.Request.Context(), page.Limit(), page.Offset())
	if err != nil {
		httpx.Fail(c, err)
		return
	}
	httpx.List(c, secrets, total)
}

// get answers one secret, without its key.
//
//	@Summary		Get a secret
//	@Description	Without its key.
//	@ID				getSecret
//	@Tags			secrets
//	@Produce		json
//	@Param			id	path	string	true	"secret ID"
//	@Security		Bearer
//	@Success		200		{object}	Envelope{data=Secret}
//	@Failure		401		{object}	Failure	"100003 unauthenticated"
//	@Failure		403		{object}	Failure	"100004 permission denied"
//	@Failure		404		{object}	Failure	"110002 secret not found"
//	@Failure		default	{object}	Failure	"any other failure"
//	@Router			/secrets/{id} [get]
func (h *secretHandler) get(c *gin.Context) {
	secret, err := h.svc.Get(c.Request.Context(), c.Param("id"))
	if err != nil {
		httpx.Fail(c, err)
		return
	}
	httpx.OK(c, secret)
}

// createSecretRequest: the secrets.name column holds 255 characters.
type createSecretRequest struct {
	UserID string `json:"user_id" binding:"required"`
	Name   string `json:"name" binding:"required,max=255"`
} //	@name	CreateSecretRequest

// create makes a secret and answers its key, this once.
//
//	@Summary		Create a secret
//	@Description	Its key is shown in this answer only. With authentication on, callers can create secrets for themselves only; for anyone else the answer is 100004.
//	@ID				createSecret
//	@Tags			secrets
//	@Accept			json
//	@Produce		json
//	@Param			body	body	createSecretRequest	true	"Create a secret"
//	@Security		Bearer
//	@Success		200		{object}	Envelope{data=Secret}
//	@Failure		400		{object}	Failure	"100002 invalid request parameters"
//	@Failure		401		{object}	Failure	"100003 unauthenticated"
//	@Failure		403		{object}	Failure	"100004 permission denied"
//	@Failure		404		{object}	Failure	"110001 user not found"
//	@Failure		default	{object}	Failure	"any other failure"
//	@Router			/secrets [post]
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
} //	@name	RenameSecretRequest

// rename renames a secret.
//
//	@Summary	Rename a secret
//	@ID			renameSecret
//	@Tags		secrets
//	@Accept		json
//	@Produce	json
//	@Param		id		path	string				true	"secret ID"
//	@Param		body	body	renameSecretRequest	true	"Rename a secret"
//	@Security	Bearer
//	@Success	200		{object}	Envelope{data=Secret}
//	@Failure	400		{object}	Failure	"100002 invalid request parameters"
//	@Failure	401		{object}	Failure	"100003 unauthenticated"
//	@Failure	403		{object}	Failure	"100004 permission denied"
//	@Failure	404		{object}	Failure	"110002 secret not found"
//	@Failure	default	{object}	Failure	"any other failure"
//	@Router		/secrets/{id} [put]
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

// delete removes a secret.
//
//	@Summary	Delete a secret
//	@ID			deleteSecret
//	@Tags		secrets
//	@Produce	json
//	@Param		id	path	string	true	"secret ID"
//	@Security	Bearer
//	@Success	200		{object}	Envelope{data=object}	"data is null"
//	@Failure	401		{object}	Failure					"100003 unauthenticated"
//	@Failure	403		{object}	Failure					"100004 permission denied"
//	@Failure	404		{object}	Failure					"110002 secret not found"
//	@Failure	default	{object}	Failure					"any other failure"
//	@Router		/secrets/{id} [delete]
func (h *secretHandler) delete(c *gin.Context) {
	if err := h.svc.Delete(c.Request.Context(), c.Param("id")); err != nil {
		httpx.Fail(c, err)
		return
	}
	httpx.OK(c, nil)
}
