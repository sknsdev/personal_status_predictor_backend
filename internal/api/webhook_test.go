package api

import (
	"net/netip"
	"testing"
)

func TestPublicWebhookIP(t *testing.T) {
	for _, tc := range []struct {
		address string
		public  bool
	}{
		{"1.1.1.1", true},
		{"2606:4700:4700::1111", true},
		{"::ffff:1.1.1.1", true},
		{"0.0.0.0", false},
		{"10.0.0.1", false},
		{"100.64.0.1", false},
		{"127.0.0.1", false},
		{"169.254.0.1", false},
		{"192.0.2.1", false},
		{"224.0.0.1", false},
		{"::1", false},
		{"::ffff:10.0.0.1", false},
		{"fc00::1", false},
		{"fe80::1%test", false},
		{"2001:db8::1", false},
	} {
		if got := publicWebhookIP(netip.MustParseAddr(tc.address)); got != tc.public {
			t.Errorf("publicWebhookIP(%q) = %v, want %v", tc.address, got, tc.public)
		}
	}
}

func TestValidWebhookURL(t *testing.T) {
	for _, tc := range []struct {
		url   string
		valid bool
	}{
		{"http://example.com/hook", true},
		{"https://example.com:8443/hook?token=value", true},
		{"https://[2606:4700:4700::1111]/hook", true},
		{"https://", false},
		{"ftp://example.com/hook", false},
		{"https://user@example.com/hook", false},
		{"https://example.com:0/hook", false},
		{"https://example.com:65536/hook", false},
		{"http://localhost/hook", false},
		{"http://10.0.0.1/hook", false},
	} {
		if got := validWebhookURL(tc.url); got != tc.valid {
			t.Errorf("validWebhookURL(%q) = %v, want %v", tc.url, got, tc.valid)
		}
	}
}
