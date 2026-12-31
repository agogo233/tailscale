// Copyright (c) Tailscale Inc & contributors
// SPDX-License-Identifier: BSD-3-Clause

//go:build windows

package main

import (
	"context"
	"fmt"
	"log"
	"net/netip"
	"net/url"
	"os/user"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode"

	"golang.org/x/sys/windows"
	"tailscale.com/client/local"
	"tailscale.com/client/tailscale/apitype"
	"tailscale.com/ipn"
	"tailscale.com/ipn/ipnstate"
	"tailscale.com/net/netutil"
	"tailscale.com/net/tsaddr"
	"tailscale.com/tailcfg"
	"tailscale.com/tailcfg/nodecap"
	"tailscale.com/types/views"
	"tailscale.com/util/dnsname"
)

type localAPI interface {
	Status(ctx context.Context) (*ipnstate.Status, error)
	StatusWithoutPeers(ctx context.Context) (*ipnstate.Status, error)
	GetPrefs(ctx context.Context) (*ipn.Prefs, error)
	EditPrefs(ctx context.Context, mp *ipn.MaskedPrefs) (*ipn.Prefs, error)
	ProfileStatus(ctx context.Context) (ipn.LoginProfile, []ipn.LoginProfile, error)
	SwitchProfile(ctx context.Context, id ipn.ProfileID) error
	DeleteProfile(ctx context.Context, id ipn.ProfileID) error
	SwitchToEmptyProfile(ctx context.Context) error
	Start(ctx context.Context, opts ipn.Options) error
	StartLoginInteractive(ctx context.Context) error
	SuggestExitNode(ctx context.Context) (apitype.ExitNodeSuggestionResponse, error)
}

type appController interface {
	Status(ctx context.Context, peers bool) (*statusResponse, error)
	Connect(ctx context.Context, wantRunning bool) error
	SwitchProfile(ctx context.Context, id string) error
	DeleteProfile(ctx context.Context, id string) error
	Login(ctx context.Context, controlURL, authKey string) error
	Relogin(ctx context.Context, authKey string) error
	SavePrefs(ctx context.Context, req prefsRequest) (*prefsInfo, error)
}

type portableBackend struct {
	lc       localAPI
	mutateMu sync.Mutex
}

func newPortableBackend(lc localAPI) *portableBackend {
	return &portableBackend{lc: lc}
}

var _ appController = (*portableBackend)(nil)

func newBackendFromClient(lc *local.Client) *portableBackend {
	return newPortableBackend(lc)
}

type profileInfo struct {
	ID            string `json:"id"`
	Name          string `json:"name"`
	Tailnet       string `json:"tailnet"`
	LoginName     string `json:"loginName"`
	DisplayName   string `json:"displayName"`
	ProfilePicURL string `json:"profilePicUrl,omitempty"`
	ControlURL    string `json:"controlURL,omitempty"`
	Current       bool   `json:"current"`
	LoggedIn      bool   `json:"loggedIn"`
}

type prefsInfo struct {
	AcceptRoutes           bool     `json:"acceptRoutes"`
	AcceptDNS              bool     `json:"acceptDNS"`
	ExitNodeID             string   `json:"exitNodeID"`
	ExitNodeIP             string   `json:"exitNodeIP,omitempty"`
	AutoExitNode           string   `json:"autoExitNode,omitempty"`
	ExitNodeAllowLANAccess bool     `json:"exitNodeAllowLANAccess"`
	AdvertiseExitNode      bool     `json:"advertiseExitNode"`
	AdvertiseRoutes        []string `json:"advertiseRoutes"`
	RunSSH                 bool     `json:"runSSH"`
	ShieldsUp              bool     `json:"shieldsUp"`
	Hostname               string   `json:"hostname"`
}

type exitNodeInfo struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	DNSName string `json:"dnsName,omitempty"`
	Online  bool   `json:"online"`
	Current bool   `json:"current"`
}

type peerInfo struct {
	ID           string    `json:"id"`
	Name         string    `json:"name"`
	TailscaleIPs []string  `json:"tailscaleIPs,omitempty"`
	Online       bool      `json:"online"`
	Active       bool      `json:"active"`
	Relay        string    `json:"relay,omitempty"`
	PeerRelay    string    `json:"peerRelay,omitempty"`
	CurAddr      string    `json:"curAddr,omitempty"`
	LastSeen     time.Time `json:"lastSeen"`
}

