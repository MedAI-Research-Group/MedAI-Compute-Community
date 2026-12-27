package training

import _ "embed"

// Supervisor runs as the personal container user. Docker's inspect API
// represents a missing exit code as zero. Reserve a positive confirmation
// code for success, independent of any user-supplied script exit value.
//
//go:embed supervisor.py
var Supervisor string

func Outcome(code int, cancelRequested bool) string {
	switch code {
	case 42:
		return "success"
	case 43:
		if cancelRequested {
			return "cancelled"
		}
	case 44:
		return "failed"
	case 0:
		return "unknown"
	case 45:
		return "interrupted"
	default:
		if code > 0 && code < 128 {
			return "failed"
		}
	}
	return "interrupted"
}
