package semconv

// Resource OpenTelemetry semantic convention attribute keys.
const (
	AttrTelemetrySDKName      = "telemetry.sdk.name"
	AttrTelemetrySDKLanguage  = "telemetry.sdk.language"
	AttrTelemetrySDKVersion   = "telemetry.sdk.version"
	AttrProcessRuntimeName    = "process.runtime.name"
	AttrProcessRuntimeVersion = "process.runtime.version"
)

// Resource OpenTelemetry semantic convention values.
const (
	TelemetrySDKLanguageGo = "go"
	ProcessRuntimeNameGo   = "go"
)
