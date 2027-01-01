package schemas

import "testing"

func TestPhoneBridgeConfigDecodesAndDefaults(t *testing.T) {
	t.Parallel()
	cfg := mustDecodeConfig(t, []byte("[system]\nroot = \".\"\n"+
		"[phone_bridge]\nenabled = true\noperator_chat_id = \"42\"\n"+
		"principal_id = \"operator-1\"\ntenant_id = \"solo-local\"\n"))
	want := PhoneBridgeConfig{
		Enabled: true, OperatorChatID: "42",
		PrincipalID: "operator-1", TenantID: "solo-local",
	}
	if cfg.PhoneBridge != want {
		t.Fatalf("phone_bridge = %+v, want %+v", cfg.PhoneBridge, want)
	}
	absent := mustDecodeConfig(t, []byte("[system]\nroot = \".\"\n"))
	if absent.PhoneBridge.Enabled || absent.PhoneBridge.OperatorChatID != "" {
		t.Fatalf("absent phone_bridge = %+v, want disabled defaults", absent.PhoneBridge)
	}
	if _, err := DecodeConfig([]byte("[system]\nroot = \".\"\n[phone_bridge]\nbogus = true\n"),
		DefaultLimits()); err == nil {
		t.Fatal("unknown phone_bridge key accepted")
	}
}
