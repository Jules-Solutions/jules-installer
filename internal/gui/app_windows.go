//go:build windows && production

package gui

import (
	"context"
	"errors"
	"io"

	"github.com/wailsapp/wails/v2"
	"github.com/wailsapp/wails/v2/pkg/logger"
	"github.com/wailsapp/wails/v2/pkg/options"
	"github.com/wailsapp/wails/v2/pkg/options/assetserver"
	"github.com/wailsapp/wails/v2/pkg/options/windows"
	"github.com/wailsapp/wails/v2/pkg/runtime"
)

// App is bound to the page as window.go.gui.App: View and Act are all the
// page can call.
type App struct {
	ctl *Controller
	ctx context.Context
}

// View returns the current page.
func (a *App) View() (ViewModel, error) { return a.ctl.View() }

// Act sends her click. An action that is not open yet is ignored.
func (a *App) Act(id, value string) error {
	err := a.ctl.Act(id, value)
	if errors.Is(err, ErrNotYet) {
		return nil
	}
	return err
}

// Run opens the window and blocks until it closes.
func Run(cfg RunConfig) error {
	if cfg.Log == nil {
		cfg.Log = io.Discard
	}
	dataDir, err := WebviewDataDir()
	if err != nil {
		return err
	}
	title, err := cfg.Catalog.For(cfg.State.Address).T("fenster.titel", nil)
	if err != nil {
		return err
	}
	app := &App{}
	app.ctl = NewController(cfg.Catalog, cfg.State, cfg.Driver, Options{
		Notify: func(vm ViewModel) {
			if app.ctx != nil {
				runtime.EventsEmit(app.ctx, "view", vm)
			}
		},
		Quit: func() {
			if app.ctx != nil {
				runtime.Quit(app.ctx)
			}
		},
		Log:    cfg.Log,
		Resume: cfg.Resume,
	})
	defer app.ctl.Finish()
	return wails.Run(&options.App{
		Title:              title,
		Width:              1000,
		Height:             700,
		MinWidth:           860,
		MinHeight:          600,
		BackgroundColour:   &options.RGBA{R: 0x12, G: 0x15, B: 0x13, A: 0xff},
		AssetServer:        &assetserver.Options{Assets: Frontend()},
		LogLevel:           logger.ERROR,
		LogLevelProduction: logger.ERROR,
		OnStartup: func(ctx context.Context) {
			app.ctx = ctx
			if cfg.Clipboard != nil {
				cfg.Clipboard.Bind(
					func() (string, error) { return runtime.ClipboardGetText(ctx) },
					func(s string) error { return runtime.ClipboardSetText(ctx, s) })
			}
			app.ctl.Start()
		},
		OnBeforeClose: func(ctx context.Context) bool { return app.ctl.BeforeClose() },
		SingleInstanceLock: &options.SingleInstanceLock{
			UniqueId: singleInstanceID,
			OnSecondInstanceLaunch: func(options.SecondInstanceData) {
				if app.ctx != nil {
					runtime.WindowUnminimise(app.ctx)
					runtime.Show(app.ctx)
				}
			},
		},
		Bind: []interface{}{app},
		Windows: &windows.Options{
			WebviewUserDataPath: dataDir,
			Theme:               windows.Dark,
		},
	})
}