type statusResponse struct {
	BackendState       string         `json:"backendState"`
	HaveNodeKey        bool           `json:"haveNodeKey"`
	AuthURL            string         `json:"authURL,omitempty"`
	Health             []string       `json:"health,omitempty"`
	Version            string         `json:"version,omitempty"`
	HostName           string         `json:"hostName,omitempty"`
	TailscaleIPs       []string       `json:"tailscaleIPs,omitempty"`
	Tailnet            string         `json:"tailnet,omitempty"`
	ControlURL         string         `json:"controlURL,omitempty"`
	CurrentProfileID   string         `json:"currentProfileID"`
	CurrentProfileName string         `json:"currentProfileName,omitempty"`
	CurrentLoggedIn    bool           `json:"currentLoggedIn"`
	Profiles           []profileInfo  `json:"profiles"`
	Prefs              *prefsInfo     `json:"prefs,omitempty"`
	ExitNodes          []exitNodeInfo `json:"exitNodes,omitempty"`
	Peers              []peerInfo     `json:"peers,omitempty"`
	SuggestedExitID    string         `json:"suggestedExitNodeID,omitempty"`
	SuggestedExitName  string         `json:"suggestedExitNodeName,omitempty"`
	CurrentSID         string         `json:"currentSID"`
	IsAdmin            bool           `json:"isAdmin"`
}

func (b *portableBackend) Status(ctx context.Context, usePeers bool) (*statusResponse, error) {
	var (
		st  *ipnstate.Status
		err error
	)
	if usePeers {
		st, err = b.lc.Status(ctx)
	} else {
		st, err = b.lc.StatusWithoutPeers(ctx)
	}
	if err != nil {
		return nil, fmt.Errorf("failed to get Tailscale status: %w", err)
	}
	prefs, err := b.lc.GetPrefs(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to get preferences: %w", err)
	}
	cur, all, err := b.lc.ProfileStatus(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to get profiles: %w", err)
	}

	resp := &statusResponse{
		BackendState:       st.BackendState,
		HaveNodeKey:        st.HaveNodeKey,
		AuthURL:            st.AuthURL,
		Health:             append([]string(nil), st.Health...),
		Version:            st.Version,
		ControlURL:         effectiveControlURL(prefs),
		CurrentProfileID:   string(cur.ID),
		CurrentProfileName: cur.Name,
		CurrentLoggedIn:    cur.ID != "" && cur.UserProfile.LoginName != "",
		Profiles:           make([]profileInfo, 0, len(all)),
		Prefs:              prefsInfoFromPrefs(prefs),
		ExitNodes:          make([]exitNodeInfo, 0),
		CurrentSID:         currentUserSID(),
		IsAdmin:            currentIsElevated(),
	}
	if resp.CurrentProfileName == "" {
		resp.CurrentProfileName = cur.UserProfile.LoginName
	}
	if st.Self != nil {
		resp.HostName = st.Self.HostName
		for _, ip := range st.Self.TailscaleIPs {
			resp.TailscaleIPs = append(resp.TailscaleIPs, ip.String())
		}
	}
	if st.CurrentTailnet != nil {
		resp.Tailnet = st.CurrentTailnet.Name
	}
	for _, p := range all {
		resp.Profiles = append(resp.Profiles, profileInfoFromLoginProfile(p, resp.CurrentProfileID))
	}
	if usePeers {
		resp.ExitNodes, resp.SuggestedExitID, resp.SuggestedExitName = b.exitNodes(ctx, st, prefs.ExitNodeID)
		resp.Peers = b.peers(st)
	}
	return resp, nil
}

func effectiveControlURL(prefs *ipn.Prefs) string {
	if prefs == nil {
		return ""
	}
	if prefs.ControlURL != "" {
		return prefs.ControlURL
	}
	return ipn.DefaultControlURL
}

func currentUserSID() string {
	u, err := user.Current()
	if err != nil {
		return ""
	}
	return u.Uid
}

func currentIsElevated() bool {
	return windows.GetCurrentProcessToken().IsElevated()
}

