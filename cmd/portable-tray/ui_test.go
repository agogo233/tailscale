// Copyright (c) Tailscale Inc & contributors
// SPDX-License-Identifier: BSD-3-Clause

//go:build windows

package main

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"tailscale.com/ipn"
)

type loginCall struct {
	controlURL string
	authKey    string
}

type fakeController struct {
	mu sync.Mutex

	status    *statusResponse
	statusErr error

	connectErr   error
	connectNext  *statusResponse
	connectCalls []bool

	switchErr   error
	switchNext  map[string]*statusResponse
	switchCalls []string

	deleteErr   error
	deleteCalls []string

	loginErr   error
	loginNext  *statusResponse
	loginCalls []loginCall

	reloginErr   error
	reloginCalls []string

	saveErr    error
	savedPrefs *prefsInfo
	saveCalls  []prefsRequest
}

func (f *fakeController) Status(context.Context, bool) (*statusResponse, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.statusErr != nil {
		return nil, f.statusErr
	}
	if f.status == nil {
		return &statusResponse{}, nil
	}
	return f.status, nil
}

func (f *fakeController) setStatus(st *statusResponse) {
	f.mu.Lock()
	f.status = st
	f.mu.Unlock()
}

func (f *fakeController) Connect(_ context.Context, wantRunning bool) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.connectCalls = append(f.connectCalls, wantRunning)
	if f.connectErr != nil {
		return f.connectErr
	}
	if f.connectNext != nil {
		f.status = f.connectNext
	}
	return nil
}

func (f *fakeController) SwitchProfile(_ context.Context, id string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.switchCalls = append(f.switchCalls, id)
	if f.switchErr != nil {
		return f.switchErr
	}
	if next := f.switchNext[id]; next != nil {
		f.status = next
	}
	return nil
}

func (f *fakeController) DeleteProfile(_ context.Context, id string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.deleteCalls = append(f.deleteCalls, id)
	return f.deleteErr
}

func (f *fakeController) Login(_ context.Context, controlURL, authKey string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.loginCalls = append(f.loginCalls, loginCall{controlURL: controlURL, authKey: authKey})
	if f.loginErr != nil {
		return f.loginErr
	}
	if f.loginNext != nil {
		f.status = f.loginNext
	}
	return nil
}

func (f *fakeController) Relogin(_ context.Context, authKey string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.reloginCalls = append(f.reloginCalls, authKey)
	return f.reloginErr
}

func (f *fakeController) SavePrefs(_ context.Context, req prefsRequest) (*prefsInfo, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.saveCalls = append(f.saveCalls, req)
	if f.saveErr != nil {
		return nil, f.saveErr
	}
	if f.savedPrefs != nil {
		return f.savedPrefs, nil
	}
	return &prefsInfo{}, nil
}

func (f *fakeController) snapshot() ([]bool, []string, []loginCall, []prefsRequest) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.connectCalls), slices.Clone(f.switchCalls), slices.Clone(f.loginCalls), slices.Clone(f.saveCalls)
}

func (f *fakeController) deleteSnapshot() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.deleteCalls)
}

func testProfile(id, name string, current, loggedIn bool) profileInfo {
	return profileInfo{
		ID:        id,
		Name:      name,
		LoginName: name + "@example.com",
		Tailnet:   "example-tailnet",
		Current:   current,
		LoggedIn:  loggedIn,
	}
}

func testStatus() *statusResponse {
	return &statusResponse{
		BackendState:       ipn.Stopped.String(),
		HaveNodeKey:        true,
		Version:            "1.2.3",
		HostName:           "test-host",
		TailscaleIPs:       []string{"100.64.0.1"},
		Tailnet:            "example-tailnet",
		ControlURL:         "https://control.example",
		CurrentProfileID:   "p1",
		CurrentProfileName: "Alice",
		CurrentLoggedIn:    true,
		CurrentSID:         "S-1-5-21-1",
		IsAdmin:            true,
		Profiles:           []profileInfo{testProfile("p1", "Alice", true, true)},
		Prefs: &prefsInfo{
			Hostname:        "old-host",
			ExitNodeIP:      "100.64.0.2",
			AutoExitNode:    "any",
			AdvertiseRoutes: []string{"10.0.0.0/8"},
		},
		ExitNodes: []exitNodeInfo{{ID: "exit-1", Name: "Exit One", Online: true, Current: true}},
	}
}

func newModelTester(t *testing.T, model *uiModel, width, height float32) *ui.Tester {
	t.Helper()
	tt := ui.NewTester(model.view, width, height)
	t.Cleanup(tt.Close)
	return tt
}

