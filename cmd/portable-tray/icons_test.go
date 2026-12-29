// Copyright (c) Tailscale Inc & contributors
// SPDX-License-Identifier: BSD-3-Clause

//go:build windows

package main

import (
	"bytes"
	"image/png"
	"slices"
	"strings"
	"testing"

	"tailscale.com/ipn"
)

func TestBuildTrayIcons(t *testing.T) {
	icons, err := buildTrayIcons()
	if err != nil {
		t.Fatalf("buildTrayIcons: %v", err)
	}
	if len(icons) != len(trayStateColors) {
		t.Fatalf("got %d icons, want %d", len(icons), len(trayStateColors))
	}
	seen := map[string]trayIconState{}
	for state, wantColor := range trayStateColors {
		data := icons[state]
		if len(data) == 0 {
			t.Fatalf("missing icon for state %v", state)
		}
		if prev, dup := seen[string(data)]; dup {
			t.Errorf("state %v icon identical to %v", state, prev)
		}
		seen[string(data)] = state
		img, err := png.Decode(bytes.NewReader(data))
		if err != nil {
			t.Fatalf("decode icon %v: %v", state, err)
		}
		if b := img.Bounds(); b.Dx() != 32 || b.Dy() != 32 {
			t.Errorf("icon %v bounds = %v", state, b)
		}
		c := img.At(24, 24)
		r, g, b, a := c.RGBA()
		if r>>8 != uint32(wantColor.R) || g>>8 != uint32(wantColor.G) || b>>8 != uint32(wantColor.B) || a>>8 != uint32(wantColor.A) {
			t.Errorf("icon %v badge center = rgba(%d,%d,%d,%d), want %+v", state, r>>8, g>>8, b>>8, a>>8, wantColor)
		}
	}
}

func TestTrayStateFor(t *testing.T) {
	if state, tip := trayStateFor(nil); state != trayIconUnknown || !strings.Contains(tip, "正在读取状态") {
		t.Errorf("nil status => %v %q", state, tip)
	}

	st := testStatus()
	st.BackendState = ipn.Stopped.String()
	if state, tip := trayStateFor(st); state != trayIconError || !strings.Contains(tip, "已停止") {
		t.Errorf("stopped => %v %q", state, tip)
	}

	st = testStatus()
	st.BackendState = ipn.Starting.String()
	if state, tip := trayStateFor(st); state != trayIconConnecting || !strings.Contains(tip, "正在连接") {
		t.Errorf("starting => %v %q", state, tip)
	}

	st = testStatus()
	st.BackendState = ipn.NeedsMachineAuth.String()
	if state, tip := trayStateFor(st); state != trayIconConnecting || !strings.Contains(tip, "等待设备审批") {
		t.Errorf("machine auth pending => %v %q, want connecting (amber)", state, tip)
	}

	st = testStatus()
	st.BackendState = ipn.Running.String()
	st.Prefs.ExitNodeID = "exit-1"
	st.ExitNodes = []exitNodeInfo{{ID: "exit-1", Name: "Exit One", Online: true, Current: true}}
	if state, tip := trayStateFor(st); state != trayIconConnected || !strings.Contains(tip, "Exit One") {
		t.Errorf("running with exit => %v %q", state, tip)
	}
	if state, tip := trayStateFor(st); state != trayIconConnected || !strings.Contains(tip, "100.64.0.1") {
		t.Errorf("running tooltip missing IP: %q", tip)
	}

	st.Prefs.ExitNodeID = "exit-offline"
	st.ExitNodes = []exitNodeInfo{{ID: "exit-offline", Name: "Offline Exit", Online: false, Current: true}}
	if state, tip := trayStateFor(st); state != trayIconConnecting || !strings.Contains(tip, "出口节点离线") {
		t.Errorf("offline exit => %v %q", state, tip)
	}

	st = testStatus()
	st.BackendState = ipn.Running.String()
	st.AuthURL = "https://login.example/auth"
	if state, tip := trayStateFor(st); state != trayIconConnecting || !strings.Contains(tip, "需要登录授权") {
		t.Errorf("auth URL => %v %q", state, tip)
	}

	st = testStatus()
	st.BackendState = "SomethingNew"
	if state, _ := trayStateFor(st); state != trayIconUnknown {
		t.Errorf("unknown backend state => %v", state)
	}
}

func TestBuildExitOptions(t *testing.T) {
	st := testStatus()
	st.Prefs = &prefsInfo{
		ExitNodeIP:   "100.64.0.2",
		AutoExitNode: "any",
	}
	st.ExitNodes = []exitNodeInfo{
		{ID: "node-1", Name: "Same Name", Online: true},
		{ID: "node-2", Name: "Same Name", Online: false},
		{ID: "node-3", Name: "Other", Online: true},
	}
	st.SuggestedExitID = "node-3"
	st.SuggestedExitName = "Suggested Other"

	options, labels := buildExitOptions(st, "__current__")
	if !slices.Contains(options, "") || !slices.Contains(options, "__current__") || !slices.Contains(options, "node-1") || !slices.Contains(options, "node-2") {
		t.Fatalf("options = %v", options)
	}
	if !strings.Contains(labels["__current__"], "当前出口节点") || !strings.Contains(labels["__current__"], "自动: any") {
		t.Errorf("policy label = %q", labels["__current__"])
	}
	if !strings.HasPrefix(labels["node-3"], "推荐: ") {
		t.Errorf("suggested label = %q", labels["node-3"])
	}
	seen := map[string]string{}
	for _, v := range options {
		label := labels[v]
		if label == "" {
			t.Errorf("missing label for %q", v)
		}
		if prev, dup := seen[label]; dup {
			t.Errorf("duplicate display label %q for %q and %q", label, prev, v)
		}
		seen[label] = v
	}
	if !strings.Contains(labels["node-2"], "离线") {
		t.Errorf("offline node label = %q", labels["node-2"])
	}
}
