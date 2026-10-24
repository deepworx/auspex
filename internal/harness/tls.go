package harness

// ALSAddr is the address of the service's ALS listener, for clients that
// dial it without OpenStream.
func (h *Harness) ALSAddr() string { return h.service.ALSAddr().String() }
