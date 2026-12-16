package sessionlog

import "fmt"

// Fork returns a copy of the log up to and including atSeq. The prefix keeps
// its original sequence numbers, so a forked session can still reference the
// events it inherited.
func Fork(events []Event, atSeq int64) ([]Event, error) {
	if atSeq < 0 {
		return nil, fmt.Errorf("sessionlog: fork seq %d is negative", atSeq)
	}
	if atSeq >= int64(len(events)) {
		return nil, fmt.Errorf("sessionlog: fork seq %d out of range (len=%d)", atSeq, len(events))
	}
	return cloneEvents(events[:atSeq+1]), nil
}

// Clone returns a deep copy of events.
func Clone(events []Event) []Event {
	return cloneEvents(events)
}
