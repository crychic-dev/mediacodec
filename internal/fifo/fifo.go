// Package fifo pops the front of a slice that serves as a queue.
package fifo

// Pop removes and returns the first element of q. The rest move forward,
// so the slice keeps its memory and a queue that is drained as it fills
// stops allocating; reslicing past the front would shrink its capacity
// until every append allocated again.
func Pop[T any](q *[]T) (T, bool) {
	var zero T
	s := *q
	if len(s) == 0 {
		return zero, false
	}
	v := s[0]
	n := copy(s, s[1:])
	s[n] = zero
	*q = s[:n]
	return v, true
}
