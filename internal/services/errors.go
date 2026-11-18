package services

import "net/http"

// Error carries an HTTP status alongside a message that is safe to show a
// caller, so handlers can translate service failures without switching on
// sentinel values.
type Error struct {
	Status  int
	Message string
}

func (e *Error) Error() string { return e.Message }

func NewError(status int, message string) *Error {
	return &Error{Status: status, Message: message}
}

func BadRequest(message string) *Error   { return NewError(http.StatusBadRequest, message) }
func Unauthorized(message string) *Error { return NewError(http.StatusUnauthorized, message) }
func Forbidden(message string) *Error    { return NewError(http.StatusForbidden, message) }
func NotFound(message string) *Error     { return NewError(http.StatusNotFound, message) }
func Conflict(message string) *Error     { return NewError(http.StatusConflict, message) }

// ServiceUnavailable reports that the server cannot carry the request out as
// it is configured — an unconfigured mailer, say — rather than that the
// caller asked for something wrong.
func ServiceUnavailable(message string) *Error {
	return NewError(http.StatusServiceUnavailable, message)
}
