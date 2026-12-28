// Copyright (c) Tailscale Inc & contributors
// SPDX-License-Identifier: BSD-3-Clause

//go:build windows

package main

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"tailscale.com/atomicfile"
	_ "tailscale.com/feature/condregister"
	"tailscale.com/ipn"
	"tailscale.com/ipn/store"
	"tailscale.com/types/logger"
)

func runStateTool(mode string, args []string) int {
	var (
		logDir string
		err    error
	)
	switch mode {
	case "migrate":
		if len(args) != 2 {
			return 2
		}
		logDir = filepath.Dir(args[1])
	case "fix", "inspect":
		if len(args) != 1 {
			return 2
		}
		logDir = filepath.Dir(args[0])
	default:
		return 2
	}
	if err := os.MkdirAll(logDir, 0o755); err != nil {
		return 1
	}
	logPath := filepath.Join(logDir, "migrate.log")
	lf, err := os.OpenFile(logPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
	if err != nil {
		return 1
	}
	defer lf.Close()
	fmt.Fprintf(lf, "Tailscale portable state tool: %s\n", mode)
	switch mode {
	case "migrate":
		err = migrateStateFile(args[0], args[1], lf)
	case "fix":
		err = fixStateFile(args[0], lf)
	case "inspect":
		err = inspectStateFile(args[0], lf)
	}
	if err != nil {
		fmt.Fprintf(lf, "ERROR: %v\n", err)
		return 1
	}
	fmt.Fprintln(lf, "OK")
	return 0
}

func migrationSID() (string, error) {
	sid := currentUserSID()
	if !strings.HasPrefix(sid, "S-1-") {
		return "", fmt.Errorf("cannot determine current Windows user SID")
	}
	return sid, nil
}

func stateLogf(w io.Writer) logger.Logf {
	return func(format string, args ...any) {
		fmt.Fprintf(w, format+"\n", args...)
	}
}

func migrateStateFile(source, dest string, logw io.Writer) error {
	sid, err := migrationSID()
	if err != nil {
		return err
	}
	return migrateStateFileWithSID(source, dest, sid, logw)
}

func migrateStateFileWithSID(source, dest, sid string, logw io.Writer) error {
	if source == "" || dest == "" {
		return fmt.Errorf("source and destination state paths are required")
	}
	if filepath.Clean(source) == filepath.Clean(dest) {
		return fmt.Errorf("source and destination state paths must differ")
	}
	bs, err := os.ReadFile(source)
	if err != nil {
		return fmt.Errorf("read source state: %w", err)
	}
	if len(bs) == 0 {
		return fmt.Errorf("source state file is empty")
	}
	if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
		return fmt.Errorf("create destination directory: %w", err)
	}
	if err := atomicfile.WriteFile(dest, bs, 0o600); err != nil {
		return fmt.Errorf("copy state to destination: %w", err)
	}
	entries, err := loadStateEntriesInPlace(dest, stateLogf(logw))
	if err != nil {
		return err
	}
	if _, err := normalizeProfileEntries(entries, sid, logw); err != nil {
		return err
	}
	if err := saveStateEntries(dest, entries); err != nil {
		return fmt.Errorf("save migrated state: %w", err)
	}
	fmt.Fprintf(logw, "Saved migrated state: %s\n", dest)
	return nil
}

func fixStateFile(path string, logw io.Writer) error {
	sid, err := migrationSID()
	if err != nil {
		return err
	}
	return fixStateFileWithSID(path, sid, logw)
}

func fixStateFileWithSID(path, sid string, logw io.Writer) error {
	if path == "" {
		return fmt.Errorf("state path is required")
	}
	bs, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("state file not found: %w", err)
	}
	tmp := path + ".fix.tmp"
	defer os.Remove(tmp)
	if err := atomicfile.WriteFile(tmp, bs, 0o600); err != nil {
		return fmt.Errorf("copy state for normalization: %w", err)
	}
	entries, err := loadStateEntriesInPlace(tmp, stateLogf(logw))
	if err != nil {
		return err
	}
	if _, err := normalizeProfileEntries(entries, sid, logw); err != nil {
		return err
	}
	data, err := marshalStateEntries(entries)
	if err != nil {
		return fmt.Errorf("encode normalized state: %w", err)
	}
	if err := atomicfile.WriteFile(path, data, 0o600); err != nil {
		return fmt.Errorf("save normalized state: %w", err)
	}
	fmt.Fprintf(logw, "Saved normalized state: %s\n", path)
	return nil
}

