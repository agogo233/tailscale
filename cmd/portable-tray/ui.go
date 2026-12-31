// Copyright (c) Tailscale Inc & contributors
// SPDX-License-Identifier: BSD-3-Clause

//go:build windows

package main

import (
	"context"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"tailscale.com/ipn"
)

var (
	cardStyle = s.Of(
		s.Width(s.Fill), s.Padding(14), s.Gap(10), s.Radius(10),
		s.Background(s.Palette.Surface), s.BorderWidth(1), s.BorderColor(s.Palette.Border),
	)
	sectionTitleStyle = s.Of(s.FontSize(16), s.FontWeight(s.Bold))
	mutedStyle        = s.TextColor(s.Palette.TextMuted)
	hintStyle         = s.Of(s.TextColor(s.Palette.TextMuted), s.FontSize(12))
	fieldLabelStyle   = s.Of(s.FontSize(12), s.TextColor(s.Palette.TextMuted))
	authBoxStyle      = s.Of(
		s.Width(s.Fill), s.Padding(10), s.Gap(8), s.Radius(8),
		s.BorderWidth(1), s.BorderStyle(s.Dashed), s.BorderColor(s.Palette.Accent),
	)
	profileRowStyle = s.Of(
		s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(10), s.Width(s.Fill),
		s.Padding(8), s.Radius(8), s.BorderWidth(1), s.BorderColor(s.Palette.Border),
	)
	profileCurrentStyle = s.Of(profileRowStyle, s.BorderColor(s.Palette.Accent))
	badgeStyle          = s.Of(
		s.PaddingX(7), s.PaddingY(1), s.Radius(99), s.BorderWidth(1),
		s.BorderColor(s.Palette.Accent), s.TextColor(s.Palette.Accent), s.FontSize(11),
	)
	duplicateBadgeStyle = s.Of(
		s.PaddingX(7), s.PaddingY(1), s.Radius(99), s.BorderWidth(1),
		s.BorderColor(s.Palette.Warning), s.TextColor(s.Palette.Warning), s.FontSize(11),
	)
	offlineBadgeStyle = s.Of(
		s.PaddingX(7), s.PaddingY(1), s.Radius(99), s.BorderWidth(1),
		s.BorderColor(s.Palette.Border), s.TextColor(s.Palette.TextMuted), s.FontSize(11),
	)
)

type bannerMsg struct {
	Text string
	Kind string
}

type settingsMsg struct {
	Text string
	Kind string
}

type draftState struct {
	AcceptRoutes           bool
	AcceptDNS              bool
	ExitSelection          string
	ExitNodeAllowLANAccess bool
	AdvertiseExitNode      bool
	AdvertiseRoutes        string
	RunSSH                 bool
	ShieldsUp              bool
	Hostname               string
}

type uiModel struct {
	ctrl       appController
	avatars    *avatarCache
	avatarSigs map[string]*ui.Signal[ui.ImageSource]

	status            *ui.Signal[*statusResponse]
	busy              *ui.Signal[bool]
	banner            *ui.Signal[bannerMsg]
	settingsMsg       *ui.Signal[settingsMsg]
	pendingSwitchBack *ui.Signal[string]
	deleteTarget      *ui.Signal[string]
	profiles          *ui.Signal[[]profileInfo]
	peers             *ui.Signal[[]peerInfo]
	exitOptions       *ui.Signal[[]string]
	exitLabels        *ui.Signal[map[string]string]
	exitSelected      *ui.Signal[string]
	diagOpen          *ui.Signal[bool]
	acceptRoutes      *ui.Signal[bool]
	acceptDNS         *ui.Signal[bool]
	exitAllowLAN      *ui.Signal[bool]
	advertiseExit     *ui.Signal[bool]
	advertiseRoutes   *ui.Signal[string]
	runSSH            *ui.Signal[bool]
	shieldsUp         *ui.Signal[bool]
	hostname          *ui.Signal[string]
	controlURL        *ui.Signal[string]
	authKey           *ui.Signal[string]

	applied               draftState
	loadedExitSelection   string
	exitOptionsKey        string
	controlURLInitialized bool

	bannerCancel func()

	refreshSeq int
	refreshing int
	pollCount  int

	mu     sync.Mutex
	uiCtx  *ui.Context
	onStat func(*statusResponse)

	// windowVisible tracks whether the main window is on screen. It is
	// updated from the reactive effect in installPolling, which re-runs
	// on window hide/show. Zero value (false, "not known visible") makes
	// the background ticker refresh: refresh keeps the tray icon honest
	// while the window is hidden.
	windowVisible atomic.Bool
}

func newUIModel(ctrl appController, avatars *avatarCache) *uiModel {
	return &uiModel{
		ctrl:              ctrl,
		avatars:           avatars,
		avatarSigs:        make(map[string]*ui.Signal[ui.ImageSource]),
		status:            ui.NewSignalFunc[*statusResponse](nil, func(a, b *statusResponse) bool { return reflect.DeepEqual(a, b) }),
		busy:              ui.NewSignal(false),
		banner:            ui.NewSignal(bannerMsg{}),
		settingsMsg:       ui.NewSignal(settingsMsg{}),
		pendingSwitchBack: ui.NewSignal(""),
		deleteTarget:      ui.NewSignal(""),
		profiles:          ui.NewSignalFunc([]profileInfo(nil), func(a, b []profileInfo) bool { return slices.Equal(a, b) }),
		peers:             ui.NewSignalFunc([]peerInfo(nil), func(a, b []peerInfo) bool { return reflect.DeepEqual(a, b) }),
		exitOptions:       ui.NewSignalFunc([]string(nil), slices.Equal),
		exitLabels:        ui.NewSignalFunc(map[string]string(nil), func(a, b map[string]string) bool { return maps.Equal(a, b) }),
		exitSelected:      ui.NewSignal(""),
		diagOpen:          ui.NewSignal(false),
		acceptRoutes:      ui.NewSignal(false),
		acceptDNS:         ui.NewSignal(false),
		exitAllowLAN:      ui.NewSignal(false),
		advertiseExit:     ui.NewSignal(false),
		advertiseRoutes:   ui.NewSignal(""),
		runSSH:            ui.NewSignal(false),
		shieldsUp:         ui.NewSignal(false),
		hostname:          ui.NewSignal(""),
		controlURL:        ui.NewSignal(""),
		authKey:           ui.NewSignal(""),
	}
}

func (m *uiModel) setContext(c *ui.Context) {
	m.mu.Lock()
	m.uiCtx = c
	m.mu.Unlock()
}

func (m *uiModel) context() *ui.Context {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.uiCtx
}