func profileInfoFromLoginProfile(p ipn.LoginProfile, currentID string) profileInfo {
	tailnet := p.NetworkProfile.DisplayNameOrDefault()
	if tailnet == "" {
		tailnet = p.NetworkProfile.DomainName
	}
	return profileInfo{
		ID:            string(p.ID),
		Name:          p.Name,
		Tailnet:       tailnet,
		LoginName:     p.UserProfile.LoginName,
		DisplayName:   p.UserProfile.DisplayName,
		ProfilePicURL: p.UserProfile.ProfilePicURL,
		ControlURL:    p.ControlURL,
		Current:       currentID != "" && string(p.ID) == currentID,
		LoggedIn:      p.ID != "" && p.UserProfile.LoginName != "",
	}
}

func prefsInfoFromPrefs(p *ipn.Prefs) *prefsInfo {
	if p == nil {
		return nil
	}
	routes := make([]string, 0)
	for _, r := range tsaddr.WithoutExitRoutes(views.SliceOf(p.AdvertiseRoutes)).All() {
		routes = append(routes, r.String())
	}
	exitNodeIP := ""
	if p.ExitNodeIP.IsValid() {
		exitNodeIP = p.ExitNodeIP.String()
	}
	return &prefsInfo{
		AcceptRoutes:           p.RouteAll,
		AcceptDNS:              p.CorpDNS,
		ExitNodeID:             string(p.ExitNodeID),
		ExitNodeIP:             exitNodeIP,
		AutoExitNode:           string(p.AutoExitNode),
		ExitNodeAllowLANAccess: p.ExitNodeAllowLANAccess,
		AdvertiseExitNode:      p.AdvertisesExitNode(),
		AdvertiseRoutes:        routes,
		RunSSH:                 p.RunSSH,
		ShieldsUp:              p.ShieldsUp,
		Hostname:               p.Hostname,
	}
}

func (b *portableBackend) exitNodes(ctx context.Context, st *ipnstate.Status, currentID tailcfg.StableNodeID) ([]exitNodeInfo, string, string) {
	nodes := make([]exitNodeInfo, 0)
	foundCurrent := false
	if st != nil {
		for _, ps := range st.Peer {
			if !ps.ExitNodeOption {
				continue
			}
			name := ps.HostName
			if name == "" && ps.DNSName != "" {
				name = strings.Split(strings.TrimSuffix(ps.DNSName, "."), ".")[0]
			}
			if name == "" {
				name = string(ps.ID)
			}
			isCurrent := ps.ExitNode || (currentID != "" && ps.ID == currentID)
			if isCurrent {
				foundCurrent = true
			}
			nodes = append(nodes, exitNodeInfo{
				ID:      string(ps.ID),
				Name:    name,
				DNSName: strings.TrimSuffix(ps.DNSName, "."),
				Online:  ps.Online,
				Current: isCurrent,
			})
		}
		sort.SliceStable(nodes, func(i, j int) bool {
			if nodes[i].Online != nodes[j].Online {
				return nodes[i].Online
			}
			a := strings.ToLower(nodes[i].Name)
			b := strings.ToLower(nodes[j].Name)
			if a != b {
				return a < b
			}
			return nodes[i].ID < nodes[j].ID
		})
	}
	if currentID != "" && !foundCurrent {
		nodes = append(nodes, exitNodeInfo{
			ID:      string(currentID),
			Name:    "current exit node",
			Online:  st != nil && st.ExitNodeStatus != nil && st.ExitNodeStatus.Online,
			Current: true,
		})
	}

	var suggestedID, suggestedName string
	if st != nil && st.Self != nil && st.Self.CapMap.Contains(nodecap.SuggestExitNodeUI) {
		if sugg, err := b.lc.SuggestExitNode(ctx); err == nil && sugg.ID != "" {
			suggestedID = string(sugg.ID)
			suggestedName = sugg.Name
			if suggestedName == "" {
				suggestedName = suggestedID
			}
		}
	}
	return nodes, suggestedID, suggestedName
}

func (b *portableBackend) peers(st *ipnstate.Status) []peerInfo {
	if st == nil {
		return nil
	}
	peers := make([]peerInfo, 0, len(st.Peer))
	for _, ps := range st.Peer {
		if ps == nil || ps.ShareeNode {
			continue
		}
		peers = append(peers, peerInfoFromStatus(ps, st))
	}
	sort.SliceStable(peers, func(i, j int) bool {
		if peers[i].Online != peers[j].Online {
			return peers[i].Online
		}
		a := strings.ToLower(peers[i].Name)
		b := strings.ToLower(peers[j].Name)
		if a != b {
			return a < b
		}
		return peers[i].ID < peers[j].ID
	})
	return peers
}

