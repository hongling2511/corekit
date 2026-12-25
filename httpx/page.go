package httpx

import (
	"fmt"
	"math"
	"strconv"

	"github.com/gin-gonic/gin"

	"github.com/hongling2511/corekit/errx"
)

const (
	// DefaultPageSize is the page size of a request that names none.
	DefaultPageSize = 20
	// MaxPageSize is the largest page size a request may ask for.
	MaxPageSize = 100
)

// Page is the page of a list that a request asks for.
type Page struct {
	Number int // from 1
	Size   int // items per page, 1 to MaxPageSize
}

// BindPage reads the page a list request asks for from its query
// parameters page (from 1, by default 1) and page_size (1 to MaxPageSize,
// by default DefaultPageSize). A value that is not an integer or is out of
// range is errx.ErrBind, ready for Fail.
func BindPage(c *gin.Context) (Page, error) {
	number, err := queryInt(c, "page", 1, math.MaxInt)
	if err != nil {
		return Page{}, err
	}
	size, err := queryInt(c, "page_size", DefaultPageSize, MaxPageSize)
	if err != nil {
		return Page{}, err
	}
	return Page{Number: number, Size: size}, nil
}

// Limit is the most items the page holds.
func (p Page) Limit() int { return p.Size }

// Offset is the number of items before the page; for a page too far out
// for an int, the largest int, which is past the end of any list too.
func (p Page) Offset() int {
	if p.Number-1 > math.MaxInt/p.Size {
		return math.MaxInt
	}
	return (p.Number - 1) * p.Size
}

// queryInt returns the query parameter name, from 1 to most, or def when
// the request has none.
func queryInt(c *gin.Context, name string, def, most int) (int, error) {
	s, ok := c.GetQuery(name)
	if !ok {
		return def, nil
	}
	n, err := strconv.Atoi(s)
	if err != nil {
		return 0, errx.ErrBind.Wrap(err, "query parameter "+name)
	}
	if n < 1 || n > most {
		return 0, errx.ErrBind.Wrap(nil, fmt.Sprintf("query parameter %s: %d is not from 1 to %d", name, n, most))
	}
	return n, nil
}
