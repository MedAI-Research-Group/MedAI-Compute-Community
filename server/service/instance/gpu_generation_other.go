//go:build !linux

package instance

import "context"

func liveGPUGeneration(context.Context, string) bool { return false }
