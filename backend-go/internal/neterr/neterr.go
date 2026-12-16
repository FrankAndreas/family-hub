// Package neterr says what went wrong in a call to another server without the error's text, which may have addresses in
// it: for the log.
package neterr

import (
	"errors"
	"fmt"
	"net"
)

// Status is the status of an answer that is no success.
type Status int

func (e Status) Error() string { return fmt.Sprintf("status %d", int(e)) }

// Kind is "status <n>" for a Status, "timeout", or else the type of the innermost error.
func Kind(err error) string {
	var status Status
	var slow net.Error
	switch {
	case errors.As(err, &status):
		return status.Error()
	case errors.As(err, &slow) && slow.Timeout():
		return "timeout"
	}
	for inner := errors.Unwrap(err); inner != nil; inner = errors.Unwrap(err) {
		err = inner
	}
	return fmt.Sprintf("%T", err)
}
