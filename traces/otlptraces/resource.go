package otlptraces

import (
	"runtime"
	"runtime/debug"

	"go.pact.im/x/traces"
	"go.pact.im/x/traces/internal/semconv"
)

const (
	sdkName      = "go.pact.im/x/traces"
	develVersion = "(devel)"
)

// DefaultResource returns a fresh slice of standard OpenTelemetry SDK and Go
// runtime resource attributes (telemetry.sdk.* and process.runtime.*), safe to
// append service attributes such as service.name to.
func DefaultResource() []traces.Attr {
	return defaultResource(sdkVersion())
}

func defaultResource(version string) []traces.Attr {
	attrs := make([]traces.Attr, 0, 5)
	attrs = append(attrs,
		traces.String(semconv.AttrTelemetrySDKName, sdkName),
		traces.String(semconv.AttrTelemetrySDKLanguage, semconv.TelemetrySDKLanguageGo),
		traces.String(semconv.AttrProcessRuntimeName, semconv.ProcessRuntimeNameGo),
		traces.String(semconv.AttrProcessRuntimeVersion, runtime.Version()),
	)
	if version != "" {
		attrs = append(attrs, traces.String(semconv.AttrTelemetrySDKVersion, version))
	}
	return attrs
}

func sdkVersion() string {
	info, _ := debug.ReadBuildInfo()
	return moduleVersion(info, sdkName)
}

func moduleVersion(info *debug.BuildInfo, modPath string) string {
	if info == nil {
		return ""
	}
	if info.Main.Path == modPath && info.Main.Version != "" && info.Main.Version != develVersion {
		return info.Main.Version
	}
	for _, dep := range info.Deps {
		if dep.Path != modPath {
			continue
		}
		if dep.Replace != nil {
			dep = dep.Replace
		}
		if dep.Version != "" && dep.Version != develVersion {
			return dep.Version
		}
	}
	return ""
}
