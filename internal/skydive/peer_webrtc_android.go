//go:build android

package skydive

import "errors"

// WebRTCSupported reports whether pion/webrtc /realtime/sd transport is compiled in.
const WebRTCSupported = false

// NewWebRTCLink returns an error on Android builds where direct HTTP turn-driver mode is used.
func NewWebRTCLink(_ LinkEvents) (Link, error) {
	return nil, errors.New("WebRTC /realtime/sd transport is disabled on Android; use direct vision model mode")
}
