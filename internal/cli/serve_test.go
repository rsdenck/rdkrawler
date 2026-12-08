package cli

import (
	"bytes"
	"context"
	"io"
	"strings"
	"testing"
)

func TestServeCommandStartsAndShutsDown(t *testing.T) {
	dataDir := t.TempDir()
	configPath := writeSearchConfig(t, dataDir, "index:\n  enabled: false\napi:\n  addr: 127.0.0.1:0\n  token: \"\"\n")

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	root := newRootCmdWith(&app{})
	root.SetOut(io.Discard)
	root.SetErr(io.Discard)
	root.SetArgs([]string{"serve", "--config", configPath})
	if err := root.ExecuteContext(ctx); err != nil {
		t.Fatalf("serve command error: %v", err)
	}
}

func TestConfigShowRedactsAPIToken(t *testing.T) {
	dataDir := t.TempDir()
	configPath := writeSearchConfig(t, dataDir, "api:\n  token: super-secret-token\n")

	out := &bytes.Buffer{}
	root := newRootCmdWith(&app{})
	root.SetOut(out)
	root.SetErr(io.Discard)
	root.SetArgs([]string{"config", "show", "--config", configPath})
	if err := root.Execute(); err != nil {
		t.Fatalf("config show error: %v", err)
	}

	rendered := out.String()
	if strings.Contains(rendered, "super-secret-token") {
		t.Fatalf("config show leaked the API token:\n%s", rendered)
	}
	if !strings.Contains(rendered, "token: '***'") && !strings.Contains(rendered, `token: "***"`) {
		t.Errorf("config show does not contain a redacted token:\n%s", rendered)
	}
}
