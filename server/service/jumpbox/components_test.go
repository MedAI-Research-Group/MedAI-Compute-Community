package jumpbox

import (
	"io"
	"strings"
	"testing"
	"testing/iotest"
	"time"
)

func TestRemoteInstallerPrefix(t *testing.T) {
	id := strings.Repeat("a", 40)
	header := "echo running\r\nCOMMIT_ID=\"" + id + "\"\r\nVSCODE_AGENT_FOLDER=\"$HOME/.vscode-server\"\r\n"
	for _, tc := range []struct{ input, mode string }{
		{header + "QUALITY=\"stable\"\r\nCLI_NAME_IN_ARCHIVE=\"code\"\r\n" + strings.Repeat("x", 5000), "exec"},
		{header + "SERVER_APP_NAME=\"code-server\"\nALLOW_CLIENT_DOWNLOAD=\"1\"\n", "classic"},
		{header + "QUALITY=\"insider\"\nCLI_NAME_IN_ARCHIVE=\"code-insiders\"\n", ""},
		{"echo hello\n", ""},
		{"", ""},
	} {
		r, got, mode := installerInput(iotest.OneByteReader(strings.NewReader(tc.input)), time.Second)
		b, err := io.ReadAll(r)
		r.Close()
		if err != nil || string(b) != tc.input || mode != tc.mode || mode != "" && got != id {
			t.Fatalf("prefix replay error for %q", tc.mode)
		}
	}
}

func TestDelayedBootstrapStream(t *testing.T) {
	src, w := io.Pipe()
	defer src.Close()
	r, commit, _ := installerInput(src, time.Millisecond)
	defer r.Close()
	go func() { _, _ = io.WriteString(w, "echo delayed\n"); w.Close() }()
	b, err := io.ReadAll(r)
	if err != nil || string(b) != "echo delayed\n" || commit != "" {
		t.Fatal("lost delayed stdin")
	}
}