func waitFor(t *testing.T, tt *ui.Tester, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for UI condition; texts=%q", tt.Texts())
		}
		tt.Frame()
		time.Sleep(time.Millisecond)
	}
	tt.Frame()
}

func TestUIModelStatusConnectAndPolicyExit(t *testing.T) {
	f := &fakeController{status: testStatus()}
	model := newUIModel(f, nil)
	tt := newModelTester(t, model, 1100, 1800)

	waitFor(t, tt, func() bool {
		return tt.HasText("已停止 (Stopped)") && tt.HasText("test-host") &&
			tt.HasText("100.64.0.1") && tt.HasText("Alice") &&
			tt.HasText("当前出口节点")
	})
	if got := model.exitSelected.Peek(); got != "__current__" {
		t.Errorf("initial exit selection = %q, want __current__", got)
	}
	if err := tt.Click("连接"); err != nil {
		t.Fatalf("click connect: %v", err)
	}
	waitFor(t, tt, func() bool {
		calls, _, _, _ := f.snapshot()
		return len(calls) > 0
	})
	connectCalls, _, _, _ := f.snapshot()
	if !connectCalls[0] {
		t.Errorf("connect wantRunning = false, want true")
	}

	next := testStatus()
	next.BackendState = ipn.Running.String()
	f.setStatus(next)
	tt.Advance(2 * time.Second)
	waitFor(t, tt, func() bool { return tt.HasText("已连接 (Running)") })

	if u := tt.Untracked(); len(u) > 0 {
		t.Errorf("untracked reads: %v", u)
	}
}

func TestUIModelSettingsDirtyAndPolicyPreserved(t *testing.T) {
	f := &fakeController{status: testStatus()}
	model := newUIModel(f, nil)
	tt := newModelTester(t, model, 1100, 1800)

	waitFor(t, tt, func() bool { return tt.HasText("old-host") && tt.HasText("当前出口节点") })

	if err := tt.Focus("主机名（Hostname）"); err != nil {
		t.Fatalf("focus hostname: %v", err)
	}
	tt.Type("-edited")
	typed := model.hostname.Peek()
	if typed == "old-host" || !strings.Contains(typed, "-edited") {
		t.Fatalf("hostname after typing = %q", typed)
	}

	next := testStatus()
	next.HostName = "server-host"
	next.Prefs.Hostname = "server-host"
	f.setStatus(next)
	tt.Advance(2 * time.Second)
	waitFor(t, tt, func() bool {
		st := model.status.Peek()
		return st != nil && st.HostName == "server-host"
	})
	if got := model.hostname.Peek(); got != typed {
		t.Fatalf("dirty hostname was overwritten: got %q, want %q", got, typed)
	}

	if err := tt.Click("保存设置"); err != nil {
		t.Fatalf("click save: %v", err)
	}
	waitFor(t, tt, func() bool {
		_, _, _, calls := f.snapshot()
		return len(calls) > 0
	})
	_, _, _, calls := f.snapshot()
	req := calls[0]
	if req.Hostname == nil || *req.Hostname != typed {
		t.Errorf("saved hostname = %v, want %q", req.Hostname, typed)
	}
	if req.ExitNodeID != nil {
		t.Errorf("policy-managed exit node was sent as exitNodeID=%q", *req.ExitNodeID)
	}
	if req.AdvertiseRoutes == nil || *req.AdvertiseRoutes != "10.0.0.0/8" {
		t.Errorf("saved routes = %v", req.AdvertiseRoutes)
	}
	if req.AcceptRoutes == nil || *req.AcceptRoutes {
		t.Errorf("saved acceptRoutes = %v", req.AcceptRoutes)
	}
}