func inspectStateFile(path string, logw io.Writer) error {
	if path == "" {
		return fmt.Errorf("state path is required")
	}
	bs, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("read state: %w", err)
	}
	tmp := path + ".inspect.tmp"
	defer os.Remove(tmp)
	if err := atomicfile.WriteFile(tmp, bs, 0o600); err != nil {
		return fmt.Errorf("copy state for inspection: %w", err)
	}
	entries, err := loadStateEntriesInPlace(tmp, stateLogf(logw))
	if err != nil {
		return err
	}
	_, err = summarizeProfiles(entries, logw)
	return err
}

func loadStateEntriesInPlace(path string, logf logger.Logf) (map[ipn.StateKey][]byte, error) {
	st, err := store.New(logf, path)
	if err != nil {
		return nil, fmt.Errorf("open state store: %w", err)
	}
	exp, ok := st.(store.ExportableStore)
	if !ok {
		return nil, fmt.Errorf("state store %T cannot export entries", st)
	}
	entries := make(map[ipn.StateKey][]byte)
	for k, v := range exp.All() {
		entries[k] = append([]byte(nil), v...)
	}
	return entries, nil
}

func marshalStateEntries(entries map[ipn.StateKey][]byte) ([]byte, error) {
	return json.MarshalIndent(entries, "", "  ")
}

func saveStateEntries(path string, entries map[ipn.StateKey][]byte) error {
	data, err := marshalStateEntries(entries)
	if err != nil {
		return err
	}
	return atomicfile.WriteFile(path, data, 0o600)
}

func summarizeProfiles(entries map[ipn.StateKey][]byte, logw io.Writer) (int, error) {
	raw, ok := entries[ipn.KnownProfilesStateKey]
	if !ok || len(raw) == 0 {
		fmt.Fprintln(logw, "No _profiles entry found in the state file.")
		return 0, nil
	}
	var profiles map[string]map[string]json.RawMessage
	if err := json.Unmarshal(raw, &profiles); err != nil {
		return 0, fmt.Errorf("parse _profiles: %w", err)
	}
	ids := sortedProfileIDs(profiles)
	fmt.Fprintf(logw, "Profiles in state: %d\n", len(profiles))
	for _, id := range ids {
		fields := profiles[id]
		tailnet := nestedJSONString(fields, "NetworkProfile", "DomainName")
		if tailnet == "" {
			tailnet = nestedJSONString(fields, "NetworkProfile", "DisplayName")
		}
		owner := jsonString(fields, "LocalUserID")
		if owner == "" {
			owner = "<empty>"
		}
		fmt.Fprintf(logw, "  - ID=%s Key=%s Name=%s Login=%s Tailnet=%s ControlURL=%s LocalUserID=%s\n",
			id,
			jsonString(fields, "Key"),
			jsonString(fields, "Name"),
			nestedJSONString(fields, "UserProfile", "LoginName"),
			tailnet,
			jsonString(fields, "ControlURL"),
			owner,
		)
	}
	return len(profiles), nil
}

