package v1

import "errors"

/* import */
///
var (
	ErrNotFound         = errors.New("instance not found")
	ErrExecutorNotFound = errors.New("executor not found")
	ErrAlreadyResumed  = errors.New("already resumed, cannot repeat execute")
	ErrSuspended        = errors.New("node suspended, waiting for resume")
	ErrTerminated       = errors.New("instance already terminated")
)

func init () {
	//
}
