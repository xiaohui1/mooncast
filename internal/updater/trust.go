package updater

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"strings"
)

// Ed25519 release key A. SHA-256: 66463f4aecd9a2a1391dd46c73ba138d9e14df103d881382014da0bd8fb4e5f6
var StableKeys = "mMqy973oZGx/I4ShM00L3Y04dXZfBzowSsPADiKRx1M="

// TestKey is set only on isolated test builds.
var TestKey string

func Trust() (map[string]ed25519.PublicKey, string) {
	raw, channel := StableKeys, "stable"
	if strings.Contains(Version, "-beta") && TestKey != "" {
		raw, channel = TestKey, "test"
	}
	keys := map[string]ed25519.PublicKey{}
	for _, s := range strings.Split(raw, ",") {
		if k, e := base64.StdEncoding.Strict().DecodeString(s); e == nil && len(k) == 32 {
			fp := sha256.Sum256(k)
			keys[hex.EncodeToString(fp[:])] = k
		}
	}
	return keys, channel
}
