package otlptraces

import (
	"runtime"
	"runtime/debug"
	"testing"

	"go.pact.im/x/traces"
	"go.pact.im/x/traces/tracestest"
)

func TestDefaultResource(t *testing.T) {
	rec := traces.Record{Attrs: DefaultResource()}
	if v, _ := tracestest.Attr(rec, "telemetry.sdk.name"); v != "go.pact.im/x/traces" {
		t.Errorf("telemetry.sdk.name = %v", v)
	}
	if v, _ := tracestest.Attr(rec, "telemetry.sdk.language"); v != "go" {
		t.Errorf("telemetry.sdk.language = %v", v)
	}
	if v, _ := tracestest.Attr(rec, "process.runtime.name"); v != "go" {
		t.Errorf("process.runtime.name = %v", v)
	}
	if v, _ := tracestest.Attr(rec, "process.runtime.version"); v != runtime.Version() {
		t.Errorf("process.runtime.version = %v, want %q", v, runtime.Version())
	}

	versioned := traces.Record{Attrs: defaultResource("v1.2.3")}
	if v, _ := tracestest.Attr(versioned, "telemetry.sdk.version"); v != "v1.2.3" {
		t.Errorf("telemetry.sdk.version = %v, want v1.2.3", v)
	}
}

func TestModuleVersion(t *testing.T) {
	tests := []struct {
		name string
		info *debug.BuildInfo
		want string
	}{
		{
			name: "nil build info",
			info: nil,
			want: "",
		},
		{
			name: "main module version",
			info: &debug.BuildInfo{
				Main: debug.Module{Path: sdkName, Version: "v0.1.0"},
			},
			want: "v0.1.0",
		},
		{
			name: "main module devel ignored",
			info: &debug.BuildInfo{
				Main: debug.Module{Path: sdkName, Version: develVersion},
			},
			want: "",
		},
		{
			name: "dep version",
			info: &debug.BuildInfo{
				Deps: []*debug.Module{
					{Path: "example.com/other", Version: "v1.0.0"},
					{Path: sdkName, Version: "v0.0.28"},
				},
			},
			want: "v0.0.28",
		},
		{
			name: "dep with replace version",
			info: &debug.BuildInfo{
				Deps: []*debug.Module{
					{
						Path:    sdkName,
						Version: "v0.0.27",
						Replace: &debug.Module{Path: sdkName, Version: "v0.0.29"},
					},
				},
			},
			want: "v0.0.29",
		},
		{
			name: "dep with local replace devel",
			info: &debug.BuildInfo{
				Deps: []*debug.Module{
					{
						Path:    sdkName,
						Version: "v0.0.27",
						Replace: &debug.Module{Path: "../traces", Version: develVersion},
					},
				},
			},
			want: "",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := moduleVersion(tt.info, sdkName); got != tt.want {
				t.Fatalf("moduleVersion = %q, want %q", got, tt.want)
			}
		})
	}
}