func TestUIModelLoginAndSwitchBack(t *testing.T) {
	initial := testStatus()
	p2 := testStatus()
	p2.CurrentProfileID = "p2"
	p2.CurrentProfileName = "New"
	p2.CurrentLoggedIn = false
	p2.HaveNodeKey = false
	p2.Profiles = []profileInfo{
		testProfile("p2", "New", true, false),
		testProfile("p1", "Alice", false, true),
	}

	f := &fakeController{
		status:    initial,
		loginNext: p2,
		switchNext: map[string]*statusResponse{
			"p1": initial,
		},
	}
	model := newUIModel(f, nil)
	tt := newModelTester(t, model, 1100, 1800)
	waitFor(t, tt, func() bool { return tt.HasText("Alice") })

	if err := tt.Focus("Auth Key（可选）"); err != nil {
		t.Fatalf("focus auth key: %v", err)
	}
	tt.Type("tskey-auth-test")
	if err := tt.Click("登录 / 新增身份"); err != nil {
		t.Fatalf("click login: %v", err)
	}
	waitFor(t, tt, func() bool {
		_, _, calls, _ := f.snapshot()
		return len(calls) > 0
	})
	_, _, calls, _ := f.snapshot()
	if calls[0].authKey != "tskey-auth-test" {
		t.Errorf("login authKey = %q", calls[0].authKey)
	}
	if calls[0].controlURL != "https://control.example" {
		t.Errorf("login controlURL = %q", calls[0].controlURL)
	}
	waitFor(t, tt, func() bool { return model.authKey.Peek() == "" })

	waitFor(t, tt, func() bool { return tt.HasText("取消并切回上一个身份") })
	if err := tt.Click("取消并切回上一个身份"); err != nil {
		t.Fatalf("click cancel login: %v", err)
	}
	waitFor(t, tt, func() bool {
		_, switches, _, _ := f.snapshot()
		return slices.Contains(switches, "p1")
	})
	waitFor(t, tt, func() bool {
		return model.status.Peek().CurrentProfileID == "p1" && !tt.HasText("取消并切回上一个身份")
	})
	if got := model.pendingSwitchBack.Peek(); got != "" {
		t.Errorf("pendingSwitchBack = %q after switch back", got)
	}
}

func TestUIModelSwitchProfileAutoConnect(t *testing.T) {
	initial := testStatus() // p1: logged in but Stopped
	p2 := testStatus()
	p2.CurrentProfileID = "p2"
	p2.CurrentProfileName = "New"
	p2.CurrentLoggedIn = false
	p2.HaveNodeKey = false
	p2.Profiles = []profileInfo{
		testProfile("p2", "New", true, false),
		testProfile("p1", "Alice", false, true),
	}
	f := &fakeController{
		status:     p2,
		switchNext: map[string]*statusResponse{"p1": initial},
	}
	model := newUIModel(f, nil)
	tt := newModelTester(t, model, 1100, 1800)
	waitFor(t, tt, func() bool { return tt.HasText("New") })

	if err := tt.Click("切换"); err != nil {
		t.Fatalf("click switch: %v", err)
	}
	waitFor(t, tt, func() bool {
		conns, _, _, _ := f.snapshot()
		return len(conns) == 1 && conns[0]
	})
}

func TestUIModelSwitchProfileNoAutoConnectWhenRunning(t *testing.T) {
	running := testStatus()
	running.BackendState = ipn.Running.String()
	p2 := testStatus()
	p2.CurrentProfileID = "p2"
	p2.CurrentProfileName = "New"
	p2.CurrentLoggedIn = false
	p2.HaveNodeKey = false
	p2.Profiles = []profileInfo{
		testProfile("p2", "New", true, false),
		testProfile("p1", "Alice", false, true),
	}
	f := &fakeController{
		status:     p2,
		switchNext: map[string]*statusResponse{"p1": running},
	}
	model := newUIModel(f, nil)
	tt := newModelTester(t, model, 1100, 1800)
	waitFor(t, tt, func() bool { return tt.HasText("New") })

	if err := tt.Click("切换"); err != nil {
		t.Fatalf("click switch: %v", err)
	}
	waitFor(t, tt, func() bool { return model.status.Peek().CurrentProfileID == "p1" })
	if conns, _, _, _ := f.snapshot(); len(conns) != 0 {
		t.Errorf("unexpected connect calls: %v", conns)
	}
}

func TestUIModelRefreshErrorBanner(t *testing.T) {
	f := &fakeController{statusErr: errors.New("status failed")}
	model := newUIModel(f, nil)
	tt := newModelTester(t, model, 900, 700)
	waitFor(t, tt, func() bool { return tt.HasText("status failed") })
}

func TestUIModelLoginKeepsAuthKeyOnFailure(t *testing.T) {
	initial := testStatus()
	f := &fakeController{status: initial, loginErr: errors.New("login failed")}
	model := newUIModel(f, nil)
	tt := newModelTester(t, model, 1100, 1800)
	waitFor(t, tt, func() bool { return tt.HasText("Alice") })

	if err := tt.Focus("Auth Key（可选）"); err != nil {
		t.Fatalf("focus auth key: %v", err)
	}
	tt.Type("tskey-kept")
	if err := tt.Click("登录 / 新增身份"); err != nil {
		t.Fatalf("click login: %v", err)
	}
	waitFor(t, tt, func() bool { return tt.HasText("login failed") })
	if got := model.authKey.Peek(); got != "tskey-kept" {
		t.Errorf("authKey after failed login = %q, want kept for retry", got)
	}
}

