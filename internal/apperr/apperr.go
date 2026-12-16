// Package apperr defines error kinds shared by services, HTTP handlers and CLI.
package apperr

import (
	"errors"
	"fmt"
	"net/http"
)

// Error is an error with an HTTP status and a stable machine readable code.
type Error struct {
	Status int
	Code   string
	Msg    string
	// Detail is passed to the client as "detail" (e.g. the token of a
	// sign-in that needs confirmation).
	Detail string
	// format and args make Msg; with them the message is said in the
	// language of the person (Localized). Empty format: Msg is the format.
	format string
	args   []any
	// inner: the error this one names the place of (Within); its message
	// follows after ": ", said in the same language
	inner *Error
}

func (e *Error) Error() string { return e.Msg }

func newf(status int, code, format string, a ...any) *Error {
	return &Error{Status: status, Code: code, Msg: fmt.Sprintf(format, a...), format: format, args: a}
}

// Constructors.
// New returns an error with a status and code.
func New(status int, code, msg string) error { return &Error{Status: status, Code: code, Msg: msg} }

func BadRequest(format string, a ...any) error {
	return newf(http.StatusBadRequest, "bad_request", format, a...)
}
func NotFound(what string) error {
	// the whole message is the text to translate ("page not found")
	return &Error{Status: http.StatusNotFound, Code: "not_found", Msg: what + " not found"}
}
func Forbidden(format string, a ...any) error {
	return newf(http.StatusForbidden, "forbidden", format, a...)
}
func Conflict(format string, a ...any) error {
	return newf(http.StatusConflict, "conflict", format, a...)
}

// Busy is the error for work the server cannot take on right now (503);
// nothing was changed and the request can be repeated.
func Busy(format string, a ...any) error {
	return newf(http.StatusServiceUnavailable, "busy", format, a...)
}

// Within names the place of err (e.g. "element %d" of a template): the
// message becomes "<place>: <message of err>", status, code and detail stay.
// Both parts are said in the language of the person. An error that is no
// *Error stays as it is.
func Within(err error, format string, a ...any) error {
	var e *Error
	if !errors.As(err, &e) {
		return err
	}
	place := fmt.Sprintf(format, a...)
	return &Error{Status: e.Status, Code: e.Code, Msg: place + ": " + e.Msg, Detail: e.Detail, format: format, args: a, inner: e}
}

// Refused is content the server understood but will not keep (422), with
// a code of its own (e.g. "file_refused" by a scanner); nothing was
// stored.
func Refused(code, format string, a ...any) error {
	return newf(http.StatusUnprocessableEntity, code, format, a...)
}

func TooLarge(format string, a ...any) error {
	return newf(http.StatusRequestEntityTooLarge, "too_large", format, a...)
}
func TooMany(format string, a ...any) error {
	return newf(http.StatusTooManyRequests, "rate_limited", format, a...)
}

// LinkRequired: a sign-in uses the e-mail address of an existing account;
// the user confirms the link by signing in with that account (token).
func LinkRequired(token string) error {
	return &Error{Status: http.StatusConflict, Code: "link_required", Detail: token,
		Msg: "an account with this e-mail address exists: sign in with it once to link this sign-in"}
}

// Sentinel errors.
var (
	ErrUnauthorized = &Error{Status: http.StatusUnauthorized, Code: "unauthorized", Msg: "authentication required"}
	ErrForbidden    = &Error{Status: http.StatusForbidden, Code: "forbidden", Msg: "permission denied"}
	ErrInvalidLogin = &Error{Status: http.StatusUnauthorized, Code: "invalid_credentials", Msg: "invalid username or password"}
)

// Status returns the HTTP status for err (500 for unknown errors).
func Status(err error) (int, string, string) {
	var e *Error
	if errors.As(err, &e) {
		return e.Status, e.Code, e.Msg
	}
	// errors of other packages that describe a wrong request
	var ce interface{ ClientError() bool }
	if errors.As(err, &ce) && ce.ClientError() {
		return http.StatusBadRequest, "bad_request", err.Error()
	}
	// invalid input that only the database noticed (e.g. NUL characters,
	// invalid UTF-8): a client error, not an internal one
	var sc interface{ SQLState() string }
	if errors.As(err, &sc) {
		switch sc.SQLState() {
		case "22021", "22P05", "22001", "22003", "22007", "22008", "2201B", "22023", "22P02":
			return http.StatusBadRequest, "bad_request", "invalid characters or values in the request"
		}
	}
	return http.StatusInternalServerError, "internal", "internal server error"
}
