package server

// HoldSessionLock takes the lock of the per-session turn counts and returns the function that gives it back. For tests that
// need to stop a stream at the moment it gives its session slot back.
func (s *Server) HoldSessionLock() (unlock func()) {
	s.sessMu.Lock()
	return s.sessMu.Unlock
}