func (m *uiModel) setOnStatusChanged(fn func(*statusResponse)) {
	m.mu.Lock()
	m.onStat = fn
	m.mu.Unlock()
}

func (m *uiModel) notifyStatus(st *statusResponse) {
	m.mu.Lock()
	fn := m.onStat
	m.mu.Unlock()
	if fn != nil {
		fn(st)
	}
}

func (m *uiModel) draftPeek() draftState {
	return draftState{
		AcceptRoutes:           m.acceptRoutes.Peek(),
		AcceptDNS:              m.acceptDNS.Peek(),
		ExitSelection:          m.exitSelected.Peek(),
		ExitNodeAllowLANAccess: m.exitAllowLAN.Peek(),
		AdvertiseExitNode:      m.advertiseExit.Peek(),
		AdvertiseRoutes:        m.advertiseRoutes.Peek(),
		RunSSH:                 m.runSSH.Peek(),
		ShieldsUp:              m.shieldsUp.Peek(),
		Hostname:               m.hostname.Peek(),
	}
}

func (m *uiModel) isDirty() bool {
	return m.draftPeek() != m.applied
}

func (m *uiModel) showBanner(c *ui.Context, text, kind string, autoHide bool) {
	if m.bannerCancel != nil {
		m.bannerCancel()
		m.bannerCancel = nil
	}
	if text == "" {
		m.banner.Set(bannerMsg{})
		return
	}
	m.banner.Set(bannerMsg{Text: text, Kind: kind})
	if autoHide && c != nil {
		m.bannerCancel = c.After(4*time.Second, func() {
			m.banner.Set(bannerMsg{})
			m.bannerCancel = nil
		})
	}
}

func (m *uiModel) initControlURL(st *statusResponse) {
	if m.controlURLInitialized {
		return
	}
	if m.controlURL.Peek() == "" {
		value := ""
		for _, p := range st.Profiles {
			if p.Current && p.ControlURL != "" {
				value = p.ControlURL
				break
			}
		}
		if value == "" {
			value = st.ControlURL
		}
		if value == "" {
			value = ipn.DefaultControlURL
		}
		m.controlURL.Set(value)
	}
	m.controlURLInitialized = true
}

func (m *uiModel) applyStatus(st *statusResponse, forceSettings bool) {
	old := m.status.Peek()
	profileChanged := old == nil || old.CurrentProfileID != st.CurrentProfileID
	m.status.Set(st)
	m.profiles.Set(st.Profiles)
	m.peers.Set(st.Peers)
	if m.pendingSwitchBack.Peek() != "" && st.CurrentLoggedIn {
		m.pendingSwitchBack.Set("")
	}
	m.initControlURL(st)
	m.notifyStatus(st)

	canEdit := st.CurrentLoggedIn
	force := forceSettings || profileChanged || !canEdit
	if !force && canEdit && m.isDirty() {
		return
	}
	m.applyPrefsToDrafts(st, force)
}

func (m *uiModel) applyPrefsToDrafts(st *statusResponse, force bool) {
	prefs := st.Prefs
	if prefs == nil {
		prefs = &prefsInfo{}
	}
	m.acceptRoutes.Set(prefs.AcceptRoutes)
	m.acceptDNS.Set(prefs.AcceptDNS)
	m.exitAllowLAN.Set(prefs.ExitNodeAllowLANAccess)
	m.advertiseExit.Set(prefs.AdvertiseExitNode)
	m.advertiseRoutes.Set(strings.Join(prefs.AdvertiseRoutes, ", "))
	m.runSSH.Set(prefs.RunSSH)
	m.shieldsUp.Set(prefs.ShieldsUp)
	m.hostname.Set(prefs.Hostname)

	displayExit := prefs.ExitNodeID
	if displayExit == "" && (prefs.ExitNodeIP != "" || prefs.AutoExitNode != "") {
		displayExit = "__current__"
	}
	nextKey := exitOptionsKeyFor(st, displayExit)
	if force || nextKey != m.exitOptionsKey {
		options, labels := buildExitOptions(st, displayExit)
		m.exitOptions.Set(options)
		m.exitLabels.Set(labels)
		m.exitOptionsKey = nextKey
		m.loadedExitSelection = displayExit
		if slices.Contains(options, displayExit) {
			m.exitSelected.Set(displayExit)
		} else {
			m.exitSelected.Set("")
		}
	}
	m.applied = m.draftPeek()
}

func exitOptionsKeyFor(st *statusResponse, displayExit string) string {
	var b strings.Builder
	prefs := st.Prefs
	if prefs == nil {
		prefs = &prefsInfo{}
	}
	fmt.Fprintf(&b, "%s|%s|%s|%s|%s|", st.SuggestedExitID, st.SuggestedExitName, displayExit, prefs.ExitNodeIP, prefs.AutoExitNode)
	for _, n := range st.ExitNodes {
		fmt.Fprintf(&b, "%s,%s,%s,%t,%t;", n.ID, n.Name, n.DNSName, n.Online, n.Current)
	}
	return b.String()
}

func buildExitOptions(st *statusResponse, displayExit string) ([]string, map[string]string) {
	prefs := st.Prefs
	if prefs == nil {
		prefs = &prefsInfo{}
	}
	options := []string{""}
	labels := map[string]string{"": "不使用出口节点"}
	seen := map[string]bool{"": true}

	add := func(id, label string) {
		if id == "" || seen[id] {
			return
		}
		seen[id] = true
		options = append(options, id)
		labels[id] = label
	}

	if displayExit == "__current__" {
		label := "当前出口节点"
		if prefs.ExitNodeIP != "" {
			label += " (" + prefs.ExitNodeIP + ")"
		}
		if prefs.AutoExitNode != "" {
			label += " (自动: " + prefs.AutoExitNode + ")"
		}
		add("__current__", label)
	}

	currentExitID := prefs.ExitNodeID
	if st.SuggestedExitID != "" && !seen[st.SuggestedExitID] {
		name := st.SuggestedExitName
		if name == "" {
			name = st.SuggestedExitID
		}
		label := "推荐: " + name
		if st.SuggestedExitID == currentExitID {
			label += " (当前)"
		}
		add(st.SuggestedExitID, label)
	}
	for _, node := range st.ExitNodes {
		if seen[node.ID] {
			continue
		}
		name := node.Name
		if name == "" {
			name = node.ID
		}
		label := name
		if !node.Online {
			label += " (离线)"
		}
		if node.ID == currentExitID {
			label += " (当前)"
		}
		add(node.ID, label)
	}
	if currentExitID != "" && !seen[currentExitID] {
		add(currentExitID, "当前节点: "+currentExitID)
	}

	counts := make(map[string]int, len(labels))
	for _, v := range options {
		counts[labels[v]]++
	}
	for _, v := range options {
		if counts[labels[v]] <= 1 || v == "" || v == "__current__" {
			continue
		}
		suffix := v
		if len(suffix) > 8 {
			suffix = suffix[:8]
		}
		labels[v] = labels[v] + " [" + suffix + "]"
	}
	return options, labels
}

