// Package apperr defines the stable API error shape used by every failing response.
package apperr

type Error struct {
	Status  int
	Code    string
	Message string
	Details map[string]any
}

func New(status int, code, message string) *Error {
	return &Error{Status: status, Code: code, Message: message, Details: map[string]any{}}
}

func WithDetails(status int, code, message string, details map[string]any) *Error {
	if details == nil {
		details = map[string]any{}
	}
	return &Error{Status: status, Code: code, Message: message, Details: details}
}

func (e *Error) Error() string { return e.Code }
