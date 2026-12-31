// Copyright (c) Tailscale Inc & contributors
// SPDX-License-Identifier: BSD-3-Clause

//go:build windows

package main

import (
	"context"
	"errors"
	"net/netip"
	"slices"
	"strings"
	"testing"
	"time"

	"tailscale.com/client/tailscale/apitype"
	"tailscale.com/ipn"
	"tailscale.com/ipn/ipnstate"
	"tailscale.com/net/tsaddr"
	"tailscale.com/tailcfg"
	"tailscale.com/tailcfg/nodecap"
	"tailscale.com/types/key"
)

type fakeLocalAPI struct {
	status            *ipnstate.Status
	statusNoPeers     *ipnstate.Status
	statusErr         error
	prefs             *ipn.Prefs
	getPrefsErr       error
	curProfile        ipn.LoginProfile
	allProfiles       []ipn.LoginProfile
	profileStatusErr  error
	editPrefsFn       func(*ipn.MaskedPrefs) (*ipn.Prefs, error)
	editPrefsCalls    []*ipn.MaskedPrefs
	switchToEmptyErr  error
	switchProfileErr  error
	switchProfileCall []ipn.ProfileID
	deleteProfileErr  error
	deleteProfileCall []ipn.ProfileID
	startErr          error
	startCalls        []ipn.Options
	startInteractive  error
	startInteractiveN int
	suggest           apitype.ExitNodeSuggestionResponse
	suggestErr        error
}

func (f *fakeLocalAPI) Status(context.Context) (*ipnstate.Status, error) {
	if f.statusErr != nil {
		return nil, f.statusErr
	}
	if f.status == nil {
		return &ipnstate.Status{}, nil
	}
	return f.status, nil
}

func (f *fakeLocalAPI) StatusWithoutPeers(context.Context) (*ipnstate.Status, error) {
	if f.statusErr != nil {
		return nil, f.statusErr
	}
	if f.statusNoPeers != nil {
		return f.statusNoPeers, nil
	}
	if f.status != nil {
		return f.status, nil
	}
	return &ipnstate.Status{}, nil
}

func (f *fakeLocalAPI) GetPrefs(context.Context) (*ipn.Prefs, error) {
	if f.getPrefsErr != nil {
		return nil, f.getPrefsErr
	}
	if f.prefs == nil {
		return &ipn.Prefs{}, nil
	}
	c := *f.prefs
	return &c, nil
}

func (f *fakeLocalAPI) EditPrefs(_ context.Context, mp *ipn.MaskedPrefs) (*ipn.Prefs, error) {
	f.editPrefsCalls = append(f.editPrefsCalls, mp)
	if f.editPrefsFn != nil {
		return f.editPrefsFn(mp)
	}
	var out ipn.Prefs
	if f.prefs != nil {
		out = *f.prefs
	}
	if mp.WantRunningSet {
		out.WantRunning = mp.WantRunning
	}
	if mp.RouteAllSet {
		out.RouteAll = mp.RouteAll
	}
	if mp.CorpDNSSet {
		out.CorpDNS = mp.CorpDNS
	}
	if mp.ExitNodeAllowLANAccessSet {
		out.ExitNodeAllowLANAccess = mp.ExitNodeAllowLANAccess
	}
	if mp.HostnameSet {
		out.Hostname = mp.Hostname
	}
	if mp.RunSSHSet {
		out.RunSSH = mp.RunSSH
	}
	if mp.ShieldsUpSet {
		out.ShieldsUp = mp.ShieldsUp
	}
	if mp.ExitNodeIDSet {
		out.ExitNodeID = mp.ExitNodeID
	}
	if mp.ExitNodeIPSet {
		out.ExitNodeIP = mp.ExitNodeIP
	}
	if mp.AdvertiseRoutesSet {
		out.AdvertiseRoutes = mp.AdvertiseRoutes
	}
	return &out, nil
}

func (f *fakeLocalAPI) ProfileStatus(context.Context) (ipn.LoginProfile, []ipn.LoginProfile, error) {
	if f.profileStatusErr != nil {
		return ipn.LoginProfile{}, nil, f.profileStatusErr
	}
	return f.curProfile, f.allProfiles, nil
}

