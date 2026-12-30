# Error codes

| Code | HTTP status | gRPC code | Message |
| --- | --- | --- | --- |
| 100001 | 500 | 13 | internal error |
| 100002 | 400 | 3 | invalid request parameters |
| 100003 | 401 | 16 | unauthenticated |
| 100004 | 403 | 7 | permission denied |
| 100005 | 500 | 13 | database error |
| 100006 | 404 | 5 | route not found |
| 100007 | 405 | 2 | method not allowed |
| 100008 | 504 | 4 | request timed out |
| 100009 | 429 | 8 | too many requests |
| 100010 | 499 | 1 | client closed request |
| 100011 | 415 | 2 | unsupported media type |
| 110001 | 404 | 5 | user not found |
| 110002 | 404 | 5 | secret not found |
| 110003 | 404 | 5 | authorization rule not found |
| 110004 | 409 | 6 | user name already exists |
