package models

import "errors"

// ErrNotFound is returned when a requested model configuration does not exist.
var ErrNotFound = errors.New("model not found")