func mergeStatus(prev, st *statusResponse, peers bool) *statusResponse {
	if peers || prev == nil || st == nil {
		return st
	}
	merged := *st
	merged.ExitNodes = prev.ExitNodes
	merged.SuggestedExitID = prev.SuggestedExitID
	merged.SuggestedExitName = prev.SuggestedExitName
	merged.Peers = prev.Peers
	return &merged
}

func (m *uiModel) refresh(c *ui.Context, peers, force bool, done func(bool)) {
	m.refreshSeq++
	seq := m.refreshSeq
	m.refreshing++
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		st, err := m.ctrl.Status(ctx, peers)
		cancel()
		c.Post(func() {
			m.refreshing--
			if seq != m.refreshSeq {
				if done != nil {
					done(true)
				}
				return
			}
			if err != nil {
				m.showBanner(c, err.Error(), "error", false)
				if done != nil {
					done(false)
				}
				return
			}
			st = mergeStatus(m.status.Peek(), st, peers)
			m.applyStatus(st, force)
			if done != nil {
				done(true)
			}
		})
	}()
}

func (m *uiModel) requestRefresh(peers, force bool) {
	c := m.context()
	if c == nil {
		return
	}
	c.Post(func() {
		if m.busy.Peek() || m.refreshing > 0 {
			return
		}
		m.refresh(c, peers, force, nil)
	})
}

func (m *uiModel) runAsync(c *ui.Context, work func(context.Context) error, done func(error)) {
	if m.busy.Peek() {
		return
	}
	m.busy.Set(true)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		err := work(ctx)
		cancel()
		c.Post(func() {
			done(err)
			m.busy.Set(false)
		})
	}()
}

func (m *uiModel) connect(c *ui.Context, wantRunning bool) {
	if m.busy.Peek() {
		return
	}
	m.runAsync(c, func(ctx context.Context) error {
		return m.ctrl.Connect(ctx, wantRunning)
	}, func(err error) {
		if err != nil {
			m.showBanner(c, err.Error(), "error", false)
			m.refresh(c, true, false, nil)
			return
		}
		m.refresh(c, false, false, nil)
	})
}

func (m *uiModel) switchProfile(c *ui.Context, id string) {
	if m.busy.Peek() {
		return
	}
	m.runAsync(c, func(ctx context.Context) error {
		return m.ctrl.SwitchProfile(ctx, id)
	}, func(err error) {
		if err != nil {
			m.showBanner(c, err.Error(), "error", false)
			m.refresh(c, true, false, nil)
			return
		}
		m.pendingSwitchBack.Set("")
		m.refresh(c, true, true, func(ok bool) {
			if ok {
				m.showBanner(c, "已切换身份。", "ok", true)
				m.autoConnectAfterSwitch(c)
			}
		})
	})
}

// autoConnectAfterSwitch connects the current profile if it is logged in but
// the engine is stopped. ipnlocal only auto-starts the engine when the
// profile's stored prefs say it should be running; profiles that were marked
// stopped (for example on a previous exit) need an explicit connect to resume.
func (m *uiModel) autoConnectAfterSwitch(c *ui.Context) {
	st := m.status.Peek()
	if st == nil || st.BackendState != ipn.Stopped.String() || !st.CurrentLoggedIn {
		return
	}
	m.connect(c, true)
}

func (m *uiModel) login(c *ui.Context) {
	if m.busy.Peek() {
		return
	}
	prevID := ""
	if st := m.status.Peek(); st != nil {
		prevID = st.CurrentProfileID
	}
	controlURL := strings.TrimSpace(m.controlURL.Peek())
	authKey := strings.TrimSpace(m.authKey.Peek())
	m.runAsync(c, func(ctx context.Context) error {
		return m.ctrl.Login(ctx, controlURL, authKey)
	}, func(err error) {
		if err != nil {
			if prevID != "" {
				m.pendingSwitchBack.Set(prevID)
			}
			m.showBanner(c, err.Error(), "error", false)
			m.refresh(c, true, false, nil)
			return
		}
		m.authKey.Set("")
		m.pendingSwitchBack.Set(prevID)
		msg := "已发起登录，请在浏览器完成授权（或等待上方出现登录链接）。若链接未出现，该控制器可能未启用浏览器登录，请改用 Auth Key 登录。"
		if authKey != "" {
			msg = "已使用 Auth Key 发起登录；若长时间停留在“尚未完成登录”，请检查 Key 是否有效、控制器是否可达。"
		}
		m.refresh(c, true, true, func(bool) {
			m.showBanner(c, msg, "ok", false)
		})
	})
}

func (m *uiModel) relogin(c *ui.Context) {
	if m.busy.Peek() {
		return
	}
	m.runAsync(c, func(ctx context.Context) error {
		return m.ctrl.Relogin(ctx, "")
	}, func(err error) {
		if err != nil {
			m.showBanner(c, err.Error(), "error", false)
			m.refresh(c, true, false, nil)
			return
		}
		m.refresh(c, false, false, func(bool) {
			m.showBanner(c, "已请求重新登录，请在浏览器完成授权；若登录链接未出现，该控制器可能未启用浏览器登录。", "ok", false)
		})
	})
}

func (m *uiModel) cancelLogin(c *ui.Context) {
	if m.busy.Peek() {
		return
	}
	id := m.pendingSwitchBack.Peek()
	if id == "" {
		return
	}
	m.runAsync(c, func(ctx context.Context) error {
		return m.ctrl.SwitchProfile(ctx, id)
	}, func(err error) {
		if err != nil {
			m.showBanner(c, err.Error(), "error", false)
			m.refresh(c, true, false, nil)
			return
		}
		m.pendingSwitchBack.Set("")
		m.refresh(c, true, true, func(ok bool) {
			if ok {
				m.showBanner(c, "已切回原身份。", "ok", true)
			}
		})
	})
}

func boolp(v bool) *bool    { return &v }
func strp(v string) *string { return &v }

