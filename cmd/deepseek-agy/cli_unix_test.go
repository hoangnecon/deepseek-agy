//go:build !windows

package main

import "testing"

func TestAppBundleName(t *testing.T) {
	cases := map[string]string{
		"/Applications/Antigravity 2.app/Contents/MacOS/Antigravity": "Antigravity 2",
		"/tmp/Custom.app/Contents/MacOS/Custom":                      "Custom",
		"/tmp/not-a-bundle/Antigravity":                              "",
		"":                                                           "",
	}
	for exe, want := range cases {
		if got := appBundleName(exe); got != want {
			t.Fatalf("appBundleName(%q) = %q, want %q", exe, got, want)
		}
	}
}
