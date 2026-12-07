package main

import (
	"net/netip"
	"testing"

	"github.com/jjordanxstw/fieldsync/server/internal/config"
)

func TestHandlerOptionsFollowTheRateLimitSetting(t *testing.T) {
	if options := handlerOptions(config.Config{AuthRatePerMinute: 0}); options != nil {
		t.Errorf("a rate of 0 gave %d options, want none", len(options))
	}
	trusted := []netip.Prefix{netip.MustParsePrefix("10.0.0.0/8")}
	if options := handlerOptions(config.Config{AuthRatePerMinute: 60, TrustedProxies: trusted}); len(options) != 1 {
		t.Errorf("a rate of 60 gave %d options, want 1", len(options))
	}
}
