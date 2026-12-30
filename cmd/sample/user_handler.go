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

// list answers a page of the users.
//
//	@Summary		List the users
//	@Description	A page of them, in creation order.
//	@ID				listUsers
//	@Tags			users
//	@Produce		json
//	@Param			page		query	int	false	"counts from 1"				minimum(1)	default(1)
//	@Param			page_size	query	int	false	"the most items in a page"	minimum(1)	maximum(100)	default(20)
//	@Security		Bearer
//	@Success		200		{object}	Envelope{data=object{items=[]User,total=int}}
//	@Failure		400		{object}	Failure	"100002 invalid request parameters"
//	@Failure		401		{object}	Failure	"100003 unauthenticated"
//	@Failure		403		{object}	Failure	"100004 permission denied"
//	@Failure		default	{object}	Failure	"any other failure"
//	@Router			/users [get]
func (h *userHandler) list(c *gin.Context) {
	page, err := httpx.BindPage(c)
	if err != nil {
		httpx.Fail(c, err)
		return
	}
	users, total, err := h.svc.List(c.Request.Context(), page.Limit(), page.Offset())
	if err != nil {
		httpx.Fail(c, err)
		return
	}
	httpx.List(c, users, total)
}

// get answers one user.
//
//	@Summary	Get a user
//	@ID			getUser
//	@Tags		users
//	@Produce	json
//	@Param		id	path	string	true	"user ID"
//	@Security	Bearer
//	@Success	200		{object}	Envelope{data=User}
//	@Failure	401		{object}	Failure	"100003 unauthenticated"
//	@Failure	403		{object}	Failure	"100004 permission denied"
//	@Failure	404		{object}	Failure	"110001 user not found"
//	@Failure	default	{object}	Failure	"any other failure"
//	@Router		/users/{id} [get]
func (h *userHandler) get(c *gin.Context) {
	user, err := h.svc.Get(c.Request.Context(), c.Param("id"))
	if err != nil {
		httpx.Fail(c, err)
		return
	}
	httpx.OK(c, user)
}

// userRequest: the users.name column holds 255 characters.
type userRequest struct {
	Name string `json:"name" binding:"required,max=255"`
} //	@name	UpdateUserRequest

// createUserRequest has no binding rules: the service checks both fields,
// for every caller. The other tags only document its rules.
type createUserRequest struct {
	Name     string `json:"name" maxLength:"255"`
	Password string `json:"password" validate:"optional"` // at most 72 bytes; a user without one cannot log in
} //	@name	CreateUserRequest

// create makes a user, with their first secret.
//
//	@Summary		Create a user
//	@Description	Names are unique, ignoring case. The user gets a first secret, named default. Without a password they cannot log in.
//	@ID				createUser
//	@Tags			users
//	@Accept			json
//	@Produce		json
//	@Param			body	body	createUserRequest	true	"Create a user"
//	@Security		Bearer
//	@Success		200		{object}	Envelope{data=User}
//	@Failure		400		{object}	Failure	"100002 invalid request parameters"
//	@Failure		401		{object}	Failure	"100003 unauthenticated"
//	@Failure		403		{object}	Failure	"100004 permission denied"
//	@Failure		409		{object}	Failure	"110004 user name already exists"
//	@Failure		default	{object}	Failure	"any other failure"
//	@Router			/users [post]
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

// update renames a user.
//
//	@Summary	Rename a user
//	@ID			updateUser
//	@Tags		users
//	@Accept		json
//	@Produce	json
//	@Param		id		path	string		true	"user ID"
//	@Param		body	body	userRequest	true	"Rename a user"
//	@Security	Bearer
//	@Success	200		{object}	Envelope{data=User}
//	@Failure	400		{object}	Failure	"100002 invalid request parameters"
//	@Failure	401		{object}	Failure	"100003 unauthenticated"
//	@Failure	403		{object}	Failure	"100004 permission denied"
//	@Failure	404		{object}	Failure	"110001 user not found"
//	@Failure	409		{object}	Failure	"110004 user name already exists"
//	@Failure	default	{object}	Failure	"any other failure"
//	@Router		/users/{id} [put]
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

// delete removes a user and their secrets.
//
//	@Summary	Delete a user and their secrets
//	@ID			deleteUser
//	@Tags		users
//	@Produce	json
//	@Param		id	path	string	true	"user ID"
//	@Security	Bearer
//	@Success	200		{object}	Envelope{data=object}	"data is null"
//	@Failure	401		{object}	Failure					"100003 unauthenticated"
//	@Failure	403		{object}	Failure					"100004 permission denied"
//	@Failure	404		{object}	Failure					"110001 user not found"
//	@Failure	default	{object}	Failure					"any other failure"
//	@Router		/users/{id} [delete]
func (h *userHandler) delete(c *gin.Context) {
	if err := h.svc.Delete(c.Request.Context(), c.Param("id")); err != nil {
		httpx.Fail(c, err)
		return
	}
	httpx.OK(c, nil)
}

// me answers the user who sent the request.
//
//	@Summary	Get the current user
//	@ID			getMe
//	@Tags		users
//	@Produce	json
//	@Security	Bearer
//	@Success	200		{object}	Envelope{data=User}
//	@Failure	401		{object}	Failure	"100003 unauthenticated"
//	@Failure	403		{object}	Failure	"100004 permission denied"
//	@Failure	default	{object}	Failure	"any other failure"
//	@Router		/me [get]
func (h *userHandler) me(c *gin.Context) {
	user, err := h.svc.Me(c.Request.Context())
	if err != nil {
		httpx.Fail(c, err)
		return
	}
	httpx.OK(c, user)
}