func (f *fakeLocalAPI) SwitchProfile(_ context.Context, id ipn.ProfileID) error {
	f.switchProfileCall = append(f.switchProfileCall, id)
	return f.switchProfileErr
}

func (f *fakeLocalAPI) DeleteProfile(_ context.Context, id ipn.ProfileID) error {
	f.deleteProfileCall = append(f.deleteProfileCall, id)
	return f.deleteProfileErr
}

func (f *fakeLocalAPI) SwitchToEmptyProfile(context.Context) error {
	return f.switchToEmptyErr
}

func (f *fakeLocalAPI) Start(_ context.Context, opts ipn.Options) error {
	f.startCalls = append(f.startCalls, opts)
	return f.startErr
}

func (f *fakeLocalAPI) StartLoginInteractive(context.Context) error {
	f.startInteractiveN++
	return f.startInteractive
}

func (f *fakeLocalAPI) SuggestExitNode(context.Context) (apitype.ExitNodeSuggestionResponse, error) {
	return f.suggest, f.suggestErr
}

func boolPtr(v bool) *bool { return &v }

func stringPtr(v string) *string { return &v }

func TestValidateControlURL(t *testing.T) {
	tests := []struct {
		in    string
		want  string
		valid bool
	}{
		{"", "", true},
		{" https://control.example/ ", "https://control.example", true},
		{"http://headscale.local:8080", "http://headscale.local:8080", true},
		{"ftp://control.example", "", false},
		{"https://jane@control.example", "", false},
		{"https://control.example/?a=1", "", false},
		{"https://control.example/#frag", "", false},
		{"not a url", "", false},
	}
	for _, tt := range tests {
		got, err := validateControlURL(tt.in)
		if tt.valid {
			if err != nil {
				t.Errorf("validateControlURL(%q) error: %v", tt.in, err)
				continue
			}
			if got != tt.want {
				t.Errorf("validateControlURL(%q) = %q, want %q", tt.in, got, tt.want)
			}
		} else if err == nil {
			t.Errorf("validateControlURL(%q) succeeded, want error", tt.in)
		}
	}
}

func TestParseRouteList(t *testing.T) {
	got, err := parseRouteList(" 10.0.0.0/8,192.168.1.0/24\n10.0.0.0/8 ")
	if err != nil {
		t.Fatalf("parseRouteList: %v", err)
	}
	want := []string{"10.0.0.0/8", "192.168.1.0/24"}
	if !slices.Equal(got, want) {
		t.Errorf("parseRouteList = %v, want %v", got, want)
	}

	for _, bad := range []string{
		"not-a-cidr",
		"192.168.1.1/24",
		"0.0.0.0/0",
		"::/0",
	} {
		if _, err := parseRouteList(bad); err == nil {
			t.Errorf("parseRouteList(%q) succeeded, want error", bad)
		}
	}
}

