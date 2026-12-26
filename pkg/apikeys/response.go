package apikeys

import (
	"errors"
	"net/http"
	"strconv"

	"github.com/hmmdlthf/golaravel/pkg/context"
)

const (
	defaultLimit = 50
	maxLimit     = 100
)

// Fail answers with the API's one error shape:
//
//	{"error": {"code": "not_found", "message": "..."}}
//
// Programs read the code, people the message.
func Fail(c *context.Context, status int, code, message string) error {
	return c.JSON(status, map[string]any{"error": map[string]string{"code": code, "message": message}})
}

// NotFound answers 404.
func NotFound(c *context.Context, what string) error {
	return Fail(c, http.StatusNotFound, "not_found", what+" not found.")
}

// Invalid answers 422: something in the request is wrong.
func Invalid(c *context.Context, message string) error {
	return Fail(c, http.StatusUnprocessableEntity, "invalid", message)
}

// Page is the part of a list a request asks for with ?limit= and ?cursor=.
// Rows are walked by id, so rows added meanwhile shift nothing.
type Page struct {
	Limit int
	// After is the id of the last row of the page before; 0 for the first.
	After int64
}

// Fetch is how many rows to read: one more than the page holds, which tells
// Send whether there is a next page.
func (p Page) Fetch() int { return p.Limit + 1 }

// ReadPage reads the page of a request: 50 rows, at most 100.
func ReadPage(c *context.Context) (Page, error) {
	p := Page{Limit: defaultLimit}
	if raw := c.Query("limit"); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 1 || n > maxLimit {
			return p, errors.New("limit must be a number from 1 to 100.")
		}
		p.Limit = n
	}
	if raw := c.Query("cursor"); raw != "" {
		n, err := strconv.ParseInt(raw, 10, 64)
		if err != nil || n < 1 {
			return p, errors.New("cursor must be the next_cursor of the page before.")
		}
		p.After = n
	}
	return p, nil
}

// Send answers with one page of a list:
//
//	{"data": [...], "next_cursor": "812"}
//
// rows are up to p.Fetch() rows; next_cursor is null on the last page.
func Send[T any](c *context.Context, p Page, rows []T, id func(T) int64) error {
	var next any
	if len(rows) > p.Limit {
		rows = rows[:p.Limit]
		next = strconv.FormatInt(id(rows[len(rows)-1]), 10)
	}
	if rows == nil {
		rows = []T{}
	}
	return c.JSON(http.StatusOK, map[string]any{"data": rows, "next_cursor": next})
}
