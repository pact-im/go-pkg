package main

import "strings"

type methodSpec struct {
	Name     string
	Params   string
	Results  string
	Delegate string
	CallArgs string
}

type ifaceSpec struct {
	Bit       int
	BitConst  string
	ShortName string
	Methods   []methodSpec
}

// optionalIfaces defines the 9 optional http.ResponseWriter interfaces in
// bit-order (bits 8 down to 0).
var optionalIfaces = []ifaceSpec{
	{
		Bit:       8,
		BitConst:  "bitFlusher",
		ShortName: "Flush",
		Methods: []methodSpec{{
			Name:     "Flush",
			Delegate: "flush",
		}},
	},
	{
		Bit:       7,
		BitConst:  "bitFlushError",
		ShortName: "FlushErr",
		Methods: []methodSpec{{
			Name:     "FlushError",
			Results:  "error",
			Delegate: "flushError",
		}},
	},
	{
		Bit:       6,
		BitConst:  "bitCloseNotifier",
		ShortName: "Close",
		Methods: []methodSpec{{
			Name:     "CloseNotify",
			Results:  "<-chan bool",
			Delegate: "closeNotify",
		}},
	},
	{
		Bit:       5,
		BitConst:  "bitHijacker",
		ShortName: "Hijack",
		Methods: []methodSpec{{
			Name:     "Hijack",
			Results:  "(net.Conn, *bufio.ReadWriter, error)",
			Delegate: "hijack",
		}},
	},
	{
		Bit:       4,
		BitConst:  "bitReaderFrom",
		ShortName: "ReadFrom",
		Methods: []methodSpec{{
			Name:     "ReadFrom",
			Params:   "src io.Reader",
			Results:  "(int64, error)",
			Delegate: "readFrom",
			CallArgs: "src",
		}},
	},
	{
		Bit:       3,
		BitConst:  "bitDeadliner",
		ShortName: "Deadline",
		Methods: []methodSpec{
			{
				Name:     "SetReadDeadline",
				Params:   "deadline time.Time",
				Results:  "error",
				Delegate: "setReadDeadline",
				CallArgs: "deadline",
			},
			{
				Name:     "SetWriteDeadline",
				Params:   "deadline time.Time",
				Results:  "error",
				Delegate: "setWriteDeadline",
				CallArgs: "deadline",
			},
		},
	},
	{
		Bit:       2,
		BitConst:  "bitFullDuplexEnabler",
		ShortName: "FullDuplex",
		Methods: []methodSpec{{
			Name:     "EnableFullDuplex",
			Results:  "error",
			Delegate: "enableFullDuplex",
		}},
	},
	{
		Bit:       1,
		BitConst:  "bitPusher",
		ShortName: "Push",
		Methods: []methodSpec{{
			Name:     "Push",
			Params:   "target string, opts *http.PushOptions",
			Results:  "error",
			Delegate: "push",
			CallArgs: "target, opts",
		}},
	},
	{
		Bit:       0,
		BitConst:  "bitStringWriter",
		ShortName: "WriteStr",
		Methods: []methodSpec{{
			Name:     "WriteString",
			Params:   "s string",
			Results:  "(int, error)",
			Delegate: "writeString",
			CallArgs: "s",
		}},
	},
}

func comboTypeName(combo int) string {
	var b strings.Builder
	b.WriteString("rw")
	for _, iface := range optionalIfaces {
		if combo&(1<<iface.Bit) != 0 {
			b.WriteString(iface.ShortName)
		}
	}
	return b.String()
}
