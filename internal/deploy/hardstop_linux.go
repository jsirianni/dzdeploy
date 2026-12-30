//go:build linux

package deploy

import (
	"context"
	"errors"
)

func (g *NativeGame) HardStop(context.Context, State) error {
	return errors.New("native host hard stops require Windows")
}

func (g *NativeGame) Stop(ctx context.Context, s State) error {
	if g.Alive(s) {
		return errors.New("native host shutdown requires Windows")
	}
	return g.waitCapture(ctx)
}
