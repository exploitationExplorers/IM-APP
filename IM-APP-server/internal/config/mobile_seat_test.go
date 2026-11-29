package config

import "testing"

func TestMobileSeatCanary(t *testing.T) {
	const target = "11111111-2222-4333-8444-555555555555"
	const scope = "11111111222243338444555555555555"
	const other = "22222222-2222-4333-8444-555555555555"
	for _, tc := range []struct {
		name, environment, scope                               string
		present, all, takeover, delivery, valid, target, other bool
	}{
		{"production canary", "oss-production", scope, true, false, true, true, true, true, false},
		{"disabled", "oss-production", scope, true, false, false, false, true, false, false},
		{"production missing scope", "oss-production", "", false, false, true, true, false, false, false},
		{"blank never broadens", "oss-test", "", true, false, true, true, false, false, false},
		{"conflicting scopes fail closed", "oss-test", scope, true, true, true, true, false, false, false},
		{"malformed never broadens", "oss-test", target, true, false, true, true, false, false, false},
		{"isolated test global", "oss-test", "", false, true, true, true, true, true, true},
		{"production full rollout rejected", "oss-production", "", false, true, true, true, false, false, false},
		{"delivery requires seat", "oss-test", "", false, false, false, true, false, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := Config{AppEnvironment: tc.environment, OpenIM: OpenIMConfig{MobileSeatUser: tc.scope, MobileSeatScoped: tc.present, MobileSeatAllUsers: tc.all, MobileSessionTakeover: tc.takeover, MobileDeliverySync: tc.delivery}}
			if got := cfg.ValidateMobileSeat() == nil; got != tc.valid {
				t.Fatalf("valid = %v, want %v", got, tc.valid)
			}
			if tc.valid || tc.present { // invalid production configuration rejects startup
				for id, want := range map[string]bool{target: tc.target, other: tc.other} {
					if got := cfg.OpenIM.MobileSeatEnabledFor(id); got != want {
						t.Errorf("seat = %v, want %v", got, want)
					}
					if got := cfg.OpenIM.MobileDeliveryEnabledFor(id); got != (want && tc.delivery) {
						t.Errorf("delivery = %v, want %v", got, want && tc.delivery)
					}
				}
			}
		})
	}
}
