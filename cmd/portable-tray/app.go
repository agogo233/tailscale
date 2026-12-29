// Copyright (c) Tailscale Inc & contributors
// SPDX-License-Identifier: BSD-3-Clause

//go:build windows

package main

import (
	"context"
	"log"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"tailscale.com/client/local"
)

func runGUI(model *uiModel, lc *local.Client, ctx context.Context, cancel context.CancelFunc) error {
	var (
		mainWin       *mygo.Window
		tray          *mygo.Tray
		icons         map[trayIconState][]byte
		lastIconState = trayIconUnknown
		lastTip       string
	)

	updateTray := func(st *statusResponse) {
		if tray == nil {
			return
		}
		state, tip := trayStateFor(st)
		if state != lastIconState {
			icon := icons[state]
			if len(icon) == 0 {
				icon = trayBasePNG
			}
			if err := tray.SetIcon(icon, false); err != nil {
				log.Printf("tray SetIcon: %v", err)
			} else {
				lastIconState = state
			}
		}
		if tip != lastTip {
			tray.SetToolTip(tip)
			lastTip = tip
		}
	}

	createWindow := func() {
		if mainWin != nil && !mainWin.IsDestroyed() {
			return
		}
		win := mygo.NewWindow(mygo.WindowOptions{
			Title:     "Tailscale 便携版管理",
			Width:     900,
			Height:    720,
			MinWidth:  640,
			MinHeight: 480,
			StateKey:  "main",
			Content:   ui.View(model.view),
		})
		win.OnClose(func(e *mygo.CloseEvent) {
			if e.Quitting {
				return
			}
			if tray == nil {
				return
			}
			e.PreventDefault()
			win.Hide()
		})
		mainWin = win
	}

	showWindow := func() {
		createWindow()
		if mainWin != nil && !mainWin.IsDestroyed() {
			mainWin.Show()
			mainWin.Restore()
			mainWin.Focus()
		}
	}

	model.setOnStatusChanged(updateTray)

	mygo.App.OnSecondInstance(func(args []string, workingDir string) {
		log.Printf("second instance launched: args=%v workingDir=%s", args, workingDir)
		showWindow()
	})

	mygo.App.OnBeforeQuit(func(e *mygo.QuitEvent) {
		shuttingDown.Store(true)
		if cancel != nil {
			cancel()
		}
		cleanup()
	})

	mygo.App.OnWillQuit(func(e *mygo.QuitEvent) {
		if tray != nil {
			tray.Destroy()
			tray = nil
		}
	})

	mygo.App.WhenReady(func() {
		var err error
		icons, err = buildTrayIcons()
		if err != nil {
			log.Printf("tray icons: %v", err)
		}
		initialIcon := icons[trayIconUnknown]
		if len(initialIcon) == 0 {
			initialIcon = trayBasePNG
		}
		t, err := mygo.NewTray(mygo.TrayOptions{
			ID:      "main",
			Icon:    initialIcon,
			ToolTip: "Tailscale 便携版 · 正在读取状态",
			Menu:    buildTrayMenu(model, showWindow),
		})
		if err != nil {
			log.Printf("tray unavailable: %v", err)
		} else {
			tray = t
			mygo.App.OnWindowAllClosed(func() {})
			var lastClick time.Time
			tray.OnClick(func() {
				now := time.Now()
				if isDoubleClick(lastClick, now) {
					lastClick = time.Time{}
					showWindow()
				} else {
					lastClick = now
				}
			})
			tray.OnMenuWillOpen(func() {
				if tray != nil {
					tray.SetMenu(buildTrayMenu(model, showWindow))
				}
			})
			if st := model.status.Peek(); st != nil {
				updateTray(st)
			}
		}

		createWindow()

		go watchAuthURLs(ctx, lc, model)
		go func() {
			ticker := time.NewTicker(10 * time.Second)
			defer ticker.Stop()
			for {
				select {
				case <-ctx.Done():
					return
				case <-ticker.C:
					// While the window is visible, the 2s polling in the
					// UI already refreshes state (full refresh every 10s).
					// This ticker keeps the tray updated only while the
					// window is hidden.
					if model.windowVisible.Load() {
						continue
					}
					model.requestRefresh(true, false)
				}
			}
		}()
		go func() {
			if daemonCmd == nil {
				return
			}
			err := daemonCmd.Wait()
			if err != nil {
				log.Printf("tailscaled exited: %v", err)
			}
			if shuttingDown.Load() {
				return
			}
			log.Printf("daemon monitor: daemon died unexpectedly, shutting down")
			shuttingDown.Store(true)
			if cancel != nil {
				cancel()
			}
			cleanup()
			mygo.App.Exit(1)
		}()
	})

	err := mygo.App.Run()
	shuttingDown.Store(true)
	if cancel != nil {
		cancel()
	}
	cleanup()
	return err
}

// doubleClickWindow is the maximum gap between two tray left-clicks that
// still counts as a double click. Windows delivers a double click as two
// separate wmLButtonUp messages (mygo has no dedicated double-click
// event), so we compare click timestamps on the main thread where OnClick
// is delivered. The fixed window matches the default Windows double-click
// interval; users with a much slower OS setting may need to click faster.
const doubleClickWindow = 500 * time.Millisecond

func isDoubleClick(last, now time.Time) bool {
	if last.IsZero() {
		return false
	}
	d := now.Sub(last)
	return d >= 0 && d <= doubleClickWindow
}
