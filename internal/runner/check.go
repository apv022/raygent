package runner

import "context"

// CheckAccess runs the owner's access check of ctx (WithAccessCheck), for work outside the
// Workbox that takes many steps: revoked access stops the next step.
func CheckAccess(ctx context.Context) error { return checkAccess(ctx) }
