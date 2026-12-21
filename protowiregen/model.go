package protowiregen

import (
	"google.golang.org/protobuf/encoding/protowire"
	"google.golang.org/protobuf/reflect/protoreflect"
)

type helperFlags uint16

const (
	helperEndMsg helperFlags = 1 << iota
	helperString
	helperOptString
	helperBytes
	helperOptBytes
	helperVarint
	helperOptVarint
	helperOptFixed32
	helperOptFixed64
)

type fileModel struct {
	Package        string
	Header         string
	Exported       bool
	Helpers        helperFlags
	NeedsMath      bool
	NeedsProtowire bool
	HasDecodeCycle bool

	Enums        []enumModel
	EncodeFields []encodeFieldModel
	DecodeMsgs   []decodeMsgModel
}

type enumModel struct {
	FullName protoreflect.FullName
	Values   []enumValueModel
}

type enumValueModel struct {
	Name     string
	FullName protoreflect.FullName
	Number   protoreflect.EnumNumber
}

type encodeFieldKind int

const (
	encodeScalar encodeFieldKind = iota
	encodeMessage
	encodeGroup
	encodeMapScalar
	encodeMapMessage
)

type encodeFieldModel struct {
	Kind     encodeFieldKind
	FuncName string // appendX / beginX
	EndName  string // endX (for encodeGroup)
	FullName protoreflect.FullName
	Number   protoreflect.FieldNumber
	EmitZero bool
	Spec     kindSpec // scalar field or map value
	KeySpec  kindSpec // map key
}

type decodeFieldKind int

const (
	decodeScalar decodeFieldKind = iota
	decodeMessage
	decodeGroup
	decodeMapScalar
	decodeMapMessage
)

type decodeMsgModel struct {
	FullName       protoreflect.FullName
	StructName     string
	DecodeFuncName string // empty for non-root messages
	IntoFuncName   string
	DepthFuncName  string // non-empty only when the decode graph has a cycle
	Fields         []decodeFieldModel
}

type decodeFieldModel struct {
	Kind       decodeFieldKind
	FieldName  string
	FullName   protoreflect.FullName
	GoType     string
	Number     protoreflect.FieldNumber
	Repeated   bool
	Recursive  bool // singular message/group participating in a type cycle (uses *SubStruct)
	Spec       kindSpec
	KeySpec    kindSpec
	SubStruct  string
	SubIntoFn  string
	SubDepthFn string
}

// kindSpec describes how a scalar protoreflect.Kind maps to Go and protowire.
type kindSpec struct {
	Kind    protoreflect.Kind
	GoType  string
	WireNum protowire.Type
}

var kindSpecs = map[protoreflect.Kind]kindSpec{
	protoreflect.BoolKind:     {Kind: protoreflect.BoolKind, GoType: "bool", WireNum: protowire.VarintType},
	protoreflect.Int32Kind:    {Kind: protoreflect.Int32Kind, GoType: "int32", WireNum: protowire.VarintType},
	protoreflect.Int64Kind:    {Kind: protoreflect.Int64Kind, GoType: "int64", WireNum: protowire.VarintType},
	protoreflect.Uint32Kind:   {Kind: protoreflect.Uint32Kind, GoType: "uint32", WireNum: protowire.VarintType},
	protoreflect.Uint64Kind:   {Kind: protoreflect.Uint64Kind, GoType: "uint64", WireNum: protowire.VarintType},
	protoreflect.Sint32Kind:   {Kind: protoreflect.Sint32Kind, GoType: "int32", WireNum: protowire.VarintType},
	protoreflect.Sint64Kind:   {Kind: protoreflect.Sint64Kind, GoType: "int64", WireNum: protowire.VarintType},
	protoreflect.Fixed32Kind:  {Kind: protoreflect.Fixed32Kind, GoType: "uint32", WireNum: protowire.Fixed32Type},
	protoreflect.Sfixed32Kind: {Kind: protoreflect.Sfixed32Kind, GoType: "int32", WireNum: protowire.Fixed32Type},
	protoreflect.Fixed64Kind:  {Kind: protoreflect.Fixed64Kind, GoType: "uint64", WireNum: protowire.Fixed64Type},
	protoreflect.Sfixed64Kind: {Kind: protoreflect.Sfixed64Kind, GoType: "int64", WireNum: protowire.Fixed64Type},
	protoreflect.FloatKind:    {Kind: protoreflect.FloatKind, GoType: "float32", WireNum: protowire.Fixed32Type},
	protoreflect.DoubleKind:   {Kind: protoreflect.DoubleKind, GoType: "float64", WireNum: protowire.Fixed64Type},
	protoreflect.StringKind:   {Kind: protoreflect.StringKind, GoType: "string", WireNum: protowire.BytesType},
	protoreflect.BytesKind:    {Kind: protoreflect.BytesKind, GoType: "[]byte", WireNum: protowire.BytesType},
	protoreflect.EnumKind:     {Kind: protoreflect.EnumKind, GoType: "int32", WireNum: protowire.VarintType},
}

