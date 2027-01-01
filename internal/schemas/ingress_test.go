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

func TestLocalAPIConfigDecodesAndDefaults(t *testing.T) {
	t.Parallel()
	cfg := mustDecodeConfig(t, []byte("[system]\nroot = \".\"\n"+
		"[localapi]\nenabled = true\nlisten = \"127.0.0.1:9443\"\n"+
		"cert_path = \"tls/cert.pem\"\nkey_path = \"tls/key.pem\"\nrequests_per_minute = 30\n"))
	want := LocalAPIConfig{
		Enabled:           true,
		Listen:            "127.0.0.1:9443",
		CertPath:          "tls/cert.pem",
		KeyPath:           "tls/key.pem",
		RequestsPerMinute: 30,
	}
	if cfg.LocalAPI != want {
		t.Fatalf("localapi = %+v, want %+v", cfg.LocalAPI, want)
	}
	absent := mustDecodeConfig(t, []byte("[system]\nroot = \".\"\n"))
	wantDefault := LocalAPIConfig{
		Enabled: false, Listen: "127.0.0.1:8443", RequestsPerMinute: 60,
	}
	if absent.LocalAPI != wantDefault {
		t.Fatalf("absent localapi = %+v, want %+v", absent.LocalAPI, wantDefault)
	}
	if _, err := DecodeConfig([]byte("[system]\nroot = \".\"\n[localapi]\nbogus = true\n"),
		DefaultLimits()); err == nil {
		t.Fatal("unknown localapi key accepted")
	}
	if _, err := DecodeConfig([]byte("[system]\nroot = \".\"\n[localapi]\nrequests_per_minute = 0\n"),
		DefaultLimits()); err == nil {
		t.Fatal("zero requests_per_minute accepted")
	}
}
