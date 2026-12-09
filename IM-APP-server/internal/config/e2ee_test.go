package config

import (
	"strings"
	"testing"
)

func TestE2EEPilotMasterSwitch(t *testing.T) {
	t.Setenv("APP_ENV", "oss-test")
	t.Setenv("E2EE_PILOT_ENABLED", "")
	t.Setenv("E2EE_DEVICES_ENABLED", "true")
	t.Setenv("E2EE_KEY_PACKAGES_ENABLED", "true")
	t.Setenv("E2EE_CONVERSATIONS_ENABLED", "true")
	t.Setenv("E2EE_PILOT_DEVICE_KEYS", "unused invalid value")
	assertClosed := func() {
		t.Helper()
		cfg := Load()
		keys, err := cfg.E2EEPilotKeys()
		if cfg.E2EEDevicesEnabled || cfg.E2EEKeyPackagesEnabled || cfg.E2EEConversationsEnabled || len(keys) != 0 || err != nil {
			t.Fatalf("closed master switch must disable all pilot stages; key validation error: %v", err)
		}
	}
	assertClosed()
	t.Setenv("E2EE_PILOT_ENABLED", "false")
	assertClosed()
	t.Setenv("E2EE_PILOT_ENABLED", "invalid")
	assertClosed()

	t.Setenv("E2EE_PILOT_ENABLED", "true")
	t.Setenv("E2EE_DEVICES_ENABLED", "")
	t.Setenv("E2EE_KEY_PACKAGES_ENABLED", "")
	t.Setenv("E2EE_CONVERSATIONS_ENABLED", "")
	t.Setenv("JWT_SECRET", strings.Repeat("s", 32))
	t.Setenv("E2EE_PILOT_DEVICE_KEYS", "")
	if keys, err := Load().E2EEPilotKeys(); err != nil || len(keys) != 0 {
		t.Fatal("an empty environment list must allow a closed, database-configured pilot")
	}
	const userID = "d477aa9d-b1f0-4f02-ac32-0eab7f854763"
	t.Setenv("E2EE_PILOT_DEVICE_KEYS", userID+"="+strings.Repeat("a1", 32))
	cfg := Load()
	keys, err := cfg.E2EEPilotKeys()
	if !cfg.E2EEDevicesEnabled || !cfg.E2EEKeyPackagesEnabled || !cfg.E2EEConversationsEnabled || len(keys) != 1 || keys[userID][0] != 0xa1 || err != nil {
		t.Fatalf("enabled master switch must activate all default stages for the configured test account; key validation error: %v", err)
	}

	t.Setenv("E2EE_KEY_PACKAGES_ENABLED", "false")
	t.Setenv("E2EE_CONVERSATIONS_ENABLED", "false")
	cfg = Load()
	keys, err = cfg.E2EEPilotKeys()
	if !cfg.E2EEDevicesEnabled || cfg.E2EEKeyPackagesEnabled || cfg.E2EEConversationsEnabled || len(keys) != 1 || err != nil {
		t.Fatalf("isolated testing must still allow only the device directory; key validation error: %v", err)
	}
	t.Setenv("E2EE_CONVERSATIONS_ENABLED", "invalid")
	if Load().E2EEConversationsEnabled {
		t.Fatal("an invalid stage override must not activate conversation policies")
	}
}

func TestE2EESigningKeyAllowsShortJWT(t *testing.T) {
	t.Setenv("APP_ENV", "oss-test")
	t.Setenv("E2EE_PILOT_ENABLED", "true")
	t.Setenv("E2EE_DEVICES_ENABLED", "true")
	t.Setenv("E2EE_KEY_PACKAGES_ENABLED", "true")
	t.Setenv("E2EE_CONVERSATIONS_ENABLED", "true")
	t.Setenv("E2EE_PILOT_DEVICE_KEYS", "")
	t.Setenv("JWT_SECRET", strings.Repeat("s", 29))
	t.Setenv("E2EE_DEVICE_SIGNING_KEY", "")
	if _, err := Load().E2EEPilotKeys(); err == nil {
		t.Fatal("a 29-byte JWT_SECRET must not enable the device pilot by itself")
	}
	t.Setenv("E2EE_DEVICE_SIGNING_KEY", strings.Repeat("k", 32))
	cfg := Load()
	if secret := cfg.E2EEDeviceSecret(); secret != strings.Repeat("k", 32) {
		t.Fatalf("dedicated signing key must win: %q", secret)
	}
	if _, err := cfg.E2EEPilotKeys(); err != nil {
		t.Fatalf("E2EE_DEVICE_SIGNING_KEY must allow a short JWT_SECRET: %v", err)
	}
}

func TestConversationPoliciesRequireDeviceAndKeyPackagePilots(t *testing.T) {
	for _, cfg := range []Config{
		{E2EEConversationsEnabled: true},
		{E2EEDevicesEnabled: true, E2EEConversationsEnabled: true},
	} {
		if _, err := cfg.E2EEPilotKeys(); err == nil {
			t.Fatalf("incomplete E2EE pilot accepted: %#v", cfg)
		}
	}
}