func (m *uiModel) savePrefs(c *ui.Context) {
	if m.busy.Peek() {
		return
	}
	m.settingsMsg.Set(settingsMsg{})
	selected := m.exitSelected.Peek()
	advertiseExit := m.advertiseExit.Peek()
	if selected != "" && advertiseExit {
		m.settingsMsg.Set(settingsMsg{Text: "不能同时使用出口节点和“作为出口节点”，请取消其中一个。", Kind: "error"})
		return
	}
	req := prefsRequest{
		AcceptRoutes:           boolp(m.acceptRoutes.Peek()),
		AcceptDNS:              boolp(m.acceptDNS.Peek()),
		ExitNodeAllowLANAccess: boolp(m.exitAllowLAN.Peek()),
		AdvertiseExitNode:      boolp(advertiseExit),
		AdvertiseRoutes:        strp(m.advertiseRoutes.Peek()),
		RunSSH:                 boolp(m.runSSH.Peek()),
		ShieldsUp:              boolp(m.shieldsUp.Peek()),
		Hostname:               strp(m.hostname.Peek()),
	}
	if selected != m.loadedExitSelection {
		id := selected
		if id == "__current__" {
			id = ""
		}
		req.ExitNodeID = strp(id)
	}
	var saved *prefsInfo
	m.runAsync(c, func(ctx context.Context) error {
		var err error
		saved, err = m.ctrl.SavePrefs(ctx, req)
		return err
	}, func(err error) {
		if err != nil {
			m.settingsMsg.Set(settingsMsg{Text: err.Error(), Kind: "error"})
			return
		}
		if saved != nil {
			if st := m.status.Peek(); st != nil {
				cp := *st
				cp.Prefs = saved
				m.applyStatus(&cp, true)
			}
		}
		m.refresh(c, true, true, func(ok bool) {
			if ok {
				m.settingsMsg.Set(settingsMsg{Text: "设置已保存。", Kind: "ok"})
				m.showBanner(c, "设置已保存。路由/出口节点可能需要控制台或 Headscale 批准。", "ok", true)
			} else {
				m.settingsMsg.Set(settingsMsg{Text: "设置已保存，但刷新状态失败。", Kind: "ok"})
			}
		})
	})
}

func (m *uiModel) manualRefresh(c *ui.Context) {
	if m.busy.Peek() || m.refreshing > 0 {
		return
	}
	m.busy.Set(true)
	m.refresh(c, true, false, func(bool) {
		m.busy.Set(false)
	})
}

func (m *uiModel) currentAuthURL() string {
	st := m.status.Peek()
	if st == nil || !isHTTPURL(st.AuthURL) {
		return ""
	}
	return st.AuthURL
}

func (m *uiModel) copyAuthURL(c *ui.Context) {
	u := m.currentAuthURL()
	if u == "" {
		return
	}
	c.WriteClipboardThen(u, func(err error) {
		if err != nil {
			m.showBanner(c, "复制失败，请手动选中链接复制。", "error", false)
			return
		}
		m.showBanner(c, "登录链接已复制。", "ok", true)
	})
}

func (m *uiModel) openAuthURL(c *ui.Context) {
	u := m.currentAuthURL()
	if u == "" {
		return
	}
	c.OpenURLThen(u, func(err error) {
		if err != nil {
			m.showBanner(c, "无法打开浏览器："+err.Error(), "error", false)
		}
	})
}

func (m *uiModel) copyTailscaleIP(c *ui.Context) {
	st := m.status.Peek()
	if st == nil || len(st.TailscaleIPs) == 0 {
		return
	}
	ip := st.TailscaleIPs[0]
	c.WriteClipboardThen(ip, func(err error) {
		if err != nil {
			m.showBanner(c, "复制失败："+err.Error(), "error", false)
			return
		}
		m.showBanner(c, "已复制 Tailscale IP："+ip, "ok", true)
	})
}

func (m *uiModel) hasPendingSwitchBack() bool {
	id := m.pendingSwitchBack.Get()
	st := m.status.Get()
	if id == "" || st == nil {
		return false
	}
	if id == st.CurrentProfileID {
		return false
	}
	for _, p := range m.profiles.Get() {
		if p.ID == id {
			return true
		}
	}
	return false
}

func (m *uiModel) currentProfile() profileInfo {
	for _, p := range m.profiles.Get() {
		if p.Current {
			return p
		}
	}
	st := m.status.Get()
	if st != nil && st.CurrentProfileID != "" {
		return profileInfo{
			ID:         st.CurrentProfileID,
			Name:       st.CurrentProfileName,
			Current:    true,
			LoggedIn:   st.CurrentLoggedIn,
			ControlURL: st.ControlURL,
		}
	}
	return profileInfo{}
}

func (m *uiModel) loggedIn() bool {
	st := m.status.Get()
	return st != nil && st.CurrentLoggedIn
}

func (m *uiModel) settingsDisabled() bool {
	st := m.status.Get()
	return m.busy.Get() || st == nil || !st.CurrentLoggedIn
}

func (m *uiModel) canConnect() bool {
	st := m.status.Get()
	if st == nil || !st.CurrentLoggedIn || m.busy.Get() {
		return false
	}
	return st.BackendState != ipn.Running.String() && st.BackendState != ipn.Starting.String()
}

func (m *uiModel) canDisconnect() bool {
	st := m.status.Get()
	if st == nil || !st.CurrentLoggedIn || m.busy.Get() {
		return false
	}
	return st.BackendState == ipn.Running.String() || st.BackendState == ipn.Starting.String()
}

func (m *uiModel) view() {
	c := ui.Current()
	m.setContext(c)
	m.installPolling(c)
	ui.ScrollView().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
		ui.Column().Style(s.Width(s.Fill), s.Padding(16), s.Gap(14), s.Align(s.Stretch)).Children(func() {
			m.headerView(c)
			m.bannerView()
			m.statusView(c)
			m.peersView()
			m.accountsView(c)
			m.settingsView(c)
			m.diagnosticsView()
		})
	})
	m.deleteDialogView(c)
}

func (m *uiModel) installPolling(c *ui.Context) {
	ui.Effect(func() {
		hidden := c.WindowHidden().Get()
		m.windowVisible.Store(!hidden)
		if hidden {
			return
		}
		m.refresh(c, true, false, nil)
		var cancel func()
		var tick func()
		tick = func() {
			if !m.busy.Peek() && m.refreshing == 0 {
				m.pollCount++
				m.refresh(c, m.pollCount%5 == 0, false, nil)
			}
			cancel = c.After(2*time.Second, tick)
		}
		cancel = c.After(2*time.Second, tick)
		ui.OnCleanup(func() {
			if cancel != nil {
				cancel()
			}
		})
	})
}

