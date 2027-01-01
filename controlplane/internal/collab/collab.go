// Package collab holds the shared concurrency primitives for collaboration on work items (ADR-0220 §2, amended by
// ADR-0221): the process-wide mutex that serializes ownership changes and gate decisions in the UI listener, the
// per-item Kubernetes Lease the ownership store uses to serialize owner transfers across processes, plus the client
// error kinds the UI listener maps to HTTP statuses.
package collab

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"sync"
)

// Client errors returned to the UI listener (mapped to 404/403/409/400).
var (
	ErrNotFound  = errors.New("not found")
	ErrForbidden = errors.New("forbidden")
	ErrConflict  = errors.New("conflict")
	ErrInvalid   = errors.New("invalid")
)

// Mutex serializes ownership changes and gate decisions in the UI listener, so they cannot interleave.
type Mutex struct{ mu sync.Mutex }

// Lock acquires the lock; Unlock releases it.
func (m *Mutex) Lock()   { m.mu.Lock() }
func (m *Mutex) Unlock() { m.mu.Unlock() }

func randomHex(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}
