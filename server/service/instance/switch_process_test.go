package instance

import "testing"

func TestSwitchProcessClassification(t *testing.T) {
	for _, tc := range []struct {
		stat, name, args string
		idle             bool
	}{
		{"Ss+", "bash", "/bin/bash -l", true},
		{"Ss+", "sh", "-sh", true},
		{"Ss+", "bash", "bash -c train", false},
		{"Ss+", "bash", "bash script.sh", false},
		{"Ss+", "bash", "/tmp/bash -i", false},
		{"Ss+", "python3", "python3", false},
		{"Ss", "bash", "bash", false},
		{"Rs+", "bash", "bash", false},
		{"S+", "bash", "bash", false},
	} {
		if idleSwitchShell(tc.stat, tc.name, tc.args) != tc.idle {
			t.Errorf("misclassified %+v", tc)
		}
	}
	top := [][]string{{"1", "0", "docker-init"}, {"2", "1", "sleep"}, {"3", "0", "bash"}, {"4", "3", "python3"}, {"5", "0", "bash"}}
	detail := [][]string{{"1", "0", "Ss", "docker-init", "init"}, {"2", "1", "S", "sleep", "sleep infinity"}, {"3", "0", "Ss+", "bash", "bash"}, {"4", "3", "S+", "python3", "python3 private.py"}, {"5", "0", "Ss+", "bash", "/bin/bash -l"}}
	var p switchProcesses
	if !p.inspect(top, detail, "1", "sleep", true, nil, nil) || p.idle != 1 || len(p.blockers) != 2 || p.blockers[1].name != "python3" {
		t.Fatalf("shell with children must stay protected: %+v", p)
	}
	for _, bad := range [][][]string{detail[:4], append(detail[:4:4], detail[3]), append(detail[:4:4], []string{"6", "0", "Ss+", "bash", "bash"})} {
		var sample switchProcesses
		if sample.inspect(top, bad, "1", "sleep", true, nil, nil) {
			t.Fatal("inconsistent process snapshot accepted")
		}
	}
}