func TestMergeStatusPreservesExitNodes(t *testing.T) {
	prev := testStatus()
	st := testStatus()
	st.ExitNodes = nil
	st.SuggestedExitID = ""
	st.SuggestedExitName = ""
	st.HostName = "new-host"

	merged := mergeStatus(prev, st, false)
	if merged == st {
		t.Fatal("mergeStatus returned original pointer")
	}
	if len(merged.ExitNodes) != 1 || merged.ExitNodes[0].ID != "exit-1" {
		t.Errorf("ExitNodes = %+v", merged.ExitNodes)
	}
	if merged.HostName != "new-host" {
		t.Errorf("HostName = %q", merged.HostName)
	}
	st.ExitNodes = nil
	if p := mergeStatus(prev, st, true); len(p.ExitNodes) != 0 {
		t.Errorf("peers=true should not merge old exit nodes: %+v", p.ExitNodes)
	}
	if got := mergeStatus(nil, st, false); got != st {
		t.Errorf("mergeStatus(nil prev) returned %p, want %p", got, st)
	}
}

func TestUIModelDuplicateProfileMarkerAndDelete(t *testing.T) {
	st := testStatus()
	dup := testProfile("p2", "Alice", false, true)
	st.Profiles = []profileInfo{
		testProfile("p1", "Alice", true, true),
		dup,
	}
	f := &fakeController{status: st}
	model := newUIModel(f, nil)
	tt := newModelTester(t, model, 1100, 1800)

	waitFor(t, tt, func() bool {
		return tt.HasText("可能重复") && tt.HasText("ID: p2")
	})
	if err := tt.Click("删除"); err != nil {
		t.Fatalf("click delete: %v", err)
	}
	waitFor(t, tt, func() bool {
		return model.deleteTarget.Peek() == "p2" && tt.HasText("删除身份？")
	})
	if err := tt.Click("确认删除"); err != nil {
		t.Fatalf("click confirm delete: %v", err)
	}
	waitFor(t, tt, func() bool { return len(f.deleteSnapshot()) > 0 })
	if got := f.deleteSnapshot(); !slices.Equal(got, []string{"p2"}) {
		t.Errorf("DeleteProfile calls = %v, want [p2]", got)
	}
}

func TestUIModelAccountsCurrentProfileNotDuplicated(t *testing.T) {
	st := testStatus()
	st.Profiles = []profileInfo{
		testProfile("p1", "Alice", true, true),
		testProfile("p2", "Bob", false, true),
	}
	f := &fakeController{status: st}
	model := newUIModel(f, nil)
	tt := newModelTester(t, model, 1100, 1800)

	waitFor(t, tt, func() bool {
		return tt.HasText("Alice") && tt.HasText("Bob")
	})
	if tt.HasText("ID: p1") {
		t.Errorf("current profile leaked into the identity list; texts=%q", tt.Texts())
	}
	if !tt.HasText("ID: p2") {
		t.Errorf("non-current profile missing from the list; texts=%q", tt.Texts())
	}
	rows := 0
	for _, x := range tt.Texts() {
		if strings.HasPrefix(x, "ID: ") {
			rows++
		}
	}
	if rows != 1 {
		t.Errorf("identity list rendered %d rows, want 1; texts=%q", rows, tt.Texts())
	}
}

