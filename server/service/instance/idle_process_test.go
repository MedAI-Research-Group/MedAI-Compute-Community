package instance

import "testing"

func TestResidentEditor(t *testing.T) {
	const bin = "/home/member/.vscode-server/cli/servers/Stable-123/server/"
	rows := [][]string{{"42", "1", "sleep", "sleep infinity"}, {"44", "1", "node", bin + "node " + bin + "out/server-main.js --start-server"}, {"45", "44", "node", bin + "node " + bin + "out/bootstrap-fork --type=fileWatcher"}}
	if !residentEditor(rows, "42", "sleep", false, nil) {
		t.Fatal("idle server classified as training")
	}
	relay := append(rows, []string{"47", "1", "python3", "python3 -I -c relay"})
	if residentEditor(relay, "42", "sleep", false, nil) || !residentEditor(relay, "42", "sleep", false, map[string]bool{"47": true}) {
		t.Fatal("must verify relay PID")
	}
	for _, extra := range [][]string{{"46", "44", "python", "python train.py"}, {"46", "44", "bash", "bash -l"}, {"46", "44", "node", bin + "node train.js"}, {"46", "44", "sleep", "sleep 600"}, {"46", "44", "node", "node out/server-main.js"}} {
		if residentEditor(append(rows, extra), "42", "sleep", false, nil) {
			t.Fatal("ignored task", extra)
		}
	}
}