func TestSavePrefsChangedOnlyAndPolicyExitNode(t *testing.T) {
	ctx := context.Background()
	cur := &ipn.Prefs{
		Hostname:   "old-host",
		ExitNodeID: "node-1",
	}
	f := &fakeLocalAPI{prefs: cur}
	b := newPortableBackend(f)

	got, err := b.SavePrefs(ctx, prefsRequest{
		AcceptRoutes:      boolPtr(false),
		AcceptDNS:         boolPtr(false),
		RunSSH:            boolPtr(false),
		ShieldsUp:         boolPtr(false),
		Hostname:          stringPtr(" old-host "),
		AdvertiseExitNode: boolPtr(false),
	})
	if err != nil {
		t.Fatalf("SavePrefs unchanged: %v", err)
	}
	if len(f.editPrefsCalls) != 0 {
		t.Fatalf("unchanged prefs called EditPrefs %d times", len(f.editPrefsCalls))
	}
	if got == nil || got.Hostname != "old-host" || got.ExitNodeID != "node-1" {
		t.Errorf("unchanged SavePrefs returned %+v", got)
	}

	got, err = b.SavePrefs(ctx, prefsRequest{
		AcceptRoutes: boolPtr(true),
		Hostname:     stringPtr("new-host"),
	})
	if err != nil {
		t.Fatalf("SavePrefs changed: %v", err)
	}
	if len(f.editPrefsCalls) != 1 {
		t.Fatalf("changed prefs called EditPrefs %d times, want 1", len(f.editPrefsCalls))
	}
	mp := f.editPrefsCalls[0]
	if !mp.RouteAllSet || !mp.RouteAll {
		t.Errorf("RouteAll mask = %+v", mp)
	}
	if !mp.HostnameSet || mp.Hostname != "new-host" {
		t.Errorf("Hostname mask = %+v", mp)
	}
	if mp.CorpDNSSet || mp.RunSSHSet || mp.ShieldsUpSet || mp.ExitNodeIDSet || mp.ExitNodeIPSet {
		t.Errorf("unexpected masks: %+v", mp)
	}
	if got == nil || got.Hostname != "new-host" || !got.AcceptRoutes {
		t.Errorf("SavePrefs returned %+v", got)
	}

	f.editPrefsCalls = nil
	f.prefs = &ipn.Prefs{
		ExitNodeIP:   netip.MustParseAddr("100.64.0.2"),
		AutoExitNode: ipn.ExitNodeExpression("any"),
	}
	if _, err := b.SavePrefs(ctx, prefsRequest{AcceptRoutes: boolPtr(true)}); err != nil {
		t.Fatalf("SavePrefs with policy exit node: %v", err)
	}
	if len(f.editPrefsCalls) != 1 {
		t.Fatalf("EditPrefs calls = %d", len(f.editPrefsCalls))
	}
	if f.editPrefsCalls[0].ExitNodeIDSet || f.editPrefsCalls[0].ExitNodeIPSet {
		t.Errorf("policy exit node was changed without explicit selection: %+v", f.editPrefsCalls[0])
	}

	f.editPrefsCalls = nil
	if _, err := b.SavePrefs(ctx, prefsRequest{ExitNodeID: stringPtr("")}); err != nil {
		t.Fatalf("SavePrefs clear exit node: %v", err)
	}
	if len(f.editPrefsCalls) != 1 {
		t.Fatalf("EditPrefs calls = %d", len(f.editPrefsCalls))
	}
	mp = f.editPrefsCalls[0]
	if !mp.ExitNodeIDSet || mp.ExitNodeID != "" || !mp.ExitNodeIPSet || mp.ExitNodeIP.IsValid() {
		t.Errorf("clear exit node mask = %+v", mp)
	}
}

func TestSavePrefsValidation(t *testing.T) {
	ctx := context.Background()
	f := &fakeLocalAPI{prefs: &ipn.Prefs{}}
	b := newPortableBackend(f)

	if _, err := b.SavePrefs(ctx, prefsRequest{}); err == nil {
		t.Error("empty request succeeded")
	}
	if _, err := b.SavePrefs(ctx, prefsRequest{Hostname: stringPtr("bad host!")}); err == nil {
		t.Error("invalid hostname succeeded")
	}
	if _, err := b.SavePrefs(ctx, prefsRequest{
		ExitNodeID:        stringPtr("node-1"),
		AdvertiseExitNode: boolPtr(true),
	}); err == nil {
		t.Error("exit node + advertise exit succeeded")
	}
	if _, err := b.SavePrefs(ctx, prefsRequest{AdvertiseRoutes: stringPtr("192.168.1.1/24")}); err == nil {
		t.Error("invalid route succeeded")
	}

	f.prefs = &ipn.Prefs{}
	_, err := b.SavePrefs(ctx, prefsRequest{
		AdvertiseExitNode: boolPtr(true),
		AdvertiseRoutes:   stringPtr("192.168.1.0/24"),
	})
	if err != nil {
		t.Fatalf("advertise exit: %v", err)
	}
	if len(f.editPrefsCalls) != 1 {
		t.Fatalf("EditPrefs calls = %d", len(f.editPrefsCalls))
	}
	mp := f.editPrefsCalls[0]
	if !mp.AdvertiseRoutesSet {
		t.Fatalf("AdvertiseRoutes not set: %+v", mp)
	}
	for _, want := range []netip.Prefix{tsaddr.AllIPv4(), tsaddr.AllIPv6(), netip.MustParsePrefix("192.168.1.0/24")} {
		if !slices.Contains(mp.AdvertiseRoutes, want) {
			t.Errorf("AdvertiseRoutes = %v, missing %v", mp.AdvertiseRoutes, want)
		}
	}
}

