//go:build darwin

package main

import (
	"testing"
	"time"
)

func TestParseIntervalMinutes(t *testing.T) {
	cases := []struct {
		in   string
		want time.Duration
		err  bool
	}{
		{"", time.Minute, false},
		{"1", time.Minute, false},
		{"3", 3 * time.Minute, false},
		{"0", 0, true},
		{"-1", 0, true},
		{"abc", 0, true},
	}
	for _, c := range cases {
		got, err := parseIntervalMinutes(c.in)
		if c.err && err == nil {
			t.Errorf("parseIntervalMinutes(%q) 应报错，实际返回 %v", c.in, got)
		}
		if !c.err && got != c.want {
			t.Errorf("parseIntervalMinutes(%q) = %v，期望 %v", c.in, got, c.want)
		}
	}
}
