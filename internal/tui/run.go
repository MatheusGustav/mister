package tui

import (
	"context"
	"os"

	tea "charm.land/bubbletea/v2"
)

// Run shows the interface until the user leaves. The permission questions
// come to it while it runs.
func Run(ctx context.Context, opts Options) (Result, error) {
	plain = os.Getenv("NO_COLOR") != ""
	m := newModel(ctx, opts)
	// At most 30 frames a second, however fast the text streams in.
	p := tea.NewProgram(m, tea.WithContext(ctx), tea.WithFPS(30))
	if opts.Gate != nil && opts.Bridge != nil {
		opts.Gate.SetAsker(opts.Bridge.Asker())
		defer opts.Gate.SetAsker(nil)
	}
	if opts.Runtime != nil && opts.Bridge != nil {
		opts.Runtime.SetQuestioner(opts.Bridge.Questioner())
		defer opts.Runtime.SetQuestioner(nil)
	}
	if opts.Bridge != nil {
		opts.Bridge.attach(p)
		defer opts.Bridge.detach()
	}
	_, err := p.Run()
	m.stopHost()
	if err == tea.ErrProgramKilled && ctx.Err() != nil {
		err = nil
	}
	return m.result, err
}