func peerInfoFromStatus(ps *ipnstate.PeerStatus, st *ipnstate.Status) peerInfo {
	suffix := ""
	if st.CurrentTailnet != nil {
		suffix = st.CurrentTailnet.MagicDNSSuffix
	}
	name := dnsname.TrimSuffix(ps.DNSName, suffix)
	if name == "" {
		name = ps.HostName
	}
	if name == "" {
		name = string(ps.ID)
	}
	ips := make([]string, 0, len(ps.TailscaleIPs))
	for _, ip := range ps.TailscaleIPs {
		ips = append(ips, ip.String())
	}
	return peerInfo{
		ID:           string(ps.ID),
		Name:         name,
		TailscaleIPs: ips,
		Online:       ps.Online,
		Active:       ps.Active,
		Relay:        ps.Relay,
		PeerRelay:    ps.PeerRelay,
		CurAddr:      ps.CurAddr,
		LastSeen:     ps.LastSeen,
	}
}

func (b *portableBackend) Connect(ctx context.Context, wantRunning bool) error {
	b.mutateMu.Lock()
	defer b.mutateMu.Unlock()
	_, err := b.lc.EditPrefs(ctx, &ipn.MaskedPrefs{
		Prefs:          ipn.Prefs{WantRunning: wantRunning},
		WantRunningSet: true,
	})
	if err != nil {
		return err
	}
	return nil
}

func (b *portableBackend) SwitchProfile(ctx context.Context, id string) error {
	id = strings.TrimSpace(id)
	if id == "" {
		return fmt.Errorf("profile id is required")
	}
	b.mutateMu.Lock()
	defer b.mutateMu.Unlock()
	return b.lc.SwitchProfile(ctx, ipn.ProfileID(id))
}

func (b *portableBackend) DeleteProfile(ctx context.Context, id string) error {
	id = strings.TrimSpace(id)
	if id == "" {
		return fmt.Errorf("profile id is required")
	}
	b.mutateMu.Lock()
	defer b.mutateMu.Unlock()
	cur, _, err := b.lc.ProfileStatus(ctx)
	if err != nil {
		return fmt.Errorf("failed to get current profile: %w", err)
	}
	if string(cur.ID) == id {
		return fmt.Errorf("cannot delete the current profile; switch to another profile first")
	}
	if err := b.lc.DeleteProfile(ctx, ipn.ProfileID(id)); err != nil {
		return fmt.Errorf("failed to delete profile: %w", err)
	}
	return nil
}

func validateControlURL(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	raw = strings.TrimRight(raw, "/")
	if raw == "" {
		return "", nil
	}
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return "", fmt.Errorf("invalid control server URL (expected http:// or https:// URL)")
	}
	return raw, nil
}

func (b *portableBackend) Login(ctx context.Context, controlURL, authKey string) error {
	controlURL, err := validateControlURL(controlURL)
	if err != nil {
		return err
	}
	authKey = strings.TrimSpace(authKey)

	b.mutateMu.Lock()
	defer b.mutateMu.Unlock()

	prevProfileID := ""
	if prevCur, _, err := b.lc.ProfileStatus(ctx); err == nil {
		prevProfileID = string(prevCur.ID)
	}
	rollback := func() {
		if prevProfileID == "" {
			return
		}
		rctx, rcancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer rcancel()
		if err := b.lc.SwitchProfile(rctx, ipn.ProfileID(prevProfileID)); err != nil {
			log.Printf("portable-tray: rollback to profile %s failed: %v", prevProfileID, err)
		}
	}

	if err := b.lc.SwitchToEmptyProfile(ctx); err != nil {
		return fmt.Errorf("failed to create new profile: %w", err)
	}
	st, stErr := b.lc.StatusWithoutPeers(ctx)
	prefs, err := b.lc.GetPrefs(ctx)
	if err != nil {
		rollback()
		return fmt.Errorf("failed to load new profile preferences: %w", err)
	}
	prefs.WantRunning = true
	prefs.LoggedOut = false
	if controlURL != "" {
		prefs.ControlURL = controlURL
	} else if prefs.ControlURL == "" {
		prefs.ControlURL = ipn.DefaultControlURL
	}
	if err := b.lc.Start(ctx, ipn.Options{AuthKey: authKey, UpdatePrefs: prefs}); err != nil {
		rollback()
		return fmt.Errorf("failed to start login: %w", err)
	}
	// Start only stores the auth key in the new control client; the
	// registration request is sent once a login is actually initiated.
	// Without StartLoginInteractive a node without a node key never
	// registers, with or without an auth key. This mirrors
	// cmd/tailscale/cli/up.go, which calls StartLoginInteractive for
	// !st.HaveNodeKey even when an auth key was provided.
	if stErr != nil || st == nil || !st.HaveNodeKey {
		if err := b.lc.StartLoginInteractive(ctx); err != nil {
			rollback()
			return fmt.Errorf("login start succeeded but requesting login failed: %w", err)
		}
	}
	return nil
}