func TestLoginRollback(t *testing.T) {
	ctx := context.Background()
	prev := ipn.LoginProfile{ID: "prev-profile", Name: "Prev"}
	sentinel := errors.New("boom")

	tests := []struct {
		name         string
		authKey      string
		configure    func(*fakeLocalAPI)
		wantRollback bool
		wantErr      string
	}{
		{
			name:         "switch empty fails",
			authKey:      "tskey-auth",
			configure:    func(f *fakeLocalAPI) { f.switchToEmptyErr = sentinel },
			wantRollback: false,
			wantErr:      "failed to create new profile",
		},
		{
			name:         "get prefs fails",
			authKey:      "tskey-auth",
			configure:    func(f *fakeLocalAPI) { f.getPrefsErr = sentinel },
			wantRollback: true,
			wantErr:      "failed to load new profile preferences",
		},
		{
			name:         "start fails",
			authKey:      "tskey-auth",
			configure:    func(f *fakeLocalAPI) { f.startErr = sentinel },
			wantRollback: true,
			wantErr:      "failed to start login",
		},
		{
			name:         "start interactive fails",
			authKey:      "",
			configure:    func(f *fakeLocalAPI) { f.startInteractive = sentinel },
			wantRollback: true,
			wantErr:      "requesting login failed",
		},
		{
			name:         "start interactive fails with auth key",
			authKey:      "tskey-auth",
			configure:    func(f *fakeLocalAPI) { f.startInteractive = sentinel },
			wantRollback: true,
			wantErr:      "requesting login failed",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := &fakeLocalAPI{
				curProfile:    prev,
				allProfiles:   []ipn.LoginProfile{prev},
				prefs:         &ipn.Prefs{},
				statusNoPeers: &ipnstate.Status{HaveNodeKey: false},
			}
			tt.configure(f)
			b := newPortableBackend(f)
			err := b.Login(ctx, " https://control.example/ ", tt.authKey)
			if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
				t.Fatalf("Login error = %v, want contains %q", err, tt.wantErr)
			}
			rolledBack := slices.Contains(f.switchProfileCall, ipn.ProfileID("prev-profile"))
			if rolledBack != tt.wantRollback {
				t.Errorf("rollback called = %v, want %v (calls %v)", rolledBack, tt.wantRollback, f.switchProfileCall)
			}
		})
	}
}

func TestLoginSuccess(t *testing.T) {
	ctx := context.Background()
	prev := ipn.LoginProfile{ID: "prev-profile"}
	f := &fakeLocalAPI{
		curProfile:    prev,
		allProfiles:   []ipn.LoginProfile{prev},
		prefs:         &ipn.Prefs{},
		statusNoPeers: &ipnstate.Status{HaveNodeKey: false},
	}
	b := newPortableBackend(f)
	if err := b.Login(ctx, " https://control.example/ ", " tskey-auth "); err != nil {
		t.Fatalf("Login: %v", err)
	}
	if len(f.startCalls) != 1 || f.startCalls[0].AuthKey != "tskey-auth" {
		t.Errorf("Start calls = %+v", f.startCalls)
	}
	if p := f.startCalls[0].UpdatePrefs; !p.WantRunning || p.LoggedOut || p.ControlURL != "https://control.example" {
		t.Errorf("started prefs = %+v", p)
	}
	if f.startInteractiveN != 1 {
		t.Errorf("StartLoginInteractive calls = %d, want 1 (login is only initiated by this call)", f.startInteractiveN)
	}
	if len(f.switchProfileCall) != 0 {
		t.Errorf("unexpected rollback: %v", f.switchProfileCall)
	}

	f = &fakeLocalAPI{
		curProfile:    prev,
		prefs:         &ipn.Prefs{},
		statusNoPeers: &ipnstate.Status{HaveNodeKey: true},
	}
	b = newPortableBackend(f)
	if err := b.Login(ctx, "", ""); err != nil {
		t.Fatalf("Login with node key: %v", err)
	}
	if f.startInteractiveN != 0 {
		t.Errorf("StartLoginInteractive called %d times with HaveNodeKey", f.startInteractiveN)
	}
	if f.startCalls[0].UpdatePrefs.ControlURL != ipn.DefaultControlURL {
		t.Errorf("default ControlURL = %q", f.startCalls[0].UpdatePrefs.ControlURL)
	}
}

