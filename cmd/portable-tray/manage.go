// Copyright (c) Tailscale Inc & contributors
// SPDX-License-Identifier: BSD-3-Clause

//go:build windows

package main

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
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
	"tailscale.com/ipn"
	"tailscale.com/ipn/ipnstate"
	"tailscale.com/net/netutil"
	"tailscale.com/net/tsaddr"
	"tailscale.com/tailcfg"
	"tailscale.com/tailcfg/nodecap"
	"tailscale.com/types/views"
	"tailscale.com/util/dnsname"
)

//go:embed manage.html
var managePageHTML []byte

const manageTokenPlaceholder = "__MANAGE_TOKEN__"

type manage struct {
	lc    *local.Client
	port  string
	token string

	mutateMu sync.Mutex
}

func newManage(lc *local.Client, port string) (*manage, error) {
	var b [32]byte
	if _, err := rand.Read(b[:]); err != nil {
		return nil, fmt.Errorf("generate manage token: %w", err)
	}
	return &manage{
		lc:    lc,
		port:  port,
		token: hex.EncodeToString(b[:]),
	}, nil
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
	SuggestedExitID    string         `json:"suggestedExitNodeID,omitempty"`
	SuggestedExitName  string         `json:"suggestedExitNodeName,omitempty"`
	CurrentSID         string         `json:"currentSID"`
	IsAdmin            bool           `json:"isAdmin"`
}

func (m *manage) setSecurityHeaders(w http.ResponseWriter) {
	h := w.Header()
	h.Set("Cache-Control", "no-store")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("X-Frame-Options", "DENY")
	h.Set("Referrer-Policy", "no-referrer")
	h.Set("Content-Security-Policy", "default-src 'self'; img-src 'self' data: https: http:; style-src 'unsafe-inline'; script-src 'unsafe-inline'; connect-src 'self'; base-uri 'none'; frame-ancestors 'none'")
}

func (m *manage) checkLocalRequest(w http.ResponseWriter, r *http.Request) bool {
	remoteHost, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		http.Error(w, "forbidden", http.StatusForbidden)
		return false
	}
	ip := net.ParseIP(remoteHost)
	if ip == nil || !ip.IsLoopback() {
		http.Error(w, "forbidden", http.StatusForbidden)
		return false
	}
	if !m.allowedHost(r.Host) {
		http.Error(w, "forbidden host", http.StatusForbidden)
		return false
	}
	if origin := r.Header.Get("Origin"); origin != "" {
		u, err := url.Parse(origin)
		if err != nil || u.Scheme != "http" || !sameHTTPHost(u.Host, r.Host) {
			http.Error(w, "forbidden origin", http.StatusForbidden)
			return false
		}
	}
	if sfs := r.Header.Get("Sec-Fetch-Site"); sfs != "" && sfs != "same-origin" && sfs != "none" {
		http.Error(w, "forbidden", http.StatusForbidden)
		return false
	}
	return true
}

func sameHTTPHost(a, b string) bool {
	return strings.EqualFold(strings.TrimSuffix(a, ":80"), strings.TrimSuffix(b, ":80"))
}

func (m *manage) allowedHost(hostPort string) bool {
	host, port, err := net.SplitHostPort(hostPort)
	if err != nil {
		if m.port != "80" {
			return false
		}
		host = strings.Trim(hostPort, "[]")
		port = "80"
	}
	if port != m.port {
		return false
	}
	switch strings.ToLower(host) {
	case "localhost", "127.0.0.1", "::1":
		return true
	}
	return false
}

func (m *manage) checkToken(w http.ResponseWriter, r *http.Request) bool {
	got := r.Header.Get("X-Portable-Token")
	if len(got) != len(m.token) || subtle.ConstantTimeCompare([]byte(got), []byte(m.token)) != 1 {
		http.Error(w, "forbidden", http.StatusForbidden)
		return false
	}
	return true
}

func (m *manage) handlePage(w http.ResponseWriter, r *http.Request) {
	m.setSecurityHeaders(w)
	if !m.checkLocalRequest(w, r) {
		return
	}
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	page := strings.Replace(string(managePageHTML), manageTokenPlaceholder, m.token, 1)
	w.Write([]byte(page))
}

