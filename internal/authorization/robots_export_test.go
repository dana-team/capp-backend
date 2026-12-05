package authorization

import "time"

// SetRobotClock replaces the store's clock in tests.
func (s *RobotStore) SetRobotClock(now func() time.Time) { s.now = now }

// MarkRobotDegraded records a watch failure (or recovery) in tests, as the
// informer's list/watch functions and error handler do.
func (s *RobotStore) MarkRobotDegraded(namespace string, degraded bool) {
	s.setDegraded(namespace, degraded)
}