func TestRelogin(t *testing.T) {
	ctx := context.Background()
	loggedIn := ipn.LoginProfile{ID: "p1", UserProfile: tailcfg.UserProfile{LoginName: "user@example.com"}}

	f := &fakeLocalAPI{curProfile: ipn.LoginProfile{ID: "p1"}}
	b := newPortableBackend(f)
	if err := b.Relogin(ctx, ""); err == nil || !strings.Contains(err.Error(), "not logged in") {
		t.Errorf("Relogin not logged in error = %v", err)
	}

	f = &fakeLocalAPI{
		curProfile:    loggedIn,
		statusNoPeers: &ipnstate.Status{BackendState: ipn.Running.String()},
	}
	b = newPortableBackend(f)
	if err := b.Relogin(ctx, ""); err != nil {
		t.Fatalf("Relogin running: %v", err)
	}
	if len(f.startCalls) != 0 || f.startInteractiveN != 1 {
		t.Errorf("running relogin starts=%d interactive=%d", len(f.startCalls), f.startInteractiveN)
	}

	f = &fakeLocalAPI{
		curProfile:    loggedIn,
		statusNoPeers: &ipnstate.Status{BackendState: ipn.Stopped.String()},
		prefs:         &ipn.Prefs{},
	}
	b = newPortableBackend(f)
	if err := b.Relogin(ctx, " key "); err != nil {
		t.Fatalf("Relogin stopped: %v", err)
	}
	if len(f.startCalls) != 1 || f.startCalls[0].AuthKey != "key" || !f.startCalls[0].UpdatePrefs.WantRunning {
		t.Errorf("stopped relogin Start = %+v", f.startCalls)
	}
	if f.startInteractiveN != 0 {
		t.Errorf("stopped relogin interactive = %d, want 0 (auth key relogin)", f.startInteractiveN)
	}
}

func TestStatusBuildsProfilesAndExitNodes(t *testing.T) {
	ctx := context.Background()
	var zeroKey key.NodePublic
	peer := &ipnstate.PeerStatus{
		ID:             "exit-1",
		HostName:       "Exit One",
		DNSName:        "exit-one.tailnet.ts.net.",
		Online:         true,
		ExitNodeOption: true,
		ExitNode:       true,
	}
	cur := ipn.LoginProfile{
		ID:             "p1",
		Name:           "Alice",
		ControlURL:     "https://control.example",
		NetworkProfile: ipn.NetworkProfile{DomainName: "tailnet.example"},
		UserProfile:    tailcfg.UserProfile{LoginName: "alice@example.com", DisplayName: "Alice A"},
	}
	f := &fakeLocalAPI{
		status: &ipnstate.Status{
			Version:      "1.2.3",
			BackendState: ipn.Running.String(),
			HaveNodeKey:  true,
			AuthURL:      "",
			Health:       []string{"warn"},
			Self: &ipnstate.PeerStatus{
				HostName:     "my-host",
				TailscaleIPs: []netip.Addr{netip.MustParseAddr("100.64.0.1")},
				CapMap:       tailcfg.NodeCapMap{nodecap.SuggestExitNodeUI: nil},
			},
			CurrentTailnet: &ipnstate.TailnetStatus{Name: "tailnet"},
			Peer:           map[key.NodePublic]*ipnstate.PeerStatus{zeroKey: peer},
		},
		prefs:       &ipn.Prefs{ControlURL: "https://control.override", ExitNodeID: "exit-1"},
		curProfile:  cur,
		allProfiles: []ipn.LoginProfile{cur},
		suggest:     apitype.ExitNodeSuggestionResponse{ID: "exit-1", Name: "Suggested Exit"},
	}
	b := newPortableBackend(f)
	st, err := b.Status(ctx, true)
	if err != nil {
		t.Fatalf("Status: %v", err)
	}
	if st.BackendState != ipn.Running.String() || st.HostName != "my-host" || st.Tailnet != "tailnet" {
		t.Errorf("status = %+v", st)
	}
	if !slices.Equal(st.TailscaleIPs, []string{"100.64.0.1"}) {
		t.Errorf("TailscaleIPs = %v", st.TailscaleIPs)
	}
	if st.ControlURL != "https://control.override" || !st.CurrentLoggedIn || st.CurrentProfileID != "p1" {
		t.Errorf("profile/control fields = %+v", st)
	}
	if len(st.Profiles) != 1 || !st.Profiles[0].Current || st.Profiles[0].Tailnet != "tailnet.example" {
		t.Errorf("Profiles = %+v", st.Profiles)
	}
	if len(st.ExitNodes) != 1 || st.ExitNodes[0].ID != "exit-1" || !st.ExitNodes[0].Current || st.SuggestedExitID != "exit-1" {
		t.Errorf("ExitNodes = %+v suggested=%q", st.ExitNodes, st.SuggestedExitID)
	}
	if st.Prefs == nil || st.Prefs.ExitNodeID != "exit-1" {
		t.Errorf("Prefs = %+v", st.Prefs)
	}

	st, err = b.Status(ctx, false)
	if err != nil {
		t.Fatalf("Status without peers: %v", err)
	}
	if len(st.ExitNodes) != 0 {
		t.Errorf("without peers exit nodes = %+v", st.ExitNodes)
	}
}