func (b *portableBackend) Relogin(ctx context.Context, authKey string) error {
	authKey = strings.TrimSpace(authKey)

	b.mutateMu.Lock()
	defer b.mutateMu.Unlock()

	cur, _, err := b.lc.ProfileStatus(ctx)
	if err != nil {
		return fmt.Errorf("failed to get current profile: %w", err)
	}
	if cur.ID == "" || cur.UserProfile.LoginName == "" {
		return fmt.Errorf("current profile is not logged in; use the add/login form")
	}
	st, err := b.lc.StatusWithoutPeers(ctx)
	if err != nil {
		return fmt.Errorf("failed to get Tailscale status: %w", err)
	}
	if st.BackendState != ipn.Running.String() {
		prefs, err := b.lc.GetPrefs(ctx)
		if err != nil {
			return fmt.Errorf("failed to get preferences: %w", err)
		}
		prefs.WantRunning = true
		prefs.LoggedOut = false
		if err := b.lc.Start(ctx, ipn.Options{AuthKey: authKey, UpdatePrefs: prefs}); err != nil {
			return fmt.Errorf("failed to start login: %w", err)
		}
	}
	// An auth key makes the re-registration machine-to-machine; only the
	// key-less case needs an interactive login.
	if authKey == "" {
		if err := b.lc.StartLoginInteractive(ctx); err != nil {
			return fmt.Errorf("failed to request interactive login: %w", err)
		}
	}
	return nil
}

type prefsRequest struct {
	AcceptRoutes           *bool   `json:"acceptRoutes"`
	AcceptDNS              *bool   `json:"acceptDNS"`
	ExitNodeID             *string `json:"exitNodeID"`
	ExitNodeAllowLANAccess *bool   `json:"exitNodeAllowLANAccess"`
	AdvertiseExitNode      *bool   `json:"advertiseExitNode"`
	AdvertiseRoutes        *string `json:"advertiseRoutes"`
	RunSSH                 *bool   `json:"runSSH"`
	ShieldsUp              *bool   `json:"shieldsUp"`
	Hostname               *string `json:"hostname"`
}

func parseRouteList(s string) ([]string, error) {
	parts := strings.FieldsFunc(s, func(r rune) bool {
		return r == ',' || unicode.IsSpace(r)
	})
	out := make([]string, 0, len(parts))
	seen := make(map[string]bool)
	for _, raw := range parts {
		tok := strings.TrimSpace(raw)
		if tok == "" {
			continue
		}
		p, err := netip.ParsePrefix(tok)
		if err != nil {
			return nil, fmt.Errorf("%q is not a valid CIDR prefix", tok)
		}
		if p == tsaddr.AllIPv4() || p == tsaddr.AllIPv6() {
			return nil, fmt.Errorf("use the advertise exit node option instead of route %s", tok)
		}
		if p != p.Masked() {
			return nil, fmt.Errorf("%s has non-address bits set; expected %s", p, p.Masked())
		}
		key := p.String()
		if !seen[key] {
			seen[key] = true
			out = append(out, key)
		}
	}
	return out, nil
}

