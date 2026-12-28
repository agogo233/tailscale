// Copyright (c) Tailscale Inc & contributors
// SPDX-License-Identifier: BSD-3-Clause

//go:build windows

package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"tailscale.com/ipn"
)

func marshalProfilesForTest(t *testing.T, profiles map[string]map[string]any) []byte {
	t.Helper()
	b, err := json.Marshal(profiles)
	if err != nil {
		t.Fatalf("marshal profiles: %v", err)
	}
	return b
}

func decodeProfilesForTest(t *testing.T, raw []byte) map[string]map[string]any {
	t.Helper()
	var profiles map[string]map[string]any
	if err := json.Unmarshal(raw, &profiles); err != nil {
		t.Fatalf("decode profiles: %v", err)
	}
	return profiles
}

func writeStateForTest(t *testing.T, path string, entries map[ipn.StateKey][]byte) {
	t.Helper()
	data, err := json.MarshalIndent(entries, "", "  ")
	if err != nil {
		t.Fatalf("marshal state: %v", err)
	}
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatalf("write state: %v", err)
	}
}

func readStateForTest(t *testing.T, path string) map[ipn.StateKey][]byte {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read state: %v", err)
	}
	var entries map[ipn.StateKey][]byte
	if err := json.Unmarshal(data, &entries); err != nil {
		t.Fatalf("decode state: %v", err)
	}
	return entries
}

func TestNormalizeProfileEntriesKeepsAllProfiles(t *testing.T) {
	sid := "S-1-5-21-9-9-9-1001"
	profiles := map[string]map[string]any{
		"p1": {
			"ID":          "p1",
			"Name":        "Alpha",
			"Key":         "profile-a",
			"LocalUserID": "S-1-5-21-1-2-3-1001",
			"ControlURL":  "https://a.example",
			"UserProfile": map[string]any{"LoginName": "{{EMAIL_c7rrf7ed}}"},
			"NetworkProfile": map[string]any{
				"DomainName":  "a.example",
				"DisplayName": "Alpha Net",
			},
			"FutureField": map[string]any{"keep": true},
		},
		"p2": {
			"ID":         "p2",
			"Name":       "Bravo",
			"Key":        "profile-b",
			"ControlURL": "https://b.example",
			"UserProfile": map[string]any{
				"LoginName": "{{EMAIL_f76qgbt4}}",
			},
			"NetworkProfile": map[string]any{"DisplayName": "Bravo Net"},
		},
	}
	entries := map[ipn.StateKey][]byte{
		ipn.KnownProfilesStateKey:                    marshalProfilesForTest(t, profiles),
		ipn.CurrentProfileKey("S-1-5-21-1-2-3-1001"): []byte("profile-a"),
		ipn.CurrentProfileKey("S-1-5-21-4-5-6-1002"): []byte("profile-b"),
		ipn.ServerModeStartKey:                       []byte("profile-b"),
		ipn.StateKey("_machinekey"):                  []byte("machine-key"),
	}
	var log bytes.Buffer
	n, err := normalizeProfileEntries(entries, sid, &log)
	if err != nil {
		t.Fatalf("normalizeProfileEntries: %v", err)
	}
	if n != 2 {
		t.Fatalf("profile count = %d, want 2", n)
	}
	got := decodeProfilesForTest(t, entries[ipn.KnownProfilesStateKey])
	if len(got) != 2 {
		t.Fatalf("got %d profiles, want 2", len(got))
	}
	if got["p1"]["LocalUserID"] != sid || got["p2"]["LocalUserID"] != sid {
		t.Errorf("owners not normalized: p1=%v p2=%v", got["p1"]["LocalUserID"], got["p2"]["LocalUserID"])
	}
	if got["p1"]["ControlURL"] != "https://a.example" || got["p2"]["ControlURL"] != "https://b.example" {
		t.Errorf("control URLs not preserved: %v", got)
	}
	if _, ok := got["p1"]["FutureField"]; !ok {
		t.Errorf("unknown profile field was dropped: %v", got["p1"])
	}
	if entries[ipn.CurrentProfileKey(sid)] == nil || string(entries[ipn.CurrentProfileKey(sid)]) != "profile-a" {
		t.Errorf("current mapping = %q, want profile-a", entries[ipn.CurrentProfileKey(sid)])
	}
	if string(entries[ipn.StateKey("_machinekey")]) != "machine-key" {
		t.Errorf("unrelated state changed: %q", entries[ipn.StateKey("_machinekey")])
	}
	out := log.String()
	if !strings.Contains(out, "Profiles in state: 2") || !strings.Contains(out, "https://b.example") {
		t.Errorf("log missing profile summary:\n%s", out)
	}
}

func TestNormalizeProfileEntriesRepairsMapping(t *testing.T) {
	sid := "S-1-5-21-9-9-9-1001"
	profiles := map[string]map[string]any{
		"p1": {
			"ID":         "p1",
			"Name":       "Only",
			"Key":        "profile-a",
			"ControlURL": "https://only.example",
		},
	}
	entries := map[ipn.StateKey][]byte{
		ipn.KnownProfilesStateKey:    marshalProfilesForTest(t, profiles),
		ipn.CurrentProfileKey(sid):   []byte("missing-profile"),
		ipn.ServerModeStartKey:       []byte("missing-start-profile"),
		ipn.CurrentProfileKey("old"): []byte("profile-a"),
	}
	var log bytes.Buffer
	if _, err := normalizeProfileEntries(entries, sid, &log); err != nil {
		t.Fatalf("normalizeProfileEntries: %v", err)
	}
	got := decodeProfilesForTest(t, entries[ipn.KnownProfilesStateKey])
	if got["p1"]["LocalUserID"] != sid {
		t.Errorf("owner = %v, want %s", got["p1"]["LocalUserID"], sid)
	}
	if string(entries[ipn.CurrentProfileKey(sid)]) != "profile-a" {
		t.Errorf("current mapping = %q, want profile-a", entries[ipn.CurrentProfileKey(sid)])
	}
	if string(entries[ipn.ServerModeStartKey]) != "profile-a" {
		t.Errorf("server mode start = %q, want profile-a", entries[ipn.ServerModeStartKey])
	}
	if !strings.Contains(log.String(), "Only 1 profile was found") {
		t.Errorf("log missing single-profile note:\n%s", log.String())
	}
}