func testNodeKeys(t *testing.T, n int) []key.NodePublic {
	t.Helper()
	keys := make([]key.NodePublic, 0, n)
	for i := 0; i < n; i++ {
		keys = append(keys, key.NewNode().Public())
	}
	return keys
}

func TestStatusPeers(t *testing.T) {
	ctx := context.Background()
	keys := testNodeKeys(t, 6)
	direct := &ipnstate.PeerStatus{
		ID:           "peer-direct",
		DNSName:      "alpha.tailnet.example.",
		TailscaleIPs: []netip.Addr{netip.MustParseAddr("100.64.0.10")},
		Online:       true,
		Active:       true,
		CurAddr:      "203.0.113.5:41641",
		Relay:        "nyc",
	}
	relay := &ipnstate.PeerStatus{
		ID:           "peer-relay",
		DNSName:      "bravo.tailnet.example.",
		TailscaleIPs: []netip.Addr{netip.MustParseAddr("100.64.0.11")},
		Online:       true,
		Active:       true,
		Relay:        "sfo",
	}
	peerRelay := &ipnstate.PeerStatus{
		ID:           "peer-bridge",
		HostName:     "charlie-host",
		TailscaleIPs: []netip.Addr{netip.MustParseAddr("100.64.0.12")},
		Online:       true,
		Active:       true,
		PeerRelay:    "198.51.100.2:3478:17",
	}
	idle := &ipnstate.PeerStatus{
		ID:      "peer-idle",
		DNSName: "delta.tailnet.example.",
		Online:  true,
	}
	offline := &ipnstate.PeerStatus{
		ID:       "peer-offline",
		DNSName:  "echo.tailnet.example.",
		Online:   false,
		LastSeen: time.Now().Add(-2 * time.Hour),
	}
	sharee := &ipnstate.PeerStatus{
		ID:         "peer-sharee",
		DNSName:    "foxtrot.tailnet.example.",
		Online:     true,
		ShareeNode: true,
	}
	f := &fakeLocalAPI{
		status: &ipnstate.Status{
			BackendState:   ipn.Running.String(),
			CurrentTailnet: &ipnstate.TailnetStatus{Name: "tailnet", MagicDNSSuffix: "tailnet.example"},
			Peer: map[key.NodePublic]*ipnstate.PeerStatus{
				keys[0]: direct,
				keys[1]: relay,
				keys[2]: peerRelay,
				keys[3]: idle,
				keys[4]: offline,
				keys[5]: sharee,
			},
		},
		prefs: &ipn.Prefs{},
	}
	b := newPortableBackend(f)
	st, err := b.Status(ctx, true)
	if err != nil {
		t.Fatalf("Status: %v", err)
	}
	if len(st.Peers) != 5 {
		t.Fatalf("Peers = %d, want 5 (ShareeNode excluded): %+v", len(st.Peers), st.Peers)
	}
	if st.Peers[0].Name != "alpha" || st.Peers[3].Name != "delta" {
		t.Errorf("online peer ordering = %+v", st.Peers)
	}
	if st.Peers[4].ID != "peer-offline" {
		t.Errorf("offline peer should sort last: %+v", st.Peers)
	}
	got := make(map[string]peerInfo, len(st.Peers))
	for _, p := range st.Peers {
		got[p.ID] = p
	}
	if p := got["peer-direct"]; p.CurAddr != "203.0.113.5:41641" || p.Relay != "nyc" || !p.Active || !p.Online {
		t.Errorf("direct peer = %+v", p)
	}
	if p := got["peer-relay"]; p.Relay != "sfo" || p.CurAddr != "" || p.PeerRelay != "" {
		t.Errorf("relay peer = %+v", p)
	}
	if p := got["peer-bridge"]; p.PeerRelay != "198.51.100.2:3478:17" || p.Name != "charlie-host" {
		t.Errorf("peer-relay peer = %+v (HostName fallback expected)", p)
	}
	if p := got["peer-idle"]; p.Active || p.Online != true {
		t.Errorf("idle peer = %+v", p)
	}
	if p := got["peer-offline"]; p.Online || p.LastSeen.IsZero() {
		t.Errorf("offline peer = %+v", p)
	}
	if _, ok := got["peer-sharee"]; ok {
		t.Errorf("sharee node should be excluded from Peers")
	}

	st, err = b.Status(ctx, false)
	if err != nil {
		t.Fatalf("Status without peers: %v", err)
	}
	if len(st.Peers) != 0 {
		t.Errorf("without peers Peers = %+v", st.Peers)
	}
}