func normalizeProfileEntries(entries map[ipn.StateKey][]byte, sid string, logw io.Writer) (int, error) {
	if !strings.HasPrefix(sid, "S-1-") {
		return 0, fmt.Errorf("invalid Windows user SID %q", sid)
	}
	raw, ok := entries[ipn.KnownProfilesStateKey]
	if !ok || len(raw) == 0 {
		fmt.Fprintln(logw, "No _profiles entry found; profile ownership was not changed.")
		return 0, nil
	}
	var profiles map[string]map[string]json.RawMessage
	if err := json.Unmarshal(raw, &profiles); err != nil {
		return 0, fmt.Errorf("parse _profiles: %w", err)
	}
	if len(profiles) == 0 {
		fmt.Fprintln(logw, "No profiles found in _profiles; profile ownership was not changed.")
		return 0, nil
	}
	sidRaw, err := json.Marshal(sid)
	if err != nil {
		return 0, err
	}
	ids := sortedProfileIDs(profiles)
	keys := make([]string, 0, len(profiles))
	keySet := make(map[string]bool, len(profiles))
	changedOwners := 0
	fmt.Fprintf(logw, "Current Windows user SID: %s\n", sid)
	fmt.Fprintf(logw, "Profiles in state: %d\n", len(profiles))
	for _, id := range ids {
		fields := profiles[id]
		if fields == nil {
			return 0, fmt.Errorf("profile %s has a null JSON value", id)
		}
		oldOwner := jsonString(fields, "LocalUserID")
		key := jsonString(fields, "Key")
		if key != "" && !keySet[key] {
			keySet[key] = true
			keys = append(keys, key)
		}
		tailnet := nestedJSONString(fields, "NetworkProfile", "DomainName")
		if tailnet == "" {
			tailnet = nestedJSONString(fields, "NetworkProfile", "DisplayName")
		}
		ownerDisplay := oldOwner
		if ownerDisplay == "" {
			ownerDisplay = "<empty>"
		}
		action := "kept"
		if oldOwner != sid {
			fields["LocalUserID"] = sidRaw
			profiles[id] = fields
			changedOwners++
			action = "normalized"
		}
		fmt.Fprintf(logw, "  - ID=%s Key=%s Name=%s Login=%s Tailnet=%s ControlURL=%s owner=%s (%s)\n",
			id,
			key,
			jsonString(fields, "Name"),
			nestedJSONString(fields, "UserProfile", "LoginName"),
			tailnet,
			jsonString(fields, "ControlURL"),
			ownerDisplay,
			action,
		)
	}
	sort.Strings(keys)

	updatedProfiles, err := json.Marshal(profiles)
	if err != nil {
		return 0, fmt.Errorf("encode _profiles: %w", err)
	}
	var verify map[string]map[string]json.RawMessage
	if err := json.Unmarshal(updatedProfiles, &verify); err != nil {
		return 0, fmt.Errorf("verify rewritten _profiles: %w", err)
	}
	if len(verify) != len(profiles) {
		return 0, fmt.Errorf("profile count changed during rewrite")
	}
	for id, fields := range verify {
		if got := jsonString(fields, "LocalUserID"); got != sid {
			return 0, fmt.Errorf("profile %s owner %q does not match %q", id, got, sid)
		}
	}
	entries[ipn.KnownProfilesStateKey] = updatedProfiles

	chosen := ""
	currentKey := ipn.CurrentProfileKey(sid)
	if target := strings.TrimSpace(string(entries[currentKey])); keySet[target] {
		chosen = target
		fmt.Fprintf(logw, "Keeping current profile mapping %s -> %s.\n", currentKey, chosen)
	}
	if chosen == "" {
		var names []string
		for k := range entries {
			name := string(k)
			if strings.HasPrefix(name, "_current/") && name != string(currentKey) {
				names = append(names, name)
			}
		}
		sort.Strings(names)
		for _, name := range names {
			if target := strings.TrimSpace(string(entries[ipn.StateKey(name)])); keySet[target] {
				chosen = target
				fmt.Fprintf(logw, "Setting current profile mapping %s -> %s (from %s).\n", currentKey, chosen, name)
				break
			}
		}
	}
	if chosen == "" {
		if start := strings.TrimSpace(string(entries[ipn.ServerModeStartKey])); keySet[start] {
			chosen = start
			fmt.Fprintf(logw, "Setting current profile mapping %s -> %s from server-mode-start-key.\n", currentKey, chosen)
		}
	}
	if chosen == "" && len(keys) > 0 {
		chosen = keys[0]
		fmt.Fprintf(logw, "Setting current profile mapping %s -> %s (fallback).\n", currentKey, chosen)
	}
	if chosen != "" {
		entries[currentKey] = []byte(chosen)
	} else {
		fmt.Fprintln(logw, "No valid profile key available for current profile mapping.")
	}

	if rawStart, ok := entries[ipn.ServerModeStartKey]; ok {
		start := strings.TrimSpace(string(rawStart))
		if start != "" && !keySet[start] && chosen != "" {
			entries[ipn.ServerModeStartKey] = []byte(chosen)
			fmt.Fprintf(logw, "Repaired server-mode-start-key: %s -> %s.\n", start, chosen)
		}
	}

	fmt.Fprintf(logw, "Normalized %d profile(s): %d owner(s) rewritten, all owners now %s.\n", len(profiles), changedOwners, sid)
	if len(profiles) == 1 {
		fmt.Fprintln(logw, "NOTE: Only 1 profile was found in the state file.")
		fmt.Fprintln(logw, "Tailscale adds a profile only when using official 'Add account' or 'tailscale login --login-server ...'.")
		fmt.Fprintln(logw, "Changing servers with 'tailscale up --force-reauth' updates the current profile instead.")
	}
	return len(profiles), nil
}

func sortedProfileIDs(profiles map[string]map[string]json.RawMessage) []string {
	ids := make([]string, 0, len(profiles))
	for id := range profiles {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	return ids
}

func jsonString(fields map[string]json.RawMessage, name string) string {
	raw, ok := fields[name]
	if !ok {
		return ""
	}
	var s string
	if err := json.Unmarshal(raw, &s); err != nil {
		return ""
	}
	return s
}

func nestedJSONString(fields map[string]json.RawMessage, name, child string) string {
	raw, ok := fields[name]
	if !ok {
		return ""
	}
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(raw, &obj); err != nil {
		return ""
	}
	return jsonString(obj, child)
}
