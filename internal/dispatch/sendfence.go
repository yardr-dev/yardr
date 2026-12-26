package dispatch

import (
	"context"
	"errors"
	"fmt"
)

// ErrSendFenced is returned when a send fence or a hold check refuses a send
// before any keys are typed. It is not a RuntimeError: the send was refused,
// not lost.
var ErrSendFenced = errors.New("the send was refused before anything was typed")

type sendFenceKey struct{}

// WithSendFence attaches check to ctx so the runner asks it before typing.
func WithSendFence(ctx context.Context, check func(context.Context) error) context.Context {
	return context.WithValue(ctx, sendFenceKey{}, check)
}

type holdCheckKey struct{}

// withHoldCheck attaches check to ctx so the runner asks it before typing, as
// it asks a send fence. It is not one to HasSendFence: a fence binds a send to
// the pane the handle records, and a hold is no reason to leave an agent that
// moved.
func withHoldCheck(ctx context.Context, check func(context.Context) error) context.Context {
	return context.WithValue(ctx, holdCheckKey{}, check)
}

// HasSendFence reports whether ctx carries a send fence.
func HasSendFence(ctx context.Context) bool {
	check, _ := ctx.Value(sendFenceKey{}).(func(context.Context) error)
	return check != nil
}

// CheckSendFence asks ctx's hold check and then its fence, if it has them; any
// error of either fails closed as ErrSendFenced.
func CheckSendFence(ctx context.Context) error {
	for _, key := range []any{holdCheckKey{}, sendFenceKey{}} {
		if check, _ := ctx.Value(key).(func(context.Context) error); check != nil {
			if err := check(ctx); err != nil {
				return fmt.Errorf("%w: %s", ErrSendFenced, err)
			}
		}
	}
	return nil
}
