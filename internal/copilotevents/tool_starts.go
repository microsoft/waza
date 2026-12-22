package copilotevents

// OpenToolStarts indexes unmatched starts by call ID and start position.
type OpenToolStarts map[string][]int

func (starts OpenToolStarts) Add(id string, position int) {
	starts[id] = append(starts[id], position)
}

// Complete pairs an event with the earliest open start. The SDK completion
// carries only a call ID, so FIFO cannot establish identity for overlapping IDs.
func (starts OpenToolStarts) Complete(id string) (int, bool) {
	positions := starts[id]
	switch len(positions) {
	case 0:
		return 0, false
	case 1:
		delete(starts, id)
	default:
		starts[id] = positions[1:]
	}
	return positions[0], true
}
