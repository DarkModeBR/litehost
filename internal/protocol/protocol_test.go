package protocol

import (
	"encoding/json"
	"testing"
)

func TestEnvelopeRoundTrip(t *testing.T) {
	env, err := NewEnvelope("1", TypeStart, BotRef{BotID: "abcd1234"})
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(env)
	if err != nil {
		t.Fatal(err)
	}
	var got Envelope
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatal(err)
	}
	var ref BotRef
	if err := got.Decode(&ref); err != nil {
		t.Fatal(err)
	}
	if got.ID != "1" || got.Type != TypeStart || ref.BotID != "abcd1234" {
		t.Fatalf("bad round trip: %+v %+v", got, ref)
	}
	if string(env.Payload) != `{"botId":"abcd1234"}` {
		t.Fatalf("payload: %s", env.Payload)
	}
}

func TestIsAgentCommand(t *testing.T) {
	for _, s := range []string{TypeDeploy, TypePreviewUpdate, TypeStart, TypeStop, TypeRestart, TypeDelete,
		TypeRestore, TypeSetEnv, TypeSetConfig, TypeLogsSub, TypeLogsUnsub, TypeMetricsSub, TypeMetricsUnsub} {
		if !IsAgentCommand(s) {
			t.Errorf("%q should be a command", s)
		}
	}
	for _, s := range []string{TypeHello, TypeReply, TypeBotStatus, TypeLog, TypeMetrics, "shell", ""} {
		if IsAgentCommand(s) {
			t.Errorf("%q should not be a command", s)
		}
	}
}

func TestBotID(t *testing.T) {
	for i := 0; i < 1000; i++ {
		if id := NewBotID(); !ValidBotID(id) {
			t.Fatalf("invalid id %q", id)
		}
	}
	for _, s := range []string{"ABCD1234", "abc", "../x/abc", "", "abcd12345", "abcd123-"} {
		if ValidBotID(s) {
			t.Errorf("%q should be invalid", s)
		}
	}
}

func TestValidEnvKey(t *testing.T) {
	for _, k := range []string{"TOKEN", "_x", "A1"} {
		if !ValidEnvKey(k) {
			t.Errorf("%q should be valid", k)
		}
	}
	for _, k := range []string{"1BAD", "A-B", "", "A B"} {
		if ValidEnvKey(k) {
			t.Errorf("%q should be invalid", k)
		}
	}
}