func TestConnectAndSwitchProfile(t *testing.T) {
	ctx := context.Background()
	f := &fakeLocalAPI{prefs: &ipn.Prefs{}}
	b := newPortableBackend(f)
	if err := b.Connect(ctx, true); err != nil {
		t.Fatalf("Connect: %v", err)
	}
	if len(f.editPrefsCalls) != 1 || !f.editPrefsCalls[0].WantRunningSet || !f.editPrefsCalls[0].WantRunning {
		t.Errorf("Connect mask = %+v", f.editPrefsCalls)
	}
	if err := b.SwitchProfile(ctx, "  "); err == nil {
		t.Error("empty profile id succeeded")
	}
	if err := b.SwitchProfile(ctx, " p2 "); err != nil {
		t.Fatalf("SwitchProfile: %v", err)
	}
	if !slices.Equal(f.switchProfileCall, []ipn.ProfileID{"p2"}) {
		t.Errorf("SwitchProfile calls = %v", f.switchProfileCall)
	}
}

func TestDeleteProfile(t *testing.T) {
	ctx := context.Background()
	f := &fakeLocalAPI{curProfile: ipn.LoginProfile{ID: "p1"}}
	b := newPortableBackend(f)
	if err := b.DeleteProfile(ctx, "  "); err == nil {
		t.Error("empty profile id succeeded")
	}
	if err := b.DeleteProfile(ctx, "p1"); err == nil {
		t.Error("deleting current profile succeeded")
	}
	if len(f.deleteProfileCall) != 0 {
		t.Errorf("DeleteProfile calls after rejection = %v", f.deleteProfileCall)
	}
	if err := b.DeleteProfile(ctx, " p2 "); err != nil {
		t.Fatalf("DeleteProfile: %v", err)
	}
	if !slices.Equal(f.deleteProfileCall, []ipn.ProfileID{"p2"}) {
		t.Errorf("DeleteProfile calls = %v", f.deleteProfileCall)
	}

	f2 := &fakeLocalAPI{profileStatusErr: errors.New("status failed")}
	if err := newPortableBackend(f2).DeleteProfile(ctx, "p2"); err == nil {
		t.Error("DeleteProfile succeeded despite ProfileStatus error")
	}

	f3 := &fakeLocalAPI{curProfile: ipn.LoginProfile{ID: "p1"}, deleteProfileErr: errors.New("delete failed")}
	if err := newPortableBackend(f3).DeleteProfile(ctx, "p2"); err == nil {
		t.Error("DeleteProfile succeeded despite backend error")
	}
}
