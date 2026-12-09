package config

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"strconv"
	"strings"

	"github.com/google/uuid"
)

func e2eeStageEnabled(key string) bool {
	value := strings.TrimSpace(os.Getenv(key))
	if value == "" {
		return true
	}
	enabled, err := strconv.ParseBool(value)
	return err == nil && enabled
}

// E2EEDeviceSecret is the HMAC material for device challenges. A dedicated
// E2EE_DEVICE_SIGNING_KEY keeps login tokens on a shorter JWT_SECRET.
func (c Config) E2EEDeviceSecret() string {
	if key := strings.TrimSpace(c.E2EEDeviceSigningKey); key != "" {
		return key
	}
	return c.JWTSecret
}

// E2EEPilotKeys pins a first-device fingerprint for each eligible test account.
func (c Config) E2EEPilotKeys() (map[string][sha256.Size]byte, error) {
	if !c.E2EEDevicesEnabled {
		if c.E2EEKeyPackagesEnabled {
			return nil, errors.New("E2EE_KEY_PACKAGES_ENABLED requires E2EE_DEVICES_ENABLED")
		}
		if c.E2EEConversationsEnabled {
			return nil, errors.New("E2EE_CONVERSATIONS_ENABLED requires E2EE_DEVICES_ENABLED")
		}
		return nil, nil
	}
	if c.E2EEConversationsEnabled && !c.E2EEKeyPackagesEnabled {
		return nil, errors.New("E2EE_CONVERSATIONS_ENABLED requires E2EE_KEY_PACKAGES_ENABLED")
	}
	if len(c.E2EEDeviceSecret()) < 32 {
		return nil, errors.New("E2EE_DEVICES_ENABLED requires JWT_SECRET or E2EE_DEVICE_SIGNING_KEY of at least 32 bytes")
	}
	if strings.TrimSpace(c.E2EEPilotDeviceKeys) == "" {
		return nil, nil
	}
	keys := make(map[string][sha256.Size]byte)
	for _, entry := range strings.Split(c.E2EEPilotDeviceKeys, ",") {
		user, fingerprint, _ := strings.Cut(strings.TrimSpace(entry), "=")
		id, idErr := uuid.Parse(user)
		key, keyErr := hex.DecodeString(fingerprint)
		if idErr != nil || user != id.String() || id == uuid.Nil || keyErr != nil || len(key) != sha256.Size {
			return nil, errors.New("E2EE_PILOT_DEVICE_KEYS must contain UUID=SHA256-hex entries")
		}
		if _, exists := keys[user]; exists {
			return nil, errors.New("E2EE_PILOT_DEVICE_KEYS contains a duplicate account")
		}
		keys[user] = [sha256.Size]byte(key)
	}
	return keys, nil
}
