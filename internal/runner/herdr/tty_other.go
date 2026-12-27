//go:build !darwin && !linux

package herdr

import "context"

// Elsewhere yardr cannot look at a pane's terminal, so it types into none.
type paneTTY struct{}

func openTTY(uint64) (paneTTY, error) { return paneTTY{}, errNoTTY }

func (paneTTY) close() {}

func (paneTTY) unread() (int, error) { return 0, errNoTTY }

func (paneTTY) readUp(context.Context) error { return errNoTTY }
