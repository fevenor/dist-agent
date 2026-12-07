//go:build headless

package tray

import (
	"context"
	"errors"
)

func Available() bool { return false }
func Run(ctx context.Context, o Options, ready func(Clipboard)) error {
	return errors.New("headless 构建不提供桌面托盘；请使用桌面构建")
}
