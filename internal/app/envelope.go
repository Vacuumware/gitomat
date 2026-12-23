package app

import (
	"encoding/json"
	"errors"
	"io"
)

// Envelope is the single JSON object of a --json result (spec §6.1). The web
// serves the same object so that both adapters encode results identically.
type Envelope struct {
	OK    bool   `json:"ok"`
	Data  any    `json:"data,omitempty"`
	Error *Error `json:"error,omitempty"`
}

// AsError returns err as an *Error, reporting any other error as io_error.
func AsError(err error) *Error {
	var appErr *Error
	if errors.As(err, &appErr) {
		return appErr
	}
	return Errorf(CodeIO, "%v", err)
}

// WriteJSON writes v as one line of JSON without HTML escaping.
func WriteJSON(w io.Writer, v any) error {
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	return enc.Encode(v)
}