func (m *manage) handleManageTrailing(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path == "/manage/" {
		m.setSecurityHeaders(w)
		if !m.checkLocalRequest(w, r) {
			return
		}
		http.Redirect(w, r, "/manage", http.StatusMovedPermanently)
		return
	}
	http.NotFound(w, r)
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(v)
}

func writeError(w http.ResponseWriter, status int, format string, args ...any) {
	writeJSON(w, status, map[string]string{"error": fmt.Sprintf(format, args...)})
}

func (m *manage) handleAPI(w http.ResponseWriter, r *http.Request) {
	m.setSecurityHeaders(w)
	if !m.checkLocalRequest(w, r) {
		return
	}
	if !m.checkToken(w, r) {
		return
	}
	path := strings.TrimPrefix(r.URL.Path, "/manage/api/")
	switch path {
	case "status":
		if r.Method != http.MethodGet {
			writeError(w, http.StatusMethodNotAllowed, "method not allowed")
			return
		}
		m.handleStatus(w, r)
	case "connect":
		if r.Method != http.MethodPost {
			writeError(w, http.StatusMethodNotAllowed, "method not allowed")
			return
		}
		m.handleConnect(w, r)
	case "profile/switch":
		if r.Method != http.MethodPost {
			writeError(w, http.StatusMethodNotAllowed, "method not allowed")
			return
		}
		m.handleSwitchProfile(w, r)
	case "login":
		if r.Method != http.MethodPost {
			writeError(w, http.StatusMethodNotAllowed, "method not allowed")
			return
		}
		m.handleLogin(w, r)
	case "relogin":
		if r.Method != http.MethodPost {
			writeError(w, http.StatusMethodNotAllowed, "method not allowed")
			return
		}
		m.handleRelogin(w, r)
	case "prefs":
		if r.Method != http.MethodPost {
			writeError(w, http.StatusMethodNotAllowed, "method not allowed")
			return
		}
		m.handlePrefs(w, r)
	default:
		writeError(w, http.StatusNotFound, "unknown endpoint")
	}
}

func decodeJSONBody(w http.ResponseWriter, r *http.Request, dst any) bool {
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON request: %v", err)
		return false
	}
	var trailing any
	if err := dec.Decode(&trailing); err != io.EOF {
		writeError(w, http.StatusBadRequest, "invalid JSON request: unexpected trailing data")
		return false
	}
	return true
}

func apiContext(r *http.Request) (context.Context, context.CancelFunc) {
	return context.WithTimeout(r.Context(), 20*time.Second)
}

