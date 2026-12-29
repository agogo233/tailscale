// Copyright (c) Tailscale Inc & contributors
// SPDX-License-Identifier: BSD-3-Clause

//go:build windows

package main

import (
	"testing"
	"time"
)

func TestIsDoubleClick(t *testing.T) {
	var zero time.Time
	t0 := time.Now()
	cases := []struct {
		last, now time.Time
		want      bool
	}{
		{zero, t0, false},
		{t0, t0.Add(100 * time.Millisecond), true},
		{t0, t0.Add(500 * time.Millisecond), true},
		{t0, t0.Add(501 * time.Millisecond), false},
		{t0, t0.Add(-time.Second), false},
	}
	for _, tc := range cases {
		if got := isDoubleClick(tc.last, tc.now); got != tc.want {
			t.Errorf("isDoubleClick(last=%v, now=%v) = %v, want %v", tc.last, tc.now, got, tc.want)
		}
	}
}
