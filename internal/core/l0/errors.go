package l0

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"

	"github.com/dostark/exaix-go/internal/leaf"
)

const (
	defaultErrorName = "Error"
	plannedFormat    = "Request %s is planned. Reject its plan with 'exactl plan reject <plan-id>' instead."
	inFlightFormat   = "Request %s is %s and in flight. Retry when it settles."
)

// sameKind reports whether target has the error kind T. The Is methods of the error kinds use it.
func sameKind[T error](target error) bool {
	_, ok := errors.AsType[T](target)
	return ok
}

// ReferenceError is an error whose fixed text matches the reference message.
type ReferenceError string

// Error returns the fixed text.
func (e ReferenceError) Error() string { return string(e) }

type namedError interface {
	error
	Name() string
}

// errorName returns the kind name of err, or the generic name when the error has none.
func errorName(err error) string {
	if named, ok := errors.AsType[namedError](err); ok {
		return named.Name()
	}
	return defaultErrorName
}

// ErrorContext holds the scalar JSON values that an error carries for debugging.
type ErrorContext map[string]json.RawMessage

// ContextError is an error with a structured context and a cause chain.
type ContextError struct {
	Message string
	Context ErrorContext
	Cause   error
}

// NewContextError builds a ContextError. It copies the context so a later change by the caller has no effect.
func NewContextError(message string, context ErrorContext, cause error) *ContextError {
	return &ContextError{Message: message, Context: maps.Clone(context), Cause: cause}
}

// Name returns the kind name of the error.
func (*ContextError) Name() string { return "ContextError" }

// Error returns the message.
func (e *ContextError) Error() string { return e.Message }

// Unwrap returns the cause so that errors.Is and errors.As see it.
func (e *ContextError) Unwrap() error { return e.Cause }

// Is reports whether target is a ContextError.
func (*ContextError) Is(target error) bool { return sameKind[*ContextError](target) }

type errorCause struct {
	Name    string `json:"name"`
	Message string `json:"message"`
}

// MarshalJSON writes the name, message, context and a summary of the cause.
func (e *ContextError) MarshalJSON() ([]byte, error) {
	context := e.Context
	if context == nil {
		context = ErrorContext{}
	}
	out := struct {
		Name    string       `json:"name"`
		Message string       `json:"message"`
		Context ErrorContext `json:"context"`
		Cause   *errorCause  `json:"cause,omitzero"`
	}{Name: e.Name(), Message: e.Message, Context: context}
	if e.Cause != nil {
		out.Cause = &errorCause{Name: errorName(e.Cause), Message: e.Cause.Error()}
	}
	return json.Marshal(out)
}

// SafeErrorDetails is the internal data that a SafeError keeps out of its message.
type SafeErrorDetails struct {
	ErrorCode       string
	UserMessage     string
	InternalMessage string
	InternalName    string
}

// SafeError is an error whose message is safe to show to a user. The internal error stays out of the message,
// the JSON form and the cause chain.
type SafeError struct {
	Message   string
	ErrorCode string
	internal  error
}

// NewSafeError builds a SafeError. The internal error can be nil.
func NewSafeError(userMessage, errorCode string, internal error) *SafeError {
	return &SafeError{Message: userMessage, ErrorCode: errorCode, internal: internal}
}

// Name returns the kind name of the error.
func (*SafeError) Name() string { return "SafeError" }

// Error returns the user message.
func (e *SafeError) Error() string { return e.Message }

// Is reports whether target is a SafeError.
func (*SafeError) Is(target error) bool { return sameKind[*SafeError](target) }

// String returns the name, the message and the code.
func (e *SafeError) String() string {
	return fmt.Sprintf("%s: %s (code: %s)", e.Name(), e.Message, e.ErrorCode)
}

// MarshalJSON writes the name, message and code without the internal error.
func (e *SafeError) MarshalJSON() ([]byte, error) {
	return json.Marshal(struct {
		Name      string `json:"name"`
		Message   string `json:"message"`
		ErrorCode string `json:"errorCode"`
	}{Name: e.Name(), Message: e.Message, ErrorCode: e.ErrorCode})
}

