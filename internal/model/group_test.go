package model

import (
	"encoding/json"
	"testing"
)

func TestNormalizeLegacyGroupRelayConfig(t *testing.T) {
	var group Group
	legacy := `{"id":1,"name":"legacy","relay_config":{"member_max_attempts":2,"member_retry_interval_seconds":3,"member_non_stream_response_timeout_seconds":120,"member_stream_first_event_timeout_seconds":30,"member_cooldown_seconds":60,"member_affinity_seconds":0}}`
	if err := json.Unmarshal([]byte(legacy), &group); err != nil {
		t.Fatal(err)
	}
	NormalizeGroupRelayConfig(&group.RelayConfig)
	if group.RelayConfig.KeyCooldownSeconds != 60 || group.RelayConfig.MemberAffinitySeconds != 0 {
		t.Fatalf("legacy config lost defaults or explicit zero affinity: %+v", group.RelayConfig)
	}
	data, err := json.Marshal(group.RelayConfig)
	if err != nil {
		t.Fatal(err)
	}
	var fields map[string]int
	if err := json.Unmarshal(data, &fields); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"member_max_attempts", "member_retry_interval_seconds", "member_non_stream_response_timeout_seconds", "member_stream_first_event_timeout_seconds", "member_cooldown_seconds", "member_affinity_seconds", "key_cooldown_seconds"} {
		if _, exists := fields[name]; !exists {
			t.Fatalf("missing compatible JSON field %s", name)
		}
	}
}

func TestNormalizeGroupRelayConfigDefaults(t *testing.T) {
	defaults := DefaultGroupRelayConfig()
	var empty GroupRelayConfig
	NormalizeGroupRelayConfig(&empty)
	if empty != defaults {
		t.Fatalf("empty config = %+v, want %+v", empty, defaults)
	}
	negative := GroupRelayConfig{
		MemberMaxAttempts: -1, MemberRetryIntervalSeconds: -1, MemberNonStreamResponseTimeoutSeconds: -1,
		MemberStreamFirstEventTimeoutSeconds: -1, MemberCooldownSeconds: -1, MemberAffinitySeconds: -1, KeyCooldownSeconds: -1,
	}
	NormalizeGroupRelayConfig(&negative)
	if negative != defaults {
		t.Fatalf("negative config = %+v, want %+v", negative, defaults)
	}
	custom := defaults
	custom.KeyCooldownSeconds = 17
	custom.MemberAffinitySeconds = 0
	NormalizeGroupRelayConfig(&custom)
	if custom.KeyCooldownSeconds != 17 || custom.MemberAffinitySeconds != 0 {
		t.Fatalf("explicit values changed: %+v", custom)
	}
}
