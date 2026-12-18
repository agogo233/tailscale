// Copyright (c) Tailscale Inc & contributors
// SPDX-License-Identifier: BSD-3-Clause

package envknob

import "testing"

func TestSetenvRegisterInt(t *testing.T) {
	const envVar = "TS_ENVKNOB_TEST_REGISTER_INT"
	get := RegisterInt(envVar)
	if got := get(); got != 0 {
		t.Fatalf("initial value = %d; want 0", got)
	}
	SetenvForTest(t, envVar, "42")
	if got := get(); got != 42 {
		t.Errorf("value after Setenv = %d; want 42", got)
	}
}

func TestNoLogsNoSupport(t *testing.T) {
	tests := []struct {
		name       string
		noLogs     string
		enableLogs string
		want       bool
	}{
		{name: "default", want: true},
		{name: "enable_logs", enableLogs: "true", want: false},
		{name: "no_logs_overrides_enable", noLogs: "true", enableLogs: "true", want: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			SetenvForTest(t, "TS_NO_LOGS_NO_SUPPORT", tt.noLogs)
			SetenvForTest(t, "TS_ENABLE_LOGS", tt.enableLogs)
			if got := NoLogsNoSupport(); got != tt.want {
				t.Errorf("NoLogsNoSupport() = %v; want %v", got, tt.want)
			}
		})
	}
}
