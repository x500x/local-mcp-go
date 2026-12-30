//go:build !darwin && !windows

package skydive

import "time"

func uptime() time.Duration { return time.Since(launched) }
