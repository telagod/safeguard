// Package leasepolicy contains the fixed lifetime contract shared by runner,
// worker init and the optional shared-mode MCP sidecar.
package leasepolicy

import "time"

const (
	MaxTimeoutMS = 3600000
	TTL          = 45 * time.Second
	// Bound setup and cleanup in addition to the requested call timeout.
	SetupAllowance  = 5 * time.Minute
	MaxCallLifetime = MaxTimeoutMS*time.Millisecond + SetupAllowance
	// Stop new admissions before the oldest possible container reaches
	// its independent deadline. A healthy last call has its full budget.
	ContainerLifetime = 2 * MaxTimeoutMS * time.Millisecond
	RotateAfter       = ContainerLifetime - MaxCallLifetime - SetupAllowance
)