func TestProfileIdentityDuplicateHelpers(t *testing.T) {
	p1 := profileInfo{ID: "abcdef1234567890", LoginName: "Alice@Example.com", Tailnet: "Example", ControlURL: "https://Control.Example/"}
	p2 := profileInfo{ID: "fedcba0987654321", LoginName: "alice@example.com", Tailnet: "example", ControlURL: "https://control.example"}
	p3 := profileInfo{ID: "p3", LoginName: "bob@example.com", Tailnet: "example", ControlURL: "https://control.example"}
	pDefault := profileInfo{ID: "p5", LoginName: "carol@example.com", Tailnet: "example"}
	pDefaultExplicit := profileInfo{ID: "p6", LoginName: "carol@example.com", Tailnet: "example", ControlURL: ipn.DefaultControlURL}
	unlogged := profileInfo{ID: "p4"}
	dups := duplicateProfileKeys([]profileInfo{p1, p2, p3, pDefault, pDefaultExplicit, unlogged})
	if !dups[profileIdentityKey(p1)] || !dups[profileIdentityKey(p2)] {
		t.Errorf("expected duplicate keys for p1/p2: %+v", dups)
	}
	if dups[profileIdentityKey(p3)] || dups[profileIdentityKey(unlogged)] {
		t.Errorf("unexpected duplicate keys: %+v", dups)
	}
	if !dups[profileIdentityKey(pDefault)] || !dups[profileIdentityKey(pDefaultExplicit)] {
		t.Errorf("expected duplicate keys for default control URL: %+v", dups)
	}
	if !profileIsDuplicate([]profileInfo{p1, p2, p3}, p1.ID) || profileIsDuplicate([]profileInfo{p1, p2, p3}, p3.ID) {
		t.Error("profileIsDuplicate mismatch")
	}
	if got := shortProfileID(p1.ID); got != "abcdef12" {
		t.Errorf("shortProfileID = %q, want abcdef12", got)
	}
	if got := shortProfileID("p2"); got != "p2" {
		t.Errorf("shortProfileID short = %q, want p2", got)
	}
}

func TestPeerPathAndSummary(t *testing.T) {
	cases := []struct {
		in   peerInfo
		want string
	}{
		{peerInfo{Online: false}, "离线"},
		{peerInfo{Online: false, LastSeen: time.Now().Add(-90 * time.Minute)}, "离线 · 最后见 1 小时前"},
		{peerInfo{Online: true}, "未建立"},
		{peerInfo{Online: true, Active: false, CurAddr: "203.0.113.5:41641"}, "未建立"},
		{peerInfo{Online: true, Active: false, Relay: "sfo"}, "未建立"},
		{peerInfo{Online: true, Active: true, CurAddr: "203.0.113.5:41641", Relay: "nyc"}, "直连 203.0.113.5:41641"},
		{peerInfo{Online: true, Active: true, PeerRelay: "198.51.100.2:3478:17"}, "节点中继 198.51.100.2:3478:17"},
		{peerInfo{Online: true, Active: true, Relay: "sfo"}, "中继 sfo"},
	}
	for _, tc := range cases {
		if got := peerPath(tc.in); got != tc.want {
			t.Errorf("peerPath(%+v) = %q, want %q", tc.in, got, tc.want)
		}
	}

	peers := []peerInfo{
		{ID: "a", Online: true, Active: true, CurAddr: "203.0.113.5:41641"},
		{ID: "b", Online: true, Active: true, Relay: "nyc"},
		{ID: "c", Online: true, Active: true, PeerRelay: "198.51.100.2:3478:5"},
		{ID: "d", Online: true},
		{ID: "e", Online: false},
		{ID: "f", Online: false},
	}
	want := "直连 1 · 中继 1 · 节点中继 1 · 未建立 1 · 离线 2"
	if got := peerPathSummary(peers); got != want {
		t.Errorf("peerPathSummary = %q, want %q", got, want)
	}
	if got := peerPathSummary(nil); got != "直连 0 · 中继 0 · 节点中继 0 · 未建立 0 · 离线 0" {
		t.Errorf("empty summary = %q", got)
	}
}

func TestUIModelPeersViewEmptyState(t *testing.T) {
	f := &fakeController{status: testStatus()}
	model := newUIModel(f, nil)
	tt := newModelTester(t, model, 1100, 2200)
	waitFor(t, tt, func() bool {
		return tt.HasText("暂无节点")
	})
}

func TestUIModelPeersView(t *testing.T) {
	initial := testStatus()
	initial.BackendState = ipn.Running.String()
	initial.Peers = []peerInfo{
		{ID: "a", Name: "alpha", TailscaleIPs: []string{"100.64.0.10"}, Online: true, Active: true, CurAddr: "203.0.113.5:41641", Relay: "nyc"},
		{ID: "e", Name: "echo", TailscaleIPs: []string{"100.64.0.14"}, Online: false, LastSeen: time.Now().Add(-2 * time.Hour)},
	}
	f := &fakeController{status: initial}
	model := newUIModel(f, nil)
	tt := newModelTester(t, model, 1100, 2600)
	waitFor(t, tt, func() bool {
		return tt.HasText("alpha") && tt.HasText("直连 203.0.113.5:41641") &&
			tt.HasText("离线 · 最后见 2 小时前") &&
			tt.HasText("连接路径：直连 1 · 中继 0 · 节点中继 0 · 未建立 0 · 离线 1")
	})
	if u := tt.Untracked(); len(u) > 0 {
		t.Errorf("untracked reads: %v", u)
	}
}