func (m *uiModel) headerView(c *ui.Context) {
	ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(10)).Children(func() {
		ui.Text("Tailscale 便携版管理").Style(s.FontSize(20), s.FontWeight(s.Bold))
		ui.Spacer()
		ui.Button("刷新").Disabled(func() bool { return m.busy.Get() || m.refreshing > 0 }).OnClick(func() {
			m.manualRefresh(c)
		})
	})
}

func (m *uiModel) bannerView() {
	ui.Box().Style(s.Dynamic(func() s.Attr {
		b := m.banner.Get()
		base := s.Of(s.Width(s.Fill), s.Padding(10), s.Radius(8), s.BorderWidth(1), s.Background(s.Palette.Surface))
		if b.Kind == "error" {
			return s.Of(base, s.BorderColor(s.Palette.Danger), s.TextColor(s.Palette.Danger))
		}
		if b.Kind == "ok" {
			return s.Of(base, s.BorderColor(s.Palette.Success), s.TextColor(s.Palette.Success))
		}
		return s.Of(base, s.BorderColor(s.Palette.Border), s.TextColor(s.Palette.Text))
	})).Hidden(func() bool {
		return m.banner.Get().Text == ""
	}).Children(func() {
		ui.Text(func() string { return m.banner.Get().Text })
	})
}

func (m *uiModel) statusView(c *ui.Context) {
	ui.Column().Style(cardStyle).Children(func() {
		ui.Text("状态").Style(sectionTitleStyle)
		ui.Show(func() bool { return m.status.Get() == nil }, func() {
			ui.Text("正在读取状态…").Style(hintStyle)
		}, func() {
			ui.Column().Style(s.Gap(4)).Children(func() {
				ui.Text(func() string {
					st := m.status.Get()
					if st == nil {
						return ""
					}
					return "连接状态：" + stateLabel(st.BackendState)
				})
				ui.Show(func() bool { st := m.status.Get(); return st != nil && st.HostName != "" }, func() {
					ui.Text(func() string {
						st := m.status.Get()
						if st == nil {
							return ""
						}
						return "本机名：" + st.HostName
					})
				})
				ui.Show(func() bool { st := m.status.Get(); return st != nil && len(st.TailscaleIPs) > 0 }, func() {
					ui.Text(func() string {
						st := m.status.Get()
						if st == nil {
							return ""
						}
						return "Tailscale IP：" + strings.Join(st.TailscaleIPs, ", ")
					})
				})
				ui.Show(func() bool { st := m.status.Get(); return st != nil && st.Tailnet != "" }, func() {
					ui.Text(func() string {
						st := m.status.Get()
						if st == nil {
							return ""
						}
						return "Tailnet：" + st.Tailnet
					})
				})
				ui.Show(func() bool { return len(m.peers.Get()) > 0 }, func() {
					ui.Text(func() string {
						return "连接路径：" + peerPathSummary(m.peers.Get())
					}).Style(hintStyle)
				})
				ui.Show(func() bool { st := m.status.Get(); return st != nil && st.ControlURL != "" }, func() {
					ui.Text(func() string {
						st := m.status.Get()
						if st == nil {
							return ""
						}
						return "控制服务器：" + st.ControlURL
					})
				})
				ui.Show(func() bool { st := m.status.Get(); return st != nil && st.Version != "" }, func() {
					ui.Text(func() string {
						st := m.status.Get()
						if st == nil {
							return ""
						}
						return "版本：" + st.Version
					})
				})
				ui.Show(func() bool {
					st := m.status.Get()
					return st != nil && len(st.Health) > 0
				}, func() {
					ui.Text(func() string {
						st := m.status.Get()
						if st == nil {
							return ""
						}
						return "⚠ " + strings.Join(st.Health, "\n⚠ ")
					}).Style(s.TextColor(s.Palette.Warning), s.FontSize(12))
				})
				ui.Show(func() bool { st := m.status.Get(); return st != nil && isHTTPURL(st.AuthURL) }, func() {
					ui.Column().Style(authBoxStyle).Children(func() {
						ui.Text("需要完成登录授权").Style(s.FontWeight(s.Bold))
						ui.Text("浏览器应已自动打开登录页；如未打开，请点击下方“打开登录页”或复制链接到浏览器。").Style(hintStyle)
						ui.Text(func() string {
							st := m.status.Get()
							if st == nil {
								return ""
							}
							return st.AuthURL
						}).Style(s.SingleLine(false))
						ui.Row().Style(s.Gap(8), s.Wrap(true)).Children(func() {
							ui.Button("打开登录页").OnClick(func() { m.openAuthURL(c) })
							ui.Button("复制登录链接").OnClick(func() { m.copyAuthURL(c) })
						})
					})
				})
				ui.Show(func() bool {
					st := m.status.Get()
					return st != nil && !isHTTPURL(st.AuthURL) && !st.CurrentLoggedIn
				}, func() {
					ui.Column().Style(authBoxStyle).Children(func() {
						ui.Text("登录尚未完成且未出现登录链接：该控制器可能未启用浏览器登录（如 Headscale 默认配置），请在下方表单填入与当前控制器匹配且未被使用过的 Auth Key 后重新登录；若刚提交过 Key，请耐心等待完成。").Style(hintStyle)
					})
				})
			})
		})
		ui.Row().Style(s.Gap(8), s.Wrap(true)).Children(func() {
			ui.PrimaryButton("连接").Disabled(func() bool { return !m.canConnect() }).OnClick(func() {
				m.connect(c, true)
			})
			ui.Button("断开").Disabled(func() bool { return !m.canDisconnect() }).OnClick(func() {
				m.connect(c, false)
			})
			ui.Button("复制 Tailscale IP").Disabled(func() bool {
				st := m.status.Get()
				return st == nil || len(st.TailscaleIPs) == 0
			}).OnClick(func() { m.copyTailscaleIP(c) })
		})
	})
}

func (m *uiModel) peersView() {
	ui.Column().Style(cardStyle).Children(func() {
		ui.Text("节点").Style(sectionTitleStyle)
		ui.Show(func() bool { return len(m.peers.Get()) == 0 }, func() {
			ui.Text("暂无节点。连接并登录后，这里会显示 tailnet 内其他节点的在线与连接路径状态。").Style(hintStyle)
		})
		ui.For(m.peers, func(p peerInfo) string {
			if p.ID == "" {
				return p.Name + "|" + strings.Join(p.TailscaleIPs, ",")
			}
			return p.ID
		}, func(p peerInfo) {
			m.peerRow(p)
		})
	})
}

