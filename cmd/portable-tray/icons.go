// Copyright (c) Tailscale Inc & contributors
// SPDX-License-Identifier: BSD-3-Clause

//go:build windows

package main

import (
	"bytes"
	_ "embed"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"net/url"
	"strings"
	"sync"

	xdraw "golang.org/x/image/draw"
	"tailscale.com/ipn"
)

//go:embed tray.png
var trayBasePNG []byte

type trayIconState int

const (
	trayIconUnknown trayIconState = iota
	trayIconConnected
	trayIconConnecting
	trayIconError
)

var trayStateColors = map[trayIconState]color.NRGBA{
	trayIconUnknown:    {R: 0x6b, G: 0x72, B: 0x80, A: 0xff},
	trayIconConnected:  {R: 0x22, G: 0xc5, B: 0x5e, A: 0xff},
	trayIconConnecting: {R: 0xf5, G: 0x9e, B: 0x0b, A: 0xff},
	trayIconError:      {R: 0xef, G: 0x44, B: 0x44, A: 0xff},
}

var (
	trayIconsOnce sync.Once
	trayIconsData map[trayIconState][]byte
	trayIconsErr  error
)

func buildTrayIcons() (map[trayIconState][]byte, error) {
	trayIconsOnce.Do(func() {
		baseImg, _, err := image.Decode(bytes.NewReader(trayBasePNG))
		if err != nil {
			trayIconsErr = fmt.Errorf("decode tray icon: %w", err)
			return
		}
		base := image.NewNRGBA(image.Rect(0, 0, 32, 32))
		xdraw.CatmullRom.Scale(base, base.Bounds(), baseImg, baseImg.Bounds(), xdraw.Src, nil)

		out := make(map[trayIconState][]byte, len(trayStateColors))
		for state, badgeColor := range trayStateColors {
			img := image.NewNRGBA(base.Bounds())
			copy(img.Pix, base.Pix)
			drawStatusBadge(img, 24, 24, 7, badgeColor)
			var buf bytes.Buffer
			if err := png.Encode(&buf, img); err != nil {
				trayIconsErr = fmt.Errorf("encode tray icon: %w", err)
				return
			}
			out[state] = append([]byte(nil), buf.Bytes()...)
		}
		trayIconsData = out
	})
	return trayIconsData, trayIconsErr
}

func drawStatusBadge(img *image.NRGBA, cx, cy, r int, fill color.NRGBA) {
	white := color.NRGBA{R: 255, G: 255, B: 255, A: 255}
	inner := r - 2
	for y := cy - r; y <= cy+r; y++ {
		for x := cx - r; x <= cx+r; x++ {
			if x < img.Rect.Min.X || x >= img.Rect.Max.X || y < img.Rect.Min.Y || y >= img.Rect.Max.Y {
				continue
			}
			dx, dy := x-cx, y-cy
			d2 := dx*dx + dy*dy
			switch {
			case d2 <= inner*inner:
				img.SetNRGBA(x, y, fill)
			case d2 <= r*r:
				img.SetNRGBA(x, y, white)
			}
		}
	}
}

func stateLabel(s string) string {
	labels := map[string]string{
		ipn.NoState.String():          "未初始化",
		ipn.NeedsLogin.String():       "需要登录",
		ipn.NeedsMachineAuth.String(): "等待设备审批",
		ipn.InUseOtherUser.String():   "被其他用户使用",
		ipn.Stopped.String():          "已停止",
		ipn.Starting.String():         "正在连接",
		ipn.Running.String():          "已连接",
	}
	if label, ok := labels[s]; ok {
		return label + " (" + s + ")"
	}
	if s == "" {
		return "未知"
	}
	return s
}

func isHTTPURL(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil {
		return false
	}
	return (u.Scheme == "http" || u.Scheme == "https") && u.Host != ""
}

func trayStateFor(st *statusResponse) (trayIconState, string) {
	if st == nil {
		return trayIconUnknown, "Tailscale 便携版 · 正在读取状态"
	}
	state := trayIconUnknown
	switch st.BackendState {
	case ipn.Running.String():
		state = trayIconConnected
	case ipn.Starting.String(), ipn.NeedsLogin.String(), ipn.NeedsMachineAuth.String():
		// Waiting for machine approval is an in-between state, not an
		// error: show it amber like the other "connecting" states.
		state = trayIconConnecting
	case ipn.Stopped.String(), ipn.NoState.String():
		state = trayIconError
	}
	label := stateLabel(st.BackendState)
	tip := "Tailscale 便携版 · " + label
	if st.HostName != "" {
		tip += " · " + st.HostName
	}
	if st.AuthURL != "" {
		state = trayIconConnecting
		tip = "Tailscale 便携版 · 需要登录授权"
		if st.HostName != "" {
			tip += " · " + st.HostName
		}
	}
	if state == trayIconConnected && st.Prefs != nil {
		wantExit := st.Prefs.ExitNodeID
		autoExit := wantExit == "" && (st.Prefs.ExitNodeIP != "" || st.Prefs.AutoExitNode != "")
		for _, n := range st.ExitNodes {
			if wantExit != "" && n.ID == wantExit {
				if !n.Online {
					state = trayIconConnecting
					tip = "Tailscale 便携版 · 出口节点离线"
					if n.Name != "" {
						tip += " (" + n.Name + ")"
					}
				} else if n.Name != "" {
					tip += " · 出口节点: " + n.Name
				}
				break
			}
			if autoExit && n.Current {
				if !n.Online {
					state = trayIconConnecting
					tip = "Tailscale 便携版 · 出口节点离线"
				}
				break
			}
		}
		if state == trayIconConnected && len(st.TailscaleIPs) > 0 {
			tip += " · " + strings.Join(st.TailscaleIPs, ", ")
		}
	}
	return state, tip
}