func (s kindSpec) packable() bool {
	return s.WireNum != protowire.BytesType
}

func (s kindSpec) wireTypeName() string {
	switch s.WireNum {
	case protowire.VarintType:
		return "protowire.VarintType"
	case protowire.Fixed32Type:
		return "protowire.Fixed32Type"
	case protowire.Fixed64Type:
		return "protowire.Fixed64Type"
	default:
		return "protowire.BytesType"
	}
}

func (s kindSpec) zeroCond(v string) string {
	switch s.Kind {
	case protoreflect.FloatKind:
		return "math.Float32bits(" + v + ") == 0"
	case protoreflect.DoubleKind:
		return "math.Float64bits(" + v + ") == 0"
	case protoreflect.StringKind:
		return v + ` == ""`
	case protoreflect.BytesKind:
		return "len(" + v + ") == 0"
	default:
		return v + " == 0"
	}
}

// uint64Expr converts a varint scalar expression to uint64 for varint helpers.
func (s kindSpec) uint64Expr(v string) string {
	switch s.Kind {
	case protoreflect.Uint64Kind:
		return v
	case protoreflect.Sint32Kind:
		return "protowire.EncodeZigZag(int64(" + v + "))"
	case protoreflect.Sint64Kind:
		return "protowire.EncodeZigZag(" + v + ")"
	default:
		return "uint64(" + v + ")"
	}
}

// fixed32Expr converts a 32-bit fixed/float scalar expression to uint32.
func (s kindSpec) fixed32Expr(v string) string {
	switch s.Kind {
	case protoreflect.Fixed32Kind:
		return v
	case protoreflect.Sfixed32Kind:
		return "uint32(" + v + ")"
	default:
		return "math.Float32bits(" + v + ")"
	}
}

// fixed64Expr converts a 64-bit fixed/double scalar expression to uint64.
func (s kindSpec) fixed64Expr(v string) string {
	switch s.Kind {
	case protoreflect.Fixed64Kind:
		return v
	case protoreflect.Sfixed64Kind:
		return "uint64(" + v + ")"
	default:
		return "math.Float64bits(" + v + ")"
	}
}

func (s kindSpec) consumeCall(buf string) string {
	switch s.Kind {
	case protoreflect.StringKind:
		return "protowire.ConsumeString(" + buf + ")"
	case protoreflect.BytesKind:
		return "protowire.ConsumeBytes(" + buf + ")"
	}
	switch s.WireNum {
	case protowire.VarintType:
		return "protowire.ConsumeVarint(" + buf + ")"
	case protowire.Fixed32Type:
		return "protowire.ConsumeFixed32(" + buf + ")"
	default:
		return "protowire.ConsumeFixed64(" + buf + ")"
	}
}

func (s kindSpec) assignExpr(v string) string {
	switch s.Kind {
	case protoreflect.BoolKind:
		return "protowire.DecodeBool(" + v + ")"
	case protoreflect.Int32Kind, protoreflect.Sfixed32Kind, protoreflect.EnumKind:
		return "int32(" + v + ")"
	case protoreflect.Int64Kind, protoreflect.Sfixed64Kind:
		return "int64(" + v + ")"
	case protoreflect.Uint32Kind:
		return "uint32(" + v + ")"
	case protoreflect.Sint32Kind:
		return "int32(protowire.DecodeZigZag(" + v + " & 0xffffffff))"
	case protoreflect.Sint64Kind:
		return "protowire.DecodeZigZag(" + v + ")"
	case protoreflect.FloatKind:
		return "math.Float32frombits(" + v + ")"
	case protoreflect.DoubleKind:
		return "math.Float64frombits(" + v + ")"
	case protoreflect.BytesKind:
		return "append([]byte(nil), " + v + "...)"
	default:
		return v
	}
}