func (m *uiModel) peerRow(p peerInfo) {
	dot := "●"
	dotColor := s.Palette.Success
	if !p.Online {
		dot = "○"
		dotColor = s.Palette.TextMuted
	}
	ui.Row().Style(profileRowStyle).Children(func() {
		ui.Text(dot).Style(s.TextColor(dotColor), s.FontSize(12))
		ui.Column().Style(s.Grow(1), s.Gap(2), s.MinWidth(0)).Children(func() {
			ui.Row().Style(s.Gap(6), s.Align(s.Center), s.Wrap(true)).Children(func() {
				ui.Text(p.Name).Style(s.FontWeight(s.Semibold))
				if p.Online {
					ui.Text("在线").Style(badgeStyle)
				} else {
					ui.Text("离线").Style(offlineBadgeStyle)
				}
			})
			if len(p.TailscaleIPs) > 0 {
				ui.Text(strings.Join(p.TailscaleIPs, ", ")).Style(hintStyle)
			}
		})
		ui.Text(peerPath(p)).Style(hintStyle)
	})
}

func (m *uiModel) accountsView(c *ui.Context) {
	ui.Column().Style(cardStyle).Children(func() {
		ui.Text("账号 / 身份").Style(sectionTitleStyle)
		ui.Dynamic(func() {
			p := m.currentProfile()
			if p.ID == "" {
				ui.Text("当前为未登录的新身份；可以切换到下方已有身份，或在下面填写控制服务器 URL 登录。").Style(hintStyle)
				return
			}
			ui.Row().Style(profileCurrentStyle).Children(func() {
				m.avatarView(p)
				ui.Column().Style(s.Grow(1), s.Gap(2), s.MinWidth(0)).Children(func() {
					ui.Row().Style(s.Gap(6), s.Align(s.Center), s.Wrap(true)).Children(func() {
						ui.Text(func() string {
							cp := m.currentProfile()
							return profileTitle(cp)
						}).Style(s.FontWeight(s.Semibold))
						ui.Text("当前").Style(badgeStyle)
					})
					ui.Text(func() string {
						cp := m.currentProfile()
						sub := profileSubtitle(cp)
						if sub == "" && !cp.LoggedIn {
							return "尚未完成登录"
						}
						return sub
					}).Style(hintStyle)
				})
			})
		})
		ui.For(func() []profileInfo {
			var others []profileInfo
			for _, p := range m.profiles.Get() {
				if !p.Current {
					others = append(others, p)
				}
			}
			return others
		}, func(p profileInfo) string { return p.ID }, func(p profileInfo) {
			m.profileRow(c, p)
		})
		ui.Show(func() bool { return len(m.profiles.Get()) == 0 }, func() {
			ui.Text("没有可用的已登录身份。请填写控制服务器 URL 登录，或先运行 migrate-official.bat 迁移官方登录状态。").Style(hintStyle)
		})
		ui.Text("新增身份 / 登录").Style(s.FontSize(14), s.FontWeight(s.Bold))
		ui.Column().Style(s.Gap(4)).Children(func() {
			ui.Text("控制服务器 URL：").Style(fieldLabelStyle)
			ui.TextInput(m.controlURL).Placeholder("https://controlplane.tailscale.com 或 Headscale 地址").Label("控制服务器 URL").Style(s.Width(s.Fill))
		})
		ui.Column().Style(s.Gap(4)).Children(func() {
			ui.Text("Auth Key（可选）：").Style(fieldLabelStyle)
			ui.TextInput(m.authKey).Password(true).Placeholder("留空则使用浏览器授权登录").Label("Auth Key（可选）").Style(s.Width(s.Fill))
		})
		ui.Row().Style(s.Gap(8), s.Wrap(true), s.Align(s.Center)).Children(func() {
			ui.PrimaryButton("登录 / 新增身份").Disabled(func() bool { return m.busy.Get() }).OnClick(func() {
				m.login(c)
			})
			ui.Button("重新登录当前身份").Disabled(func() bool { return m.busy.Get() || !m.loggedIn() }).OnClick(func() {
				m.relogin(c)
			})
			ui.Show(func() bool { return m.hasPendingSwitchBack() }, func() {
				ui.Button("取消并切回上一个身份").Disabled(func() bool { return m.busy.Get() }).OnClick(func() {
					m.cancelLogin(c)
				})
			})
		})
		ui.Text("新增身份会先切换到未登录的新配置；登录失败或取消时可切回原身份。Auth Key 仅用于本次登录请求，不会保存。").Style(hintStyle)
		ui.Show(func() bool { return len(m.profiles.Get()) > 1 }, func() {
			ui.Text("当前身份不能删除；如需删除当前身份，请先切换到其他身份。").Style(hintStyle)
		})
	})
}

func (m *uiModel) profileRow(c *ui.Context, p profileInfo) {
	styleAttr := profileRowStyle
	if p.Current {
		styleAttr = profileCurrentStyle
	}
	ui.Row().Style(styleAttr).Children(func() {
		m.avatarView(p)
		ui.Column().Style(s.Grow(1), s.Gap(2), s.MinWidth(0)).Children(func() {
			ui.Row().Style(s.Gap(6), s.Align(s.Center), s.Wrap(true)).Children(func() {
				ui.Text(profileTitle(p)).Style(s.FontWeight(s.Semibold))
				if p.Current {
					ui.Text("当前").Style(badgeStyle)
				}
				ui.Show(func() bool { return profileIsDuplicate(m.profiles.Get(), p.ID) }, func() {
					ui.Text("可能重复").Style(duplicateBadgeStyle)
				})
			})
			ui.Text(profileSubtitle(p)).Style(hintStyle)
			ui.Text("ID: " + shortProfileID(p.ID)).Style(hintStyle)
			if !p.LoggedIn {
				ui.Text("未登录").Style(hintStyle)
			}
		})
		ui.Row().Style(s.Gap(6), s.Wrap(true), s.Align(s.Center)).Children(func() {
			label := "切换"
			if p.Current {
				label = "当前"
			}
			ui.Button(label).Disabled(func() bool { return m.busy.Get() || p.Current }).OnClick(func() {
				m.switchProfile(c, p.ID)
			})
			if !p.Current {
				ui.Button("删除").Style(s.TextColor(s.Palette.Danger)).Disabled(func() bool { return m.busy.Get() }).OnClick(func() {
					m.deleteTarget.Set(p.ID)
				})
			}
		})
	})
}

func (m *uiModel) deleteDialogView(c *ui.Context) {
	ui.DialogFor(m.deleteTarget, func(id string, _ ui.Element) {
		ui.Column().Style(s.Gap(12), s.Width(s.Fill)).Children(func() {
			ui.Text("删除身份？").Style(s.FontSize(16), s.FontWeight(s.Bold))
			ui.Text(fmt.Sprintf("将删除身份（ID: %s）。删除后该身份的本地配置和数据会被移除，需要重新登录才能恢复。", shortProfileID(id))).Style(hintStyle)
			ui.Row().Style(s.Gap(8), s.Wrap(true), s.Justify(s.End)).Children(func() {
				ui.Button("取消").OnClick(func() {
					m.deleteTarget.Set("")
				})
				ui.Button("确认删除").Style(s.TextColor(s.Palette.Danger)).OnClick(func() {
					m.deleteTarget.Set("")
					m.confirmDeleteProfile(c, id)
				})
			})
		})
	})
}