func (m *manage) handleStatus(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := apiContext(r)
	defer cancel()

	usePeers := r.URL.Query().Get("peers") == "1" || r.URL.Query().Get("peers") == "true"
	var (
		st  *ipnstate.Status
		err error
	)
	if usePeers {
		st, err = m.lc.Status(ctx)
	} else {
		st, err = m.lc.StatusWithoutPeers(ctx)
	}
	if err != nil {
		writeError(w, http.StatusServiceUnavailable, "failed to get Tailscale status: %v", err)
		return
	}
	prefs, err := m.lc.GetPrefs(ctx)
	if err != nil {
		writeError(w, http.StatusServiceUnavailable, "failed to get preferences: %v", err)
		return
	}
	cur, all, err := m.lc.ProfileStatus(ctx)
	if err != nil {
		writeError(w, http.StatusServiceUnavailable, "failed to get profiles: %v", err)
		return
	}

	resp := statusResponse{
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
		resp.ExitNodes, resp.SuggestedExitID, resp.SuggestedExitName = m.exitNodes(ctx, st, prefs.ExitNodeID)
	}
	writeJSON(w, http.StatusOK, resp)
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

func (m *manage) exitNodes(ctx context.Context, st *ipnstate.Status, currentID tailcfg.StableNodeID) ([]exitNodeInfo, string, string) {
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
		sort.Slice(nodes, func(i, j int) bool {
			if nodes[i].Online != nodes[j].Online {
				return nodes[i].Online
			}
			return strings.ToLower(nodes[i].Name) < strings.ToLower(nodes[j].Name)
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
		if sugg, err := m.lc.SuggestExitNode(ctx); err == nil && sugg.ID != "" {
			suggestedID = string(sugg.ID)
			suggestedName = sugg.Name
			if suggestedName == "" {
				suggestedName = suggestedID
			}
		}
	}
	return nodes, suggestedID, suggestedName
}

type connectRequest struct {
	WantRunning *bool `json:"wantRunning"`
}

func (m *manage) handleConnect(w http.ResponseWriter, r *http.Request) {
	var req connectRequest
	if !decodeJSONBody(w, r, &req) {
		return
	}
	if req.WantRunning == nil {
		writeError(w, http.StatusBadRequest, "wantRunning is required")
		return
	}
	m.mutateMu.Lock()
	defer m.mutateMu.Unlock()
	ctx, cancel := apiContext(r)
	defer cancel()
	_, err := m.lc.EditPrefs(ctx, &ipn.MaskedPrefs{
		Prefs:          ipn.Prefs{WantRunning: *req.WantRunning},
		WantRunningSet: true,
	})
	if err != nil {
		writeError(w, http.StatusBadRequest, "%v", err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

type switchProfileRequest struct {
	ID string `json:"id"`
}

func (m *manage) handleSwitchProfile(w http.ResponseWriter, r *http.Request) {
	var req switchProfileRequest
	if !decodeJSONBody(w, r, &req) {
		return
	}
	req.ID = strings.TrimSpace(req.ID)
	if req.ID == "" {
		writeError(w, http.StatusBadRequest, "profile id is required")
		return
	}
	m.mutateMu.Lock()
	defer m.mutateMu.Unlock()
	ctx, cancel := apiContext(r)
	defer cancel()
	if err := m.lc.SwitchProfile(ctx, ipn.ProfileID(req.ID)); err != nil {
		writeError(w, http.StatusBadRequest, "%v", err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

type loginRequest struct {
	ControlURL string `json:"controlURL"`
	AuthKey    string `json:"authKey"`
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

func (m *manage) handleLogin(w http.ResponseWriter, r *http.Request) {
	var req loginRequest
	if !decodeJSONBody(w, r, &req) {
		return
	}
	controlURL, err := validateControlURL(req.ControlURL)
	if err != nil {
		writeError(w, http.StatusBadRequest, "%v", err)
		return
	}
	authKey := strings.TrimSpace(req.AuthKey)

	m.mutateMu.Lock()
	defer m.mutateMu.Unlock()
	ctx, cancel := apiContext(r)
	defer cancel()

	prevProfileID := ""
	if prevCur, _, err := m.lc.ProfileStatus(ctx); err == nil {
		prevProfileID = string(prevCur.ID)
	}
	rollback := func() {
		if prevProfileID == "" {
			return
		}
		rctx, rcancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer rcancel()
		if err := m.lc.SwitchProfile(rctx, ipn.ProfileID(prevProfileID)); err != nil {
			log.Printf("manage: rollback to profile %s failed: %v", prevProfileID, err)
		}
	}

	if err := m.lc.SwitchToEmptyProfile(ctx); err != nil {
		writeError(w, http.StatusBadRequest, "failed to create new profile: %v", err)
		return
	}
	st, stErr := m.lc.StatusWithoutPeers(ctx)
	prefs, err := m.lc.GetPrefs(ctx)
	if err != nil {
		rollback()
		writeError(w, http.StatusBadGateway, "failed to load new profile preferences: %v", err)
		return
	}
	prefs.WantRunning = true
	prefs.LoggedOut = false
	if controlURL != "" {
		prefs.ControlURL = controlURL
	} else if prefs.ControlURL == "" {
		prefs.ControlURL = ipn.DefaultControlURL
	}
	if err := m.lc.CheckPrefs(ctx, prefs); err != nil {
		rollback()
		writeError(w, http.StatusBadRequest, "%v", err)
		return
	}
	if err := m.lc.Start(ctx, ipn.Options{AuthKey: authKey, UpdatePrefs: prefs}); err != nil {
		rollback()
		writeError(w, http.StatusBadRequest, "failed to start login: %v", err)
		return
	}
	if stErr != nil || st == nil || !st.HaveNodeKey {
		if err := m.lc.StartLoginInteractive(ctx); err != nil {
			rollback()
			writeError(w, http.StatusInternalServerError, "login start succeeded but requesting interactive auth URL failed: %v", err)
			return
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

type reloginRequest struct {
	AuthKey string `json:"authKey"`
}

func (m *manage) handleRelogin(w http.ResponseWriter, r *http.Request) {
	var req reloginRequest
	if !decodeJSONBody(w, r, &req) {
		return
	}
	authKey := strings.TrimSpace(req.AuthKey)

	m.mutateMu.Lock()
	defer m.mutateMu.Unlock()
	ctx, cancel := apiContext(r)
	defer cancel()

	cur, _, err := m.lc.ProfileStatus(ctx)
	if err != nil {
		writeError(w, http.StatusServiceUnavailable, "failed to get current profile: %v", err)
		return
	}
	if cur.ID == "" || cur.UserProfile.LoginName == "" {
		writeError(w, http.StatusBadRequest, "current profile is not logged in; use the add/login form")
		return
	}
	st, err := m.lc.StatusWithoutPeers(ctx)
	if err != nil {
		writeError(w, http.StatusServiceUnavailable, "failed to get Tailscale status: %v", err)
		return
	}
	if st.BackendState != ipn.Running.String() {
		prefs, err := m.lc.GetPrefs(ctx)
		if err != nil {
			writeError(w, http.StatusServiceUnavailable, "failed to get preferences: %v", err)
			return
		}
		prefs.WantRunning = true
		prefs.LoggedOut = false
		if err := m.lc.Start(ctx, ipn.Options{AuthKey: authKey, UpdatePrefs: prefs}); err != nil {
			writeError(w, http.StatusBadRequest, "failed to start login: %v", err)
			return
		}
	}
	if err := m.lc.StartLoginInteractive(ctx); err != nil {
		writeError(w, http.StatusBadRequest, "failed to request interactive login: %v", err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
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

func (m *manage) handlePrefs(w http.ResponseWriter, r *http.Request) {
	var req prefsRequest
	if !decodeJSONBody(w, r, &req) {
		return
	}
	if req.AcceptRoutes == nil && req.AcceptDNS == nil && req.ExitNodeID == nil &&
		req.ExitNodeAllowLANAccess == nil && req.AdvertiseExitNode == nil &&
		req.AdvertiseRoutes == nil && req.RunSSH == nil && req.ShieldsUp == nil && req.Hostname == nil {
		writeError(w, http.StatusBadRequest, "no settings provided")
		return
	}

	m.mutateMu.Lock()
	defer m.mutateMu.Unlock()
	ctx, cancel := apiContext(r)
	defer cancel()

	curPrefs, err := m.lc.GetPrefs(ctx)
	if err != nil {
		writeError(w, http.StatusServiceUnavailable, "failed to get current preferences: %v", err)
		return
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
					writeError(w, http.StatusBadRequest, "invalid hostname %q: %v", h, err)
					return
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
		writeError(w, http.StatusBadRequest, "cannot use an exit node and advertise this device as an exit node at the same time")
		return
	}
	if req.AdvertiseRoutes != nil || req.AdvertiseExitNode != nil {
		var routeTokens []string
		if req.AdvertiseRoutes != nil {
			tokens, err := parseRouteList(*req.AdvertiseRoutes)
			if err != nil {
				writeError(w, http.StatusBadRequest, "%v", err)
				return
			}
			routeTokens = tokens
		} else {
			for _, route := range tsaddr.WithoutExitRoutes(views.SliceOf(curPrefs.AdvertiseRoutes)).All() {
				routeTokens = append(routeTokens, route.String())
			}
		}
		routes, err := netutil.CalcAdvertiseRoutes(strings.Join(routeTokens, ","), wantAdvertiseExit)
		if err != nil {
			writeError(w, http.StatusBadRequest, "invalid advertised routes: %v", err)
			return
		}
		if !slices.Equal(routes, curPrefs.AdvertiseRoutes) {
			mp.AdvertiseRoutes = routes
			mp.AdvertiseRoutesSet = true
		}
	}

	if mp.IsEmpty() {
		writeJSON(w, http.StatusOK, map[string]any{
			"ok":    true,
			"prefs": prefsInfoFromPrefs(curPrefs),
		})
		return
	}

	newPrefs, err := m.lc.EditPrefs(ctx, &mp)
	if err != nil {
		writeError(w, http.StatusBadRequest, "%v", err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":    true,
		"prefs": prefsInfoFromPrefs(newPrefs),
	})
}