func (b *portableBackend) SavePrefs(ctx context.Context, req prefsRequest) (*prefsInfo, error) {
	if req.AcceptRoutes == nil && req.AcceptDNS == nil && req.ExitNodeID == nil &&
		req.ExitNodeAllowLANAccess == nil && req.AdvertiseExitNode == nil &&
		req.AdvertiseRoutes == nil && req.RunSSH == nil && req.ShieldsUp == nil && req.Hostname == nil {
		return nil, fmt.Errorf("no settings provided")
	}

	b.mutateMu.Lock()
	defer b.mutateMu.Unlock()

	curPrefs, err := b.lc.GetPrefs(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to get current preferences: %w", err)
	}

	var mp ipn.MaskedPrefs
	if req.AcceptRoutes != nil && *req.AcceptRoutes != curPrefs.RouteAll {
		mp.RouteAll = *req.AcceptRoutes
		mp.RouteAllSet = true
	}
	if req.AcceptDNS != nil && *req.AcceptDNS != curPrefs.CorpDNS {
		mp.CorpDNS = *req.AcceptDNS
		mp.CorpDNSSet = true
	}
	if req.ExitNodeAllowLANAccess != nil && *req.ExitNodeAllowLANAccess != curPrefs.ExitNodeAllowLANAccess {
		mp.ExitNodeAllowLANAccess = *req.ExitNodeAllowLANAccess
		mp.ExitNodeAllowLANAccessSet = true
	}
	if req.Hostname != nil {
		h := strings.TrimSpace(*req.Hostname)
		if h != curPrefs.Hostname {
			if h != "" {
				if err := dnsname.ValidHostname(h); err != nil {
					return nil, fmt.Errorf("invalid hostname %q: %w", h, err)
				}
			}
			mp.Hostname = h
			mp.HostnameSet = true
		}
	}
	if req.RunSSH != nil && *req.RunSSH != curPrefs.RunSSH {
		mp.RunSSH = *req.RunSSH
		mp.RunSSHSet = true
	}
	if req.ShieldsUp != nil && *req.ShieldsUp != curPrefs.ShieldsUp {
		mp.ShieldsUp = *req.ShieldsUp
		mp.ShieldsUpSet = true
	}

	wantAdvertiseExit := curPrefs.AdvertisesExitNode()
	if req.AdvertiseExitNode != nil {
		wantAdvertiseExit = *req.AdvertiseExitNode
	}
	usesExit := curPrefs.ExitNodeID != "" || curPrefs.ExitNodeIP.IsValid() || curPrefs.AutoExitNode != ""
	if req.ExitNodeID != nil {
		id := strings.TrimSpace(*req.ExitNodeID)
		curID := string(curPrefs.ExitNodeID)
		if id != curID || curPrefs.ExitNodeIP.IsValid() || (id == "" && curPrefs.AutoExitNode != "") {
			mp.ExitNodeID = tailcfg.StableNodeID(id)
			mp.ExitNodeIDSet = true
			mp.ExitNodeIP = netip.Addr{}
			mp.ExitNodeIPSet = true
		}
		usesExit = id != ""
	}
	if (req.ExitNodeID != nil || req.AdvertiseExitNode != nil || req.AdvertiseRoutes != nil) && usesExit && wantAdvertiseExit {
		return nil, fmt.Errorf("cannot use an exit node and advertise this device as an exit node at the same time")
	}
	if req.AdvertiseRoutes != nil || req.AdvertiseExitNode != nil {
		var routeTokens []string
		if req.AdvertiseRoutes != nil {
			tokens, err := parseRouteList(*req.AdvertiseRoutes)
			if err != nil {
				return nil, err
			}
			routeTokens = tokens
		} else {
			for _, route := range tsaddr.WithoutExitRoutes(views.SliceOf(curPrefs.AdvertiseRoutes)).All() {
				routeTokens = append(routeTokens, route.String())
			}
		}
		routes, err := netutil.CalcAdvertiseRoutes(strings.Join(routeTokens, ","), wantAdvertiseExit)
		if err != nil {
			return nil, fmt.Errorf("invalid advertised routes: %w", err)
		}
		if !slices.Equal(routes, curPrefs.AdvertiseRoutes) {
			mp.AdvertiseRoutes = routes
			mp.AdvertiseRoutesSet = true
		}
	}

	if mp.IsEmpty() {
		return prefsInfoFromPrefs(curPrefs), nil
	}

	newPrefs, err := b.lc.EditPrefs(ctx, &mp)
	if err != nil {
		return nil, err
	}
	return prefsInfoFromPrefs(newPrefs), nil
}
