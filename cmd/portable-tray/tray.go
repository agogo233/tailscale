// Copyright (c) Tailscale Inc & contributors
// SPDX-License-Identifier: BSD-3-Clause

//go:build windows

package main

import (
	"context"
	"log"
	"strings"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"tailscale.com/client/local"
	"tailscale.com/ipn"
)

func buildTrayMenu(m *uiModel, showWindow func()) *mygo.Menu {
	st := m.status.Peek()
	statusText := "状态：未知"
	loggedIn := false
	running := false
	if st != nil {
		statusText = "状态：" + stateLabel(st.BackendState)
		loggedIn = st.CurrentLoggedIn
		running = st.BackendState == ipn.Running.String() || st.BackendState == ipn.Starting.String()
	}

	items := []*mygo.MenuItem{
		{ID: "status", Label: statusText, Disabled: true},
		{ID: "open", Label: "打开管理窗口", Click: func(*mygo.MenuItem, *mygo.Window) {
			if showWindow != nil {
				showWindow()
			}
		}},
	}
	if running {
		items = append(items, &mygo.MenuItem{
			ID: "disconnect", Label: "断开连接", Disabled: !loggedIn,
			Click: func(*mygo.MenuItem, *mygo.Window) { m.trayConnect(false) },
		})
	} else {
		items = append(items, &mygo.MenuItem{
			ID: "connect", Label: "连接", Disabled: !loggedIn,
			Click: func(*mygo.MenuItem, *mygo.Window) { m.trayConnect(true) },
		})
	}

	if st != nil && len(st.Profiles) > 0 {
		profileItems := make([]*mygo.MenuItem, 0, len(st.Profiles))
		duplicates := duplicateProfileKeys(st.Profiles)
		for _, p := range st.Profiles {
			id := p.ID
			label := profileTitle(p)
			if duplicates[profileIdentityKey(p)] {
				label += " #" + shortProfileID(id)
			}
			if p.Current {
				label += " (当前)"
			}
			profileItems = append(profileItems, &mygo.MenuItem{
				ID: "profile:" + id, Label: label, Type: mygo.MenuItemRadio,
				Checked: p.Current, Disabled: p.Current,
				Click: func(*mygo.MenuItem, *mygo.Window) { m.traySwitchProfile(id) },
			})
		}
		items = append(items, &mygo.MenuItem{ID: "profiles", Label: "账号 / 身份", Submenu: profileItems})
	}

	if st != nil && st.Prefs != nil {
		displayExit := st.Prefs.ExitNodeID
		if displayExit == "" && (st.Prefs.ExitNodeIP != "" || st.Prefs.AutoExitNode != "") {
			displayExit = "__current__"
		}
		options, labels := buildExitOptions(st, displayExit)
		exitItems := make([]*mygo.MenuItem, 0, len(options))
		for _, value := range options {
			v := value
			id := "exit:" + v
			label := labels[v]
			checked := v == displayExit
			if checked {
				label += " (当前)"
			}
			exitItems = append(exitItems, &mygo.MenuItem{
				ID: id, Label: label, Type: mygo.MenuItemRadio,
				Checked: checked, Disabled: v == "__current__",
				Click: func(*mygo.MenuItem, *mygo.Window) {
					if v != "__current__" {
						m.traySetExitNode(v)
					}
				},
			})
		}
		items = append(items, &mygo.MenuItem{ID: "exit-nodes", Label: "出口节点", Submenu: exitItems})
	}

	if st != nil && len(st.TailscaleIPs) > 0 {
		items = append(items, &mygo.MenuItem{
			ID: "copy-ip", Label: "复制 Tailscale IP (" + st.TailscaleIPs[0] + ")",
			Click: func(*mygo.MenuItem, *mygo.Window) { m.copyTrayIP() },
		})
	}

	items = append(items,
		mygo.Separator(),
		&mygo.MenuItem{ID: "quit", Label: "退出", Click: func(*mygo.MenuItem, *mygo.Window) {
			mygo.App.Quit()
		}},
	)
	return mygo.NewMenu(items)
}

func (m *uiModel) runTrayWork(work func(context.Context) error, after func(*ui.Context), forceRefresh bool, afterRefresh func(*ui.Context)) {
	c := m.context()
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		err := work(ctx)
		cancel()
		if c == nil {
			if err != nil {
				log.Printf("tray action: %v", err)
			}
			return
		}
		c.Post(func() {
			if err != nil {
				m.showBanner(c, err.Error(), "error", false)
				m.refresh(c, true, false, nil)
				return
			}
			if after != nil {
				after(c)
			}
			m.refresh(c, true, forceRefresh, func(ok bool) {
				if ok && afterRefresh != nil {
					afterRefresh(c)
				}
			})
		})
	}()
}

func (m *uiModel) trayConnect(wantRunning bool) {
	m.runTrayWork(func(ctx context.Context) error {
		return m.ctrl.Connect(ctx, wantRunning)
	}, nil, false, nil)
}

func (m *uiModel) traySwitchProfile(id string) {
	m.runTrayWork(func(ctx context.Context) error {
		return m.ctrl.SwitchProfile(ctx, id)
	}, func(c *ui.Context) {
		m.pendingSwitchBack.Set("")
		m.showBanner(c, "已切换身份。", "ok", true)
	}, true, func(c *ui.Context) {
		m.autoConnectAfterSwitch(c)
	})
}

func (m *uiModel) traySetExitNode(id string) {
	req := prefsRequest{ExitNodeID: &id}
	m.runTrayWork(func(ctx context.Context) error {
		_, err := m.ctrl.SavePrefs(ctx, req)
		return err
	}, nil, true, nil)
}

func (m *uiModel) copyTrayIP() {
	st := m.status.Peek()
	if st == nil || len(st.TailscaleIPs) == 0 {
		return
	}
	ip := st.TailscaleIPs[0]
	mygo.Clipboard.WriteText(ip)
	if c := m.context(); c != nil {
		c.Post(func() {
			c.Toast("已复制 Tailscale IP：" + ip)
		})
	}
}

func watchAuthURLs(ctx context.Context, lc *local.Client, m *uiModel) {
	opened := make(map[string]bool)
	for ctx.Err() == nil {
		err := func() error {
			w, err := lc.WatchIPNBus(ctx, ipn.NotifyInitialState|ipn.NotifyInitialPrefs)
			if err != nil {
				return err
			}
			defer w.Close()
			for {
				n, err := w.Next()
				if err != nil {
					return err
				}
				if n.ErrMessage != nil {
					log.Printf("ipnbus: %s", *n.ErrMessage)
				}
				if n.State != nil {
					if *n.State == ipn.Running {
						clear(opened)
					}
					m.requestRefresh(false, false)
				}
				if n.Prefs != nil {
					m.requestRefresh(false, false)
				}
				if n.BrowseToURL != nil {
					u := strings.TrimSpace(*n.BrowseToURL)
					if isHTTPURL(u) && !opened[u] {
						opened[u] = true
						if err := mygo.Shell.OpenExternal(u); err != nil {
							log.Printf("open auth URL: %v", err)
						}
					}
					m.requestRefresh(false, false)
				}
			}
		}()
		if ctx.Err() != nil {
			return
		}
		if err != nil {
			log.Printf("ipnbus watcher: %v", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(3 * time.Second):
		}
	}
}
