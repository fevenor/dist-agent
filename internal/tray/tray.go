package tray

import "context"

type Options struct {
	Startup *Startup
	LogDir  string
	Status  func() (label string, state string, paused bool)
	Pause   func(bool) error
	Quit    func()
}
type Clipboard struct {
	Read  func() (string, error)
	Write func(string) error
}

func availableContext(ctx context.Context) bool { return ctx.Err() == nil }