// InternalDetails returns the data that a caller can log. The second result is false without an internal error.
func (e *SafeError) InternalDetails() (SafeErrorDetails, bool) {
	if e.internal == nil {
		return SafeErrorDetails{}, false
	}
	return SafeErrorDetails{
		ErrorCode:       e.ErrorCode,
		UserMessage:     e.Message,
		InternalMessage: e.internal.Error(),
		InternalName:    errorName(e.internal),
	}, true
}

// ContextBudgetExceededError reports that the estimated tokens exceed the context window of a model.
type ContextBudgetExceededError struct {
	Message          string
	Model            string
	ContextWindow    int
	EstimatedTokens  int
	SectionBreakdown map[string]int
}

// Name returns the kind name of the error.
func (*ContextBudgetExceededError) Name() string { return "ContextBudgetExceededError" }

// Error returns the message.
func (e *ContextBudgetExceededError) Error() string { return e.Message }

// Is reports whether target is a ContextBudgetExceededError.
func (*ContextBudgetExceededError) Is(target error) bool {
	return sameKind[*ContextBudgetExceededError](target)
}

// RequestCancelNotAllowedError reports a request in a status that cancellation does not accept.
type RequestCancelNotAllowedError struct {
	RequestID string
	Status    leaf.RequestStatus
}

// Name returns the kind name of the error.
func (*RequestCancelNotAllowedError) Name() string { return "RequestCancelNotAllowedError" }

// Error tells the user what to do instead of cancelling a request in this status.
func (e *RequestCancelNotAllowedError) Error() string {
	switch e.Status {
	case leaf.RequestStatusPlanned:
		return fmt.Sprintf(plannedFormat, e.RequestID)
	case leaf.RequestStatusAnalyzing, leaf.RequestStatusEnriching, leaf.RequestStatusRefining,
		leaf.RequestStatusInProgress:
		return fmt.Sprintf(inFlightFormat, e.RequestID, e.Status)
	default:
		return fmt.Sprintf("Request %s is already %s.", e.RequestID, e.Status)
	}
}

// Is reports whether target is a RequestCancelNotAllowedError.
func (*RequestCancelNotAllowedError) Is(target error) bool {
	return sameKind[*RequestCancelNotAllowedError](target)
}

// RequestIDError reports an empty request id, a prefix that is too short, or a prefix with many matches.
type RequestIDError struct {
	Message string
	Matches []string
}

// Name returns the kind name of the error.
func (*RequestIDError) Name() string { return "RequestIdError" }

// Error returns the message.
func (e *RequestIDError) Error() string { return e.Message }

// Is reports whether target is a RequestIDError.
func (*RequestIDError) Is(target error) bool { return sameKind[*RequestIDError](target) }

// RequestNotFoundError reports that no request matches the id.
type RequestNotFoundError struct {
	RequestID string
}

// Name returns the kind name of the error.
func (*RequestNotFoundError) Name() string { return "RequestNotFoundError" }

// Error returns the message.
func (e *RequestNotFoundError) Error() string { return "Request not found: " + e.RequestID }

// Is reports whether target is a RequestNotFoundError.
func (*RequestNotFoundError) Is(target error) bool { return sameKind[*RequestNotFoundError](target) }

// RequestStatusInvalidError reports a request file whose status is not a request status.
type RequestStatusInvalidError struct {
	RequestID string
}

// Name returns the kind name of the error.
func (*RequestStatusInvalidError) Name() string { return "RequestStatusInvalidError" }

// Error returns the message.
func (e *RequestStatusInvalidError) Error() string {
	return fmt.Sprintf("Request %s has no valid status.", e.RequestID)
}

// Is reports whether target is a RequestStatusInvalidError.
func (*RequestStatusInvalidError) Is(target error) bool {
	return sameKind[*RequestStatusInvalidError](target)
}
