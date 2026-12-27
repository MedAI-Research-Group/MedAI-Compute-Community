package instance

import (
	_ "embed"
	"encoding/json"
	"slices"
	"strings"
)

// Moby v27.0.0 profiles/seccomp/default.json, Apache-2.0, see seccomp/LICENSE.
// Keep the upstream allowlist. File owners must not be able to clear
// PROJINHERIT or change project IDs through either flags ioctl. Linux
// truncates ioctl commands to 32 bits and supports 32-bit compat encodings.
//
//go:embed seccomp/docker-default.json
var dockerDefault []byte

var storageProfile = func() string {
	var profile map[string]json.RawMessage
	if json.Unmarshal(dockerDefault, &profile) != nil {
		return ""
	}
	var rules []map[string]json.RawMessage
	if json.Unmarshal(profile["syscalls"], &rules) != nil {
		return ""
	}
	for _, rule := range rules {
		var names []string
		if json.Unmarshal(rule["names"], &names) != nil {
			return ""
		}
		if i := slices.Index(names, "ioctl"); i >= 0 {
			rule["names"], _ = json.Marshal(slices.Delete(names, i, i+1))
		}
	}
	// Emit disjoint masked prefixes of the low 16 bits (type and number).
	// Every path except FS_IOC_FSSETXATTR and FS_IOC_SETFLAGS is allowed.
	var allow func(uint32, uint32)
	allow = func(mask, bits uint32) {
		if 0x5820&mask == bits || 0x6602&mask == bits {
			if mask == 0xffff {
				return
			}
			next := mask + 1
			allow(mask|next, bits)
			allow(mask|next, bits|next)
			return
		}
		arg, _ := json.Marshal([]any{map[string]any{"index": 1, "value": mask, "valueTwo": bits, "op": "SCMP_CMP_MASKED_EQ"}})
		rules = append(rules, map[string]json.RawMessage{"names": json.RawMessage(`["ioctl"]`), "action": json.RawMessage(`"SCMP_ACT_ALLOW"`), "args": arg})
	}
	allow(0, 0)
	profile["syscalls"], _ = json.Marshal(rules)
	data, err := json.Marshal(profile)
	if err != nil {
		return ""
	}
	return "seccomp=" + string(data)
}()

func protectedStorageProfile(options []string) bool {
	for _, option := range options {
		if strings.HasPrefix(option, "seccomp=") {
			return storageProfile != "" && option == storageProfile
		}
	}
	return false
}
