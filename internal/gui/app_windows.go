//go:build windows && production

package gui

import (
	"context"
	"io"

	"github.com/wailsapp/wails/v2/pkg/logger"
	"github.com/wailsapp/wails/v2/pkg/options"
	"github.com/wailsapp/wails/v2/pkg/options/assetserver"
	"github.com/wailsapp/wails/v2/pkg/options/windows"
	"github.com/wailsapp/wails/v2/pkg/runtime"

	_ "github.com/Jules-Solutions/jules-installer/internal/dllpath" // the start code's DLLs; DLLSearchPaths below comes after it
)

// Run opens the guided installer's window and blocks until it closes.
func Run(cfg RunConfig) error {
	if cfg.Log == nil {
		cfg.Log = io.Discard
	}
	h, ctl, err := installerHost(cfg)
	if err != nil {
		return err
	}
	defer ctl.Finish()
	return h.Run()
}

// Run opens the window and blocks until it closes.
func (h *Host) Run() error {
	dataDir := h.DataDir
	if dataDir == "" {
		d, err := WebviewDataDir()
		if err != nil {
			return err
		}
		dataDir = d
	}
	w, ht, minW, minH := h.size()
	var ctx context.Context
	return runWails(h.Text, &options.App{
		Title:              h.Title,
		Width:              w,
		Height:             ht,
		MinWidth:           minW,
		MinHeight:          minH,
		BackgroundColour:   &options.RGBA{R: 0x12, G: 0x15, B: 0x13, A: 0xff},
		AssetServer:        &assetserver.Options{Assets: Frontend()},
		LogLevel:           logger.ERROR,
		LogLevelProduction: logger.ERROR,
		OnStartup: func(c context.Context) {
			ctx = c
			if h.Clipboard != nil {
				h.Clipboard.Bind(
					func() (string, error) { return runtime.ClipboardGetText(c) },
					func(s string) error { return runtime.ClipboardSetText(c, s) })
			}
			h.up(func(vm ViewModel) { runtime.EventsEmit(c, "view", vm) }, func() { runtime.Quit(c) })
			if h.Start != nil {
				h.Start()
			}
		},
		OnBeforeClose: func(context.Context) bool {
			if h.BeforeClose == nil {
				return false
			}
			return h.BeforeClose()
		},
		OnShutdown: func(context.Context) { h.up(nil, nil) },
		SingleInstanceLock: &options.SingleInstanceLock{
			UniqueId: h.InstanceID,
			OnSecondInstanceLaunch: func(options.SecondInstanceData) {
				if ctx != nil {
					runtime.WindowUnminimise(ctx)
					runtime.Show(ctx)
				}
			},
		},
		Bind: []interface{}{&App{h: h}},
		Windows: &windows.Options{
			WebviewUserDataPath: dataDir,
			Theme:               windows.Dark,
			// System32 alone, never the program's own folder (internal/dllpath). WebView2's own library is loaded by its
			// full path, which this leaves alone.
			DLLSearchPaths: windows.DLLSearchSystem32,
		},
	})
}