func (m *uiModel) confirmDeleteProfile(c *ui.Context, id string) {
	if id == "" || m.busy.Peek() {
		return
	}
	m.runAsync(c, func(ctx context.Context) error {
		return m.ctrl.DeleteProfile(ctx, id)
	}, func(err error) {
		if err != nil {
			m.showBanner(c, err.Error(), "error", false)
			m.refresh(c, true, false, nil)
			return
		}
		if m.pendingSwitchBack.Peek() == id {
			m.pendingSwitchBack.Set("")
		}
		m.refresh(c, true, true, func(ok bool) {
			if ok {
				m.showBanner(c, "已删除身份。", "ok", true)
			}
		})
	})
}

func profileIdentityKey(p profileInfo) string {
	login := strings.ToLower(strings.TrimSpace(p.LoginName))
	tailnet := strings.ToLower(strings.TrimSpace(p.Tailnet))
	control := strings.ToLower(strings.TrimRight(strings.TrimSpace(p.ControlURL), "/"))
	if login == "" && tailnet == "" && control == "" {
		return ""
	}
	if control == "" {
		control = strings.ToLower(ipn.DefaultControlURL)
	}
	return login + "\x00" + tailnet + "\x00" + control
}

func profileIsDuplicate(profiles []profileInfo, id string) bool {
	key := ""
	for _, p := range profiles {
		if p.ID == id {
			key = profileIdentityKey(p)
			break
		}
	}
	if key == "" {
		return false
	}
	n := 0
	for _, p := range profiles {
		if profileIdentityKey(p) == key {
			n++
		}
	}
	return n > 1
}

func duplicateProfileKeys(profiles []profileInfo) map[string]bool {
	counts := make(map[string]int)
	for _, p := range profiles {
		key := profileIdentityKey(p)
		if key != "" {
			counts[key]++
		}
	}
	duplicates := make(map[string]bool)
	for key, n := range counts {
		if n > 1 {
			duplicates[key] = true
		}
	}
	return duplicates
}

func shortProfileID(id string) string {
	id = strings.TrimSpace(id)
	r := []rune(id)
	if len(r) <= 8 {
		return id
	}
	return string(r[:8])
}

// peerPath returns the human-readable data-plane path label for a peer.
// It mirrors the official CLI/HTML status semantics: a peer only reports a
// concrete path (direct/relay/peer-relay) while Active; Relay is a
// persistent home-DERP region and must not be treated as "currently
// relaying" on its own.
func peerPath(p peerInfo) string {
	if !p.Online {
		if p.LastSeen.IsZero() {
			return "离线"
		}
		return "离线 · 最后见 " + lastSeenFmt(p.LastSeen)
	}
	switch {
	case p.Active && p.CurAddr != "":
		return "直连 " + p.CurAddr
	case p.Active && p.PeerRelay != "":
		return "节点中继 " + p.PeerRelay
	case p.Active && p.Relay != "":
		return "中继 " + p.Relay
	default:
		return "未建立"
	}
}

func peerPathSummary(peers []peerInfo) string {
	var direct, relay, peerRelay, pending, offline int
	for _, p := range peers {
		if !p.Online {
			offline++
			continue
		}
		switch {
		case p.Active && p.CurAddr != "":
			direct++
		case p.Active && p.PeerRelay != "":
			peerRelay++
		case p.Active && p.Relay != "":
			relay++
		default:
			pending++
		}
	}
	return fmt.Sprintf("直连 %d · 中继 %d · 节点中继 %d · 未建立 %d · 离线 %d",
		direct, relay, peerRelay, pending, offline)
}

func lastSeenFmt(t time.Time) string {
	d := time.Since(t)
	if d < time.Minute {
		d = time.Minute
	}
	switch {
	case d < time.Hour:
		return fmt.Sprintf("%d 分钟前", int(d.Minutes()))
	case d < 24*time.Hour:
		return fmt.Sprintf("%d 小时前", int(d.Hours()))
	default:
		return fmt.Sprintf("%d 天前", int(d.Hours()/24))
	}
}

func profileTitle(p profileInfo) string {
	if p.Name != "" {
		return p.Name
	}
	if p.DisplayName != "" {
		return p.DisplayName
	}
	if p.LoginName != "" {
		return p.LoginName
	}
	if p.ID != "" {
		return p.ID
	}
	return "未命名身份"
}

func profileSubtitle(p profileInfo) string {
	var parts []string
	if p.LoginName != "" {
		parts = append(parts, p.LoginName)
	}
	if p.Tailnet != "" {
		parts = append(parts, p.Tailnet)
	}
	if p.ControlURL != "" {
		parts = append(parts, p.ControlURL)
	}
	return strings.Join(parts, " · ")
}

func (m *uiModel) avatarView(p profileInfo) {
	label := profileTitle(p)
	avatarStyle := s.Of(s.Width(36), s.Height(36), s.NoShrink(true))
	fallback := func() {
		ui.Avatar(label, nil).Style(avatarStyle, s.FontSize(14))
	}
	if !isHTTPURL(p.ProfilePicURL) {
		fallback()
		return
	}
	img := m.avatarSignal(p.ProfilePicURL)
	ui.Show(func() bool { return img.Get() == nil }, fallback, func() {
		ui.Box().Style(s.Width(36), s.Height(36), s.Radius(18), s.Overflow(s.Clip), s.NoShrink(true)).Children(func() {
			ui.Image(func() ui.ImageSource { return img.Get() }).Fit(ui.Cover).Style(s.Width(s.Fill), s.Height(s.Fill))
		})
	})
}

// avatarSignal returns the signal that displays the profile picture at
// rawURL. The signal is kept per URL so an in-flight load is not lost when
// the view is rebuilt by the status polling. Both the creation and the
// updates happen on the main thread (the loader posts back through
// c.Post), so the cache map needs no lock.
func (m *uiModel) avatarSignal(rawURL string) *ui.Signal[ui.ImageSource] {
	if sig := m.avatarSigs[rawURL]; sig != nil {
		return sig
	}
	src := m.avatars.existing(rawURL)
	sig := ui.NewSignal[ui.ImageSource](src)
	if src == nil && m.avatars != nil {
		c := ui.Current()
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
			defer cancel()
			got := m.avatars.load(ctx, rawURL)
			if got != nil {
				c.Post(func() { sig.Set(got) })
			}
		}()
	}
	m.avatarSigs[rawURL] = sig
	return sig
}

