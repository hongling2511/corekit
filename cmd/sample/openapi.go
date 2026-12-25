package main

import "encoding/json"

// The OpenAPI document (openapi.json) is generated from the annotations
// below and on the handlers; `make gen` runs the generators, and CI checks
// that the result is what is committed.

//	@title			corekit sample API
//	@version		1.0
//	@description	Users, their secrets, tokens, authorization rules and tasks.
//	@description
//	@description	Every response, success or failure, is one JSON envelope: `code`, `message`, `data` and `trace_id`. `code` is 0 on success; otherwise it is a business error code, `data` is null and the HTTP status is the one registered for the code. docs/errcodes.md lists the codes. The `data` of a list is always `{"items": [...], "total": n}`; `total` counts the whole list and `items` holds the page that `page` and `page_size` ask for; an empty page is `[]`, never null.
//	@description
//	@description	Besides the failures listed with an operation, any operation can answer 100001 (500), 100005 (500), 100008 (504), 100009 (429) and, given a body that is not declared as JSON, 100011 (415).
//	@description
//	@description	Which operations exist, and whether they ask for credentials, depends on the service's configuration: /login, /refresh and authentication need the auth middleware; the authorization rules, and permission checks, the authz middleware; the task operations a Redis address. An operation that is not enabled answers 100006 (404).
//	@BasePath		/

//	@securityDefinitions.apikey	Bearer
//	@in							header
//	@name						Authorization
//	@description				`Bearer <token>`, with a token of /login or /refresh. The service may be configured to take other credentials too, such as signed requests.

// Envelope is the body of a success; the operation says what data is.
type Envelope struct {
	Code    int    `json:"code" enums:"0" example:"0"`                          // 0
	Message string `json:"message" example:"OK"`                                // for people
	TraceID string `json:"trace_id" example:"4bf92f3577b34da6a3ce929d0e0e4736"` // finds the request in logs and traces
} //	@name	Envelope

// Failure is the body of a failure.
type Failure struct {
	Code    int             `json:"code" example:"110001"`                                                 // the business error code, never 0
	Message string          `json:"message" example:"user not found"`                                      // for people
	Data    json.RawMessage `json:"data" swaggertype:"object" extensions:"x-nullable" validate:"optional"` // always null
	TraceID string          `json:"trace_id" example:"4bf92f3577b34da6a3ce929d0e0e4736"`                   // finds the request in logs and traces
} //	@name	Failure