func TestMigrateStateFilePreservesSource(t *testing.T) {
	sid := "S-1-5-21-9-9-9-1001"
	profiles := map[string]map[string]any{
		"p1": {"ID": "p1", "Name": "Alpha", "Key": "k1", "LocalUserID": "old-1", "ControlURL": "https://a.example"},
		"p2": {"ID": "p2", "Name": "Bravo", "Key": "k2", "LocalUserID": "old-2", "ControlURL": "https://b.example"},
	}
	dir := t.TempDir()
	source := filepath.Join(dir, "server-state.conf")
	dest := filepath.Join(dir, "tailscaled.state.tmp")
	writeStateForTest(t, source, map[ipn.StateKey][]byte{
		ipn.KnownProfilesStateKey:   marshalProfilesForTest(t, profiles),
		ipn.CurrentProfileKey(sid):  []byte("k2"),
		ipn.StateKey("_machinekey"): []byte("machine-key"),
	})
	before, err := os.ReadFile(source)
	if err != nil {
		t.Fatalf("read source: %v", err)
	}
	var log bytes.Buffer
	if err := migrateStateFileWithSID(source, dest, sid, &log); err != nil {
		t.Fatalf("migrateStateFileWithSID: %v", err)
	}
	after, err := os.ReadFile(source)
	if err != nil {
		t.Fatalf("read source after: %v", err)
	}
	if !bytes.Equal(before, after) {
		t.Errorf("source state was modified")
	}
	entries := readStateForTest(t, dest)
	got := decodeProfilesForTest(t, entries[ipn.KnownProfilesStateKey])
	if len(got) != 2 {
		t.Fatalf("got %d profiles, want 2", len(got))
	}
	for _, id := range []string{"p1", "p2"} {
		if got[id]["LocalUserID"] != sid {
			t.Errorf("%s owner = %v, want %s", id, got[id]["LocalUserID"], sid)
		}
	}
	if string(entries[ipn.CurrentProfileKey(sid)]) != "k2" {
		t.Errorf("current mapping = %q, want k2", entries[ipn.CurrentProfileKey(sid)])
	}
	if string(entries[ipn.StateKey("_machinekey")]) != "machine-key" {
		t.Errorf("machine key not preserved: %q", entries[ipn.StateKey("_machinekey")])
	}
	if !strings.Contains(log.String(), "Profiles in state: 2") {
		t.Errorf("log missing profile count:\n%s", log.String())
	}
}

func TestFixStateFileMissingDoesNotCreateFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "missing.state")
	var log bytes.Buffer
	if err := fixStateFileWithSID(path, "S-1-5-21-9-9-9-1001", &log); err == nil {
		t.Fatal("fixStateFileWithSID succeeded for missing state")
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("missing state file was created: %v", err)
	}
}

func TestNormalizeProfileEntriesRejectsNullProfile(t *testing.T) {
	entries := map[ipn.StateKey][]byte{
		ipn.KnownProfilesStateKey: []byte(`{"p1":null}`),
	}
	var log bytes.Buffer
	if _, err := normalizeProfileEntries(entries, "S-1-5-21-9-9-9-1001", &log); err == nil {
		t.Fatal("normalizeProfileEntries accepted a null profile")
	}
}

func TestFixStateFileSuccessAndFailureSafety(t *testing.T) {
	sid := "S-1-5-21-9-9-9-1001"
	profiles := map[string]map[string]any{
		"p1": {"ID": "p1", "Name": "Alpha", "Key": "k1", "LocalUserID": "old-1", "ControlURL": "https://a.example"},
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "tailscaled.state")
	writeStateForTest(t, path, map[ipn.StateKey][]byte{
		ipn.KnownProfilesStateKey:  marshalProfilesForTest(t, profiles),
		ipn.CurrentProfileKey(sid): []byte("k1"),
	})
	var log bytes.Buffer
	if err := fixStateFileWithSID(path, sid, &log); err != nil {
		t.Fatalf("fixStateFileWithSID: %v", err)
	}
	entries := readStateForTest(t, path)
	got := decodeProfilesForTest(t, entries[ipn.KnownProfilesStateKey])
	if got["p1"]["LocalUserID"] != sid {
		t.Errorf("owner = %v, want %s", got["p1"]["LocalUserID"], sid)
	}

	badPath := filepath.Join(dir, "bad.state")
	writeStateForTest(t, badPath, map[ipn.StateKey][]byte{
		ipn.KnownProfilesStateKey: []byte(`{"p1":null}`),
	})
	before, err := os.ReadFile(badPath)
	if err != nil {
		t.Fatalf("read bad state: %v", err)
	}
	log.Reset()
	if err := fixStateFileWithSID(badPath, sid, &log); err == nil {
		t.Fatal("fixStateFileWithSID accepted a null profile")
	}
	after, err := os.ReadFile(badPath)
	if err != nil {
		t.Fatalf("read bad state after: %v", err)
	}
	if !bytes.Equal(before, after) {
		t.Errorf("failed fix modified the original state file")
	}
}
