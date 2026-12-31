package main

import (
	"github.com/egoist/mygo"

	"github.com/lidessen/ddup/internal/awake"
)

// Event names sent from the Go bridge to web pages. They are declared with
// mygo.NewEvent so `--generate-ts` includes them in the TypeScript client.
const (
	EventProgress    = "ddup:progress"
	EventTelemetry   = "ddup:telemetry"
	EventAwake       = "ddup:awake"
	EventNavigate    = "ddup:navigate"
	EventRunningApps = "ddup:running-apps"
)

var (
	progressEvent    = mygo.NewEvent[ProgressEventDTO](EventProgress)
	telemetryEvent   = mygo.NewEvent[TelemetryEventDTO](EventTelemetry)
	awakeEvent       = mygo.NewEvent[awake.Status](EventAwake)
	navigateEvent    = mygo.NewEvent[string](EventNavigate)
	runningAppsEvent = mygo.NewEvent[RunningAppsSnapshotDTO](EventRunningApps)
)

// broadcastEvent is the default bridge emitter: it fans an event out to every
// web page window. Telemetry is emitted window-by-window by the desktop host
// so it only reaches visible windows.
func broadcastEvent(name string, payload any) {
	switch name {
	case EventProgress:
		if p, ok := payload.(ProgressEventDTO); ok {
			_ = progressEvent.Broadcast(p)
		}
	case EventTelemetry:
		if p, ok := payload.(TelemetryEventDTO); ok {
			_ = telemetryEvent.Broadcast(p)
		}
	case EventAwake:
		if p, ok := payload.(awake.Status); ok {
			_ = awakeEvent.Broadcast(p)
		}
	case EventNavigate:
		if p, ok := payload.(string); ok {
			_ = navigateEvent.Broadcast(p)
		}
	case EventRunningApps:
		if p, ok := payload.(RunningAppsSnapshotDTO); ok {
			_ = runningAppsEvent.Broadcast(p)
		}
	}
}