func (m *uiModel) settingsView(c *ui.Context) {
	ui.Column().Style(cardStyle).Children(func() {
		ui.Text("常用设置").Style(sectionTitleStyle)
		ui.Show(func() bool {
			st := m.status.Get()
			return st == nil || !st.CurrentLoggedIn
		}, func() {
			ui.Text("当前身份未登录，请先在上方登录或切换到已登录身份后再修改设置。").Style(hintStyle)
		})
		ui.Checkbox(m.acceptRoutes, "使用其他节点通告的子网路由（Accept routes）").Disabled(func() bool { return m.settingsDisabled() })
		ui.Checkbox(m.acceptDNS, "使用 Tailscale DNS 配置（Accept DNS）").Disabled(func() bool { return m.settingsDisabled() })
		ui.Column().Style(s.Gap(4)).Children(func() {
			ui.Text("出口节点（Exit node）").Style(fieldLabelStyle)
			ui.SelectNamed(m.exitSelected, m.exitOptions, func(v string) string {
				labels := m.exitLabels.Get()
				if labels != nil {
					if label, ok := labels[v]; ok {
						return label
					}
				}
				return v
			}).Label("出口节点（Exit node）").Style(s.Width(s.Fill)).Disabled(func() bool { return m.settingsDisabled() })
		})
		ui.Checkbox(m.exitAllowLAN, "使用出口节点时允许访问本地局域网（Allow LAN access）").Disabled(func() bool { return m.settingsDisabled() })
		ui.Checkbox(m.advertiseExit, "将此设备作为出口节点（Advertise exit node）").Disabled(func() bool { return m.settingsDisabled() })
		ui.Column().Style(s.Gap(4)).Children(func() {
			ui.Text("通告子网路由（每行或逗号分隔 CIDR，例如 192.168.1.0/24）").Style(fieldLabelStyle)
			ui.TextArea(m.advertiseRoutes).Placeholder("10.0.0.0/8, 192.168.0.0/24").Lines(3, 8).Label("通告子网路由").Style(s.Width(s.Fill)).Disabled(func() bool { return m.settingsDisabled() })
		})
		ui.Checkbox(m.runSSH, "运行 Tailscale SSH 服务器（Run SSH）").Disabled(func() bool { return m.settingsDisabled() })
		ui.Text("启用 SSH 需要以管理员运行便携版，且控制面/tailnet 已启用 Tailscale SSH（Headscale 通常不支持）；切换可能断开现有的 Tailscale SSH 会话。").Style(hintStyle)
		ui.Checkbox(m.shieldsUp, "阻止入站连接（Shields up）").Disabled(func() bool { return m.settingsDisabled() })
		ui.Column().Style(s.Gap(4)).Children(func() {
			ui.Text("主机名（Hostname）：").Style(fieldLabelStyle)
			ui.TextInput(m.hostname).Placeholder("留空使用系统主机名").Label("主机名（Hostname）").Style(s.Width(s.Fill)).Disabled(func() bool { return m.settingsDisabled() })
		})
		ui.Text("出口节点与“作为出口节点”互斥；出口节点、子网路由需在控制台或 Headscale 批准后生效。主机名留空后如未立即恢复系统名，请重连或重启便携版。").Style(hintStyle)
		ui.Row().Style(s.Gap(10), s.Align(s.Center), s.Wrap(true)).Children(func() {
			ui.PrimaryButton("保存设置").Disabled(func() bool { return m.settingsDisabled() }).OnClick(func() {
				m.savePrefs(c)
			})
			ui.Text(func() string { return m.settingsMsg.Get().Text }).Style(s.Dynamic(func() s.Attr {
				msg := m.settingsMsg.Get()
				if msg.Kind == "error" {
					return s.Of(s.FontSize(12), s.TextColor(s.Palette.Danger))
				}
				if msg.Kind == "ok" {
					return s.Of(s.FontSize(12), s.TextColor(s.Palette.Success))
				}
				return s.FontSize(12)
			}))
		})
	})
}

func (m *uiModel) diagnosticsView() {
	ui.Column().Style(cardStyle).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(8)).Children(func() {
			ui.Text("诊断信息").Style(sectionTitleStyle)
			ui.Spacer()
			ui.Button(func() string {
				if m.diagOpen.Get() {
					return "收起"
				}
				return "展开"
			}).OnClick(func() {
				m.diagOpen.Update(func(v bool) bool { return !v })
			})
		})
		ui.Show(func() bool { return m.diagOpen.Get() }, func() {
			ui.Column().Style(s.Gap(4)).Children(func() {
				ui.Text(func() string {
					st := m.status.Get()
					if st == nil {
						return "当前 Windows SID：（未知）"
					}
					sid := st.CurrentSID
					if sid == "" {
						sid = "（未知）"
					}
					return "当前 Windows SID：" + sid
				})
				ui.Text(func() string {
					st := m.status.Get()
					if st == nil {
						return "管理员权限：否"
					}
					if st.IsAdmin {
						return "管理员权限：是"
					}
					return "管理员权限：否"
				})
				ui.Text(func() string {
					st := m.status.Get()
					if st == nil {
						return "LocalAPI 可见身份数：0"
					}
					return fmt.Sprintf("LocalAPI 可见身份数：%d", len(st.Profiles))
				})
				ui.Text(func() string {
					st := m.status.Get()
					if st == nil || st.CurrentProfileID == "" {
						return "当前 profile ID：（空）"
					}
					return "当前 profile ID：" + st.CurrentProfileID
				})
				ui.Text(func() string {
					st := m.status.Get()
					if st == nil {
						return "控制服务器："
					}
					return "控制服务器：" + st.ControlURL
				})
				ui.Text(func() string {
					st := m.status.Get()
					if st == nil {
						return "后端状态："
					}
					return "后端状态：" + st.BackendState
				})
				ui.Show(func() bool {
					st := m.status.Get()
					return st != nil && len(st.Profiles) <= 1
				}, func() {
					ui.Text("如果官方客户端有多个身份但这里只显示 1 个：请退出便携版后重新运行 migrate-official.bat（会自动处理 TPM 封装状态）；" +
						"旧版迁移的便携状态可退出便携版并停止官方服务后运行 migrate-official.bat fix-owner；" +
						"也可以直接在上方“新增身份 / 登录”中添加账号。").Style(hintStyle)
				})
			})
		})
	})
}
