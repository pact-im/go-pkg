package protowiregen

import (
	"bytes"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"go/types"
	"math"
	"os"
	"slices"
	"strings"
	"testing"

	"google.golang.org/protobuf/encoding/protowire"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protodesc"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/types/descriptorpb"
	"google.golang.org/protobuf/types/dynamicpb"
)

// stubImporter resolves the only two packages protowiregen can import ("math"
// and "google.golang.org/protobuf/encoding/protowire") in memory without
// invoking go/importer (which spawns "go list" subprocesses via go/build).
type stubImporter map[string]string

func (m stubImporter) Import(path string) (*types.Package, error) {
	src, ok := m[path]
	if !ok {
		return nil, fmt.Errorf("unexpected import %q", path)
	}
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, path+".go", src, 0)
	if err != nil {
		return nil, err
	}
	return (&types.Config{}).Check(path, fset, []*ast.File{file}, nil)
}

var generatedPkgStubs = stubImporter{
	"math": `package math

func Float32bits(f float32) uint32
func Float32frombits(b uint32) float32
func Float64bits(f float64) uint64
func Float64frombits(b uint64) float64
`,
	"google.golang.org/protobuf/encoding/protowire": `package protowire

type Number int32
type Type int8

const (
	VarintType     Type = 0
	Fixed32Type    Type = 5
	Fixed64Type    Type = 1
	BytesType      Type = 2
	StartGroupType Type = 3
	EndGroupType   Type = 4
)

func AppendFixed32(b []byte, v uint32) []byte
func AppendFixed64(b []byte, v uint64) []byte
func EncodeZigZag(t int64) uint64
func DecodeZigZag(x uint64) int64
func DecodeBool(x uint64) bool
func ConsumeTag(b []byte) (Number, Type, int)
func ConsumeVarint(b []byte) (uint64, int)
func ConsumeFixed32(b []byte) (uint32, int)
func ConsumeFixed64(b []byte) (uint64, int)
func ConsumeBytes(b []byte) ([]byte, int)
func ConsumeString(b []byte) (string, int)
func ConsumeGroup(num Number, b []byte) ([]byte, int)
func ConsumeFieldValue(num Number, typ Type, b []byte) int
`,
}

func typeCheckGo(t *testing.T, name string, src []byte) {
	t.Helper()
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, name, src, parser.ParseComments)
	if err != nil {
		t.Fatalf("parse %s: %v\n%s", name, err, src)
	}
	conf := types.Config{Importer: generatedPkgStubs}
	if _, err := conf.Check(file.Name.Name, fset, []*ast.File{file}, nil); err != nil {
		t.Fatalf("typecheck %s: %v\n%s", name, err, src)
	}
}

func TestGenerate_Proto3OneofAndFiltering(t *testing.T) {
	fdp := &descriptorpb.FileDescriptorProto{
		Name:    proto.String("proto3_sample.proto"),
		Package: proto.String("sample"),
		Syntax:  proto.String("proto3"),
		EnumType: []*descriptorpb.EnumDescriptorProto{{
			Name: proto.String("Code"),
			Value: []*descriptorpb.EnumValueDescriptorProto{
				{Name: proto.String("CODE_UNSET"), Number: proto.Int32(0)},
				{Name: proto.String("CODE_OK"), Number: proto.Int32(1)},
				{Name: proto.String("CODE_ERROR"), Number: proto.Int32(2)},
			},
		}},
		MessageType: []*descriptorpb.DescriptorProto{{
			Name: proto.String("Event"),
			OneofDecl: []*descriptorpb.OneofDescriptorProto{
				{Name: proto.String("payload")},
			},
			Field: []*descriptorpb.FieldDescriptorProto{
				{Name: proto.String("name"), Number: proto.Int32(1), Label: descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum(), Type: descriptorpb.FieldDescriptorProto_TYPE_STRING.Enum()},
				{Name: proto.String("ignored"), Number: proto.Int32(2), Label: descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum(), Type: descriptorpb.FieldDescriptorProto_TYPE_STRING.Enum()},
				{Name: proto.String("text"), Number: proto.Int32(3), Label: descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum(), Type: descriptorpb.FieldDescriptorProto_TYPE_STRING.Enum(), OneofIndex: proto.Int32(0)},
				{Name: proto.String("code"), Number: proto.Int32(4), Label: descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum(), Type: descriptorpb.FieldDescriptorProto_TYPE_ENUM.Enum(), TypeName: proto.String(".sample.Code")},
				{Name: proto.String("flag"), Number: proto.Int32(5), Label: descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum(), Type: descriptorpb.FieldDescriptorProto_TYPE_BOOL.Enum()},
				{Name: proto.String("raw"), Number: proto.Int32(6), Label: descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum(), Type: descriptorpb.FieldDescriptorProto_TYPE_BYTES.Enum()},
				{Name: proto.String("f32"), Number: proto.Int32(7), Label: descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum(), Type: descriptorpb.FieldDescriptorProto_TYPE_FLOAT.Enum()},
				{Name: proto.String("f64"), Number: proto.Int32(8), Label: descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum(), Type: descriptorpb.FieldDescriptorProto_TYPE_DOUBLE.Enum()},
				// Multi-byte tag (>=16) fields exercising every proto3 zero-omission and multi-byte scalar branch.
				{Name: proto.String("big_str"), Number: proto.Int32(16), Label: descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum(), Type: descriptorpb.FieldDescriptorProto_TYPE_STRING.Enum()},
				{Name: proto.String("big_bytes"), Number: proto.Int32(17), Label: descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum(), Type: descriptorpb.FieldDescriptorProto_TYPE_BYTES.Enum()},
				{Name: proto.String("big_int"), Number: proto.Int32(18), Label: descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum(), Type: descriptorpb.FieldDescriptorProto_TYPE_INT64.Enum()},
				{Name: proto.String("big_f32"), Number: proto.Int32(19), Label: descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum(), Type: descriptorpb.FieldDescriptorProto_TYPE_FLOAT.Enum()},
				{Name: proto.String("big_f64"), Number: proto.Int32(20), Label: descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum(), Type: descriptorpb.FieldDescriptorProto_TYPE_DOUBLE.Enum()},
			},
		}},
	}
	fd, err := protodesc.NewFile(fdp, nil)
	if err != nil {
		t.Fatal(err)
	}
	eventMD := fd.Messages().ByName("Event")
	codeED := fd.Enums().ByName("Code")

	src, err := Generate(Config{
		Package: "sample",
		Header:  "Code generated by samplegen; DO NOT EDIT.",
		Encode:  []protoreflect.MessageDescriptor{eventMD},
		Decode:  []protoreflect.MessageDescriptor{eventMD},
		// Pass duplicate enum descriptor to verify dedup.
		Enums: []protoreflect.EnumDescriptor{codeED, codeED},
		IncludeField: func(fd protoreflect.FieldDescriptor) bool {
			return fd.Name() != "ignored"
		},
		IncludeEnumValue: func(vd protoreflect.EnumValueDescriptor) bool {
			return vd.Name() != "CODE_UNSET"
		},
	})
	if err != nil {
		t.Fatalf("Generate: %v", err)
	}
	typeCheckGo(t, "sample.go", src)
	code := string(src)

	if strings.Contains(code, "Ignored") || strings.Contains(code, "codeUnset") {
		t.Fatalf("filtered-out field or enum value appeared in generated code:\n%s", code)
	}
	// Regular proto3 scalar uses appendOptString.
	if !strings.Contains(code, "func appendEventName(b []byte, v string) []byte {\n\treturn appendOptString(") {
		t.Fatalf("expected appendOptString on proto3 scalar appendEventName:\n%s", code)
	}
	// Oneof branch uses appendString (must NOT omit empty string).
	if !strings.Contains(code, "func appendEventText(b []byte, v string) []byte {\n\treturn appendString(") {
		t.Fatalf("oneof appendEventText must use appendString:\n%s", code)
	}
	// Proto3 bool skips false.
	if !strings.Contains(code, "func appendEventFlag(b []byte, v bool) []byte {\n\tif !v {") {
		t.Fatalf("expected !v guard on proto3 bool appendEventFlag:\n%s", code)
	}
	// Multi-byte float/double preserves -0.0 via math.Float*bits.
	if !strings.Contains(code, "math.Float32bits(v) == 0") || !strings.Contains(code, "math.Float64bits(v) == 0") {
		t.Fatalf("expected Float32bits/Float64bits zero checks:\n%s", code)
	}
}

func TestGenerate_Exported(t *testing.T) {
	fd := allKindsFileDescriptor(t)
	subMD := fd.Messages().ByName("Sub")
	enumED := fd.Enums().ByName("KindEnum")

	src, err := Generate(Config{
		Package:  "wire",
		Exported: true,
		Encode:   []protoreflect.MessageDescriptor{subMD},
		Decode:   []protoreflect.MessageDescriptor{subMD},
		Enums:    []protoreflect.EnumDescriptor{enumED},
	})
	if err != nil {
		t.Fatalf("Generate: %v", err)
	}
	typeCheckGo(t, "wire.go", src)
	code := string(src)
	for _, want := range []string{
		"KindOne  = 1",
		"func AppendSubLabel(",
		"type Sub struct",
		"func DecodeSub(",
		"func DecodeSubInto(",
	} {
		if !strings.Contains(code, want) {
			t.Errorf("exported generated code missing %q", want)
		}
	}
}

func TestGenerate_NameCollisionsAndOverrides(t *testing.T) {
	fdp := &descriptorpb.FileDescriptorProto{
		Name:    proto.String("collision.proto"),
		Package: proto.String("col"),
		Syntax:  proto.String("proto3"),
		MessageType: []*descriptorpb.DescriptorProto{
			{
				Name: proto.String("Root"),
				Field: []*descriptorpb.FieldDescriptorProto{
					{Name: proto.String("alpha"), Number: proto.Int32(1), Label: descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum(), Type: descriptorpb.FieldDescriptorProto_TYPE_MESSAGE.Enum(), TypeName: proto.String(".col.Alpha")},
					{Name: proto.String("beta"), Number: proto.Int32(2), Label: descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum(), Type: descriptorpb.FieldDescriptorProto_TYPE_MESSAGE.Enum(), TypeName: proto.String(".col.Beta")},
				},
			},
			{
				Name: proto.String("Alpha"),
				EnumType: []*descriptorpb.EnumDescriptorProto{{
					Name: proto.String("E1"),
					Value: []*descriptorpb.EnumValueDescriptorProto{
						{Name: proto.String("OK_VAL"), Number: proto.Int32(0)},
					},
				}},
				Field: []*descriptorpb.FieldDescriptorProto{
					{Name: proto.String("item"), Number: proto.Int32(1), Label: descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum(), Type: descriptorpb.FieldDescriptorProto_TYPE_MESSAGE.Enum(), TypeName: proto.String(".col.Alpha.Item")},
				},
				NestedType: []*descriptorpb.DescriptorProto{{
					Name: proto.String("Item"),
					Field: []*descriptorpb.FieldDescriptorProto{
						{Name: proto.String("v"), Number: proto.Int32(1), Label: descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum(), Type: descriptorpb.FieldDescriptorProto_TYPE_STRING.Enum()},
					},
				}},
			},
			{
				Name: proto.String("Beta"),
				EnumType: []*descriptorpb.EnumDescriptorProto{{
					Name: proto.String("E2"),
					Value: []*descriptorpb.EnumValueDescriptorProto{
						{Name: proto.String("OK_VAL"), Number: proto.Int32(0)},
					},
				}},
				Field: []*descriptorpb.FieldDescriptorProto{
					{Name: proto.String("item"), Number: proto.Int32(1), Label: descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum(), Type: descriptorpb.FieldDescriptorProto_TYPE_MESSAGE.Enum(), TypeName: proto.String(".col.Beta.Item")},
				},
				NestedType: []*descriptorpb.DescriptorProto{{
					Name: proto.String("Item"),
					Field: []*descriptorpb.FieldDescriptorProto{
						{Name: proto.String("v"), Number: proto.Int32(1), Label: descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum(), Type: descriptorpb.FieldDescriptorProto_TYPE_INT32.Enum()},
					},
				}},
			},
			{
				Name: proto.String("FieldDup"),
				Field: []*descriptorpb.FieldDescriptorProto{
					{Name: proto.String("foo_bar"), Number: proto.Int32(1), Label: descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum(), Type: descriptorpb.FieldDescriptorProto_TYPE_STRING.Enum()},
					{Name: proto.String("fooBar"), Number: proto.Int32(2), Label: descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum(), Type: descriptorpb.FieldDescriptorProto_TYPE_STRING.Enum()},
				},
			},
		},
	}
	fd, err := protodesc.NewFile(fdp, nil)
	if err != nil {
		t.Fatal(err)
	}
	rootMD := fd.Messages().ByName("Root")
	e1 := fd.Messages().ByName("Alpha").Enums().ByName("E1")
	e2 := fd.Messages().ByName("Beta").Enums().ByName("E2")
	fieldDupMD := fd.Messages().ByName("FieldDup")

	t.Run("Encode message collision resolved via MessageName", func(t *testing.T) {
		if _, err := Generate(Config{Package: "col", Encode: []protoreflect.MessageDescriptor{rootMD}}); err == nil || !strings.Contains(err.Error(), "collision") {
			t.Fatalf("expected collision error, got %v", err)
		}
		src, err := Generate(Config{
			Package: "col",
			Encode:  []protoreflect.MessageDescriptor{rootMD},
			Decode:  []protoreflect.MessageDescriptor{rootMD},
			MessageName: func(md protoreflect.MessageDescriptor) string {
				switch md.FullName() {
				case "col.Alpha.Item":
					return "AlphaItem"
				case "col.Beta.Item":
					return "BetaItem"
				default:
					return ""
				}
			},
		})
		if err != nil {
			t.Fatalf("Generate with MessageName failed: %v", err)
		}
		typeCheckGo(t, "col.go", src)
	})

	t.Run("Decode-only collision", func(t *testing.T) {
		if _, err := Generate(Config{Package: "col", Decode: []protoreflect.MessageDescriptor{rootMD}}); err == nil || !strings.Contains(err.Error(), "collision") {
			t.Fatalf("expected decode collision error, got %v", err)
		}
	})

	t.Run("Enum collision resolved via EnumValueName", func(t *testing.T) {
		if _, err := Generate(Config{Package: "col", Enums: []protoreflect.EnumDescriptor{e1, e2}}); err == nil || !strings.Contains(err.Error(), "EnumValueName") {
			t.Fatalf("expected enum collision error, got %v", err)
		}
		src, err := Generate(Config{
			Package: "col",
			Enums:   []protoreflect.EnumDescriptor{e1, e2},
			EnumValueName: func(vd protoreflect.EnumValueDescriptor) string {
				return string(vd.Parent().Name()) + "OKVal"
			},
		})
		if err != nil {
			t.Fatalf("Generate with EnumValueName failed: %v", err)
		}
		typeCheckGo(t, "enums.go", src)
	})

	t.Run("Struct field collision resolved via FieldName", func(t *testing.T) {
		if _, err := Generate(Config{Package: "col", Decode: []protoreflect.MessageDescriptor{fieldDupMD}}); err == nil || !strings.Contains(err.Error(), "FieldName") {
			t.Fatalf("expected struct field collision error, got %v", err)
		}
		src, err := Generate(Config{
			Package: "col",
			Encode:  []protoreflect.MessageDescriptor{fieldDupMD},
			Decode:  []protoreflect.MessageDescriptor{fieldDupMD},
			FieldName: func(fd protoreflect.FieldDescriptor) string {
				if fd.Name() == "fooBar" {
					return "FooBarCamel"
				}
				return ""
			},
		})
		if err != nil {
			t.Fatalf("Generate with FieldName failed: %v", err)
		}
		typeCheckGo(t, "fielddup.go", src)
	})

	t.Run("Group EndName, DecodeFuncName, IntoFuncName, and helper collisions", func(t *testing.T) {
		allFD := allKindsFileDescriptor(t)
		allMD := allFD.Messages().ByName("AllKinds")
		subMD := allFD.Messages().ByName("Sub")
		// Enum colliding with group's endAllKindsMygroup.
		if _, err := Generate(Config{
			Package: "col",
			Encode:  []protoreflect.MessageDescriptor{allMD},
			Enums:   []protoreflect.EnumDescriptor{e1},
			EnumValueName: func(protoreflect.EnumValueDescriptor) string {
				return "EndAllKindsMygroup"
			},
		}); err == nil || !strings.Contains(err.Error(), "collision") {
			t.Fatalf("expected group end collision, got %v", err)
		}
		// Enum colliding with decodeSubInto.
		if _, err := Generate(Config{
			Package: "col",
			Decode:  []protoreflect.MessageDescriptor{subMD},
			Enums:   []protoreflect.EnumDescriptor{e1},
			EnumValueName: func(protoreflect.EnumValueDescriptor) string {
				return "DecodeSubInto"
			},
		}); err == nil || !strings.Contains(err.Error(), "collision") {
			t.Fatalf("expected DecodeInto collision, got %v", err)
		}
		// Enum colliding with decodeSub.
		if _, err := Generate(Config{
			Package: "col",
			Decode:  []protoreflect.MessageDescriptor{subMD},
			Enums:   []protoreflect.EnumDescriptor{e1},
			EnumValueName: func(protoreflect.EnumValueDescriptor) string {
				return "DecodeSub"
			},
		}); err == nil || !strings.Contains(err.Error(), "collision") {
			t.Fatalf("expected Decode collision, got %v", err)
		}
		// Enum colliding with endMessage helper.
		if _, err := Generate(Config{
			Package: "col",
			Encode:  []protoreflect.MessageDescriptor{allMD},
			Enums:   []protoreflect.EnumDescriptor{e1},
			EnumValueName: func(protoreflect.EnumValueDescriptor) string {
				return "EndMessage"
			},
		}); err == nil || !strings.Contains(err.Error(), "collision") {
			t.Fatalf("expected helper collision, got %v", err)
		}
	})
}

func allKindsFileDescriptor(t *testing.T) protoreflect.FileDescriptor {
	t.Helper()
	fdp := &descriptorpb.FileDescriptorProto{
		Name:    proto.String("allkinds.proto"),
		Package: proto.String("testpkg"),
		Syntax:  proto.String("proto2"),
		EnumType: []*descriptorpb.EnumDescriptorProto{{
			Name: proto.String("KindEnum"),
			Value: []*descriptorpb.EnumValueDescriptorProto{
				{Name: proto.String("KIND_ZERO"), Number: proto.Int32(0)},
				{Name: proto.String("KIND_ONE"), Number: proto.Int32(1)},
			},
		}},
		MessageType: []*descriptorpb.DescriptorProto{
			{
				Name: proto.String("Sub"),
				Field: []*descriptorpb.FieldDescriptorProto{
					{Name: proto.String("label"), Number: proto.Int32(1), Label: descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum(), Type: descriptorpb.FieldDescriptorProto_TYPE_STRING.Enum()},
				},
			},
			{
				Name: proto.String("AllKinds"),
				Field: []*descriptorpb.FieldDescriptorProto{
					{Name: proto.String("f_bool"), Number: proto.Int32(1), Label: descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum(), Type: descriptorpb.FieldDescriptorProto_TYPE_BOOL.Enum()},
					{Name: proto.String("f_int32"), Number: proto.Int32(2), Label: descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum(), Type: descriptorpb.FieldDescriptorProto_TYPE_INT32.Enum()},
					{Name: proto.String("f_int64"), Number: proto.Int32(3), Label: descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum(), Type: descriptorpb.FieldDescriptorProto_TYPE_INT64.Enum()},
					{Name: proto.String("f_uint32"), Number: proto.Int32(4), Label: descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum(), Type: descriptorpb.FieldDescriptorProto_TYPE_UINT32.Enum()},
					{Name: proto.String("f_uint64"), Number: proto.Int32(5), Label: descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum(), Type: descriptorpb.FieldDescriptorProto_TYPE_UINT64.Enum()},
					{Name: proto.String("f_sint32"), Number: proto.Int32(6), Label: descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum(), Type: descriptorpb.FieldDescriptorProto_TYPE_SINT32.Enum()},
					{Name: proto.String("f_sint64"), Number: proto.Int32(7), Label: descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum(), Type: descriptorpb.FieldDescriptorProto_TYPE_SINT64.Enum()},
					{Name: proto.String("f_fixed32"), Number: proto.Int32(8), Label: descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum(), Type: descriptorpb.FieldDescriptorProto_TYPE_FIXED32.Enum()},
					{Name: proto.String("f_sfixed32"), Number: proto.Int32(9), Label: descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum(), Type: descriptorpb.FieldDescriptorProto_TYPE_SFIXED32.Enum()},
					{Name: proto.String("f_fixed64"), Number: proto.Int32(10), Label: descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum(), Type: descriptorpb.FieldDescriptorProto_TYPE_FIXED64.Enum()},
					{Name: proto.String("f_sfixed64"), Number: proto.Int32(11), Label: descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum(), Type: descriptorpb.FieldDescriptorProto_TYPE_SFIXED64.Enum()},
					{Name: proto.String("f_float"), Number: proto.Int32(12), Label: descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum(), Type: descriptorpb.FieldDescriptorProto_TYPE_FLOAT.Enum()},
					{Name: proto.String("f_double"), Number: proto.Int32(13), Label: descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum(), Type: descriptorpb.FieldDescriptorProto_TYPE_DOUBLE.Enum()},
					{Name: proto.String("f_string"), Number: proto.Int32(14), Label: descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum(), Type: descriptorpb.FieldDescriptorProto_TYPE_STRING.Enum()},
					{Name: proto.String("f_bytes"), Number: proto.Int32(15), Label: descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum(), Type: descriptorpb.FieldDescriptorProto_TYPE_BYTES.Enum()},
					{Name: proto.String("f_enum"), Number: proto.Int32(16), Label: descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum(), Type: descriptorpb.FieldDescriptorProto_TYPE_ENUM.Enum(), TypeName: proto.String(".testpkg.KindEnum")},
					{Name: proto.String("rep_int64"), Number: proto.Int32(17), Label: descriptorpb.FieldDescriptorProto_LABEL_REPEATED.Enum(), Type: descriptorpb.FieldDescriptorProto_TYPE_INT64.Enum()},
					{Name: proto.String("rep_str"), Number: proto.Int32(18), Label: descriptorpb.FieldDescriptorProto_LABEL_REPEATED.Enum(), Type: descriptorpb.FieldDescriptorProto_TYPE_STRING.Enum()},
					{Name: proto.String("rep_sub"), Number: proto.Int32(19), Label: descriptorpb.FieldDescriptorProto_LABEL_REPEATED.Enum(), Type: descriptorpb.FieldDescriptorProto_TYPE_MESSAGE.Enum(), TypeName: proto.String(".testpkg.Sub")},
					{Name: proto.String("scalar_map"), Number: proto.Int32(20), Label: descriptorpb.FieldDescriptorProto_LABEL_REPEATED.Enum(), Type: descriptorpb.FieldDescriptorProto_TYPE_MESSAGE.Enum(), TypeName: proto.String(".testpkg.AllKinds.ScalarMapEntry")},
					{Name: proto.String("msg_map"), Number: proto.Int32(21), Label: descriptorpb.FieldDescriptorProto_LABEL_REPEATED.Enum(), Type: descriptorpb.FieldDescriptorProto_TYPE_MESSAGE.Enum(), TypeName: proto.String(".testpkg.AllKinds.MsgMapEntry")},
					{Name: proto.String("mygroup"), Number: proto.Int32(22), Label: descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum(), Type: descriptorpb.FieldDescriptorProto_TYPE_GROUP.Enum(), TypeName: proto.String(".testpkg.AllKinds.MyGroup")},
					{Name: proto.String("repgroup"), Number: proto.Int32(23), Label: descriptorpb.FieldDescriptorProto_LABEL_REPEATED.Enum(), Type: descriptorpb.FieldDescriptorProto_TYPE_GROUP.Enum(), TypeName: proto.String(".testpkg.AllKinds.RepGroup")},
					{Name: proto.String("rep_fixed32"), Number: proto.Int32(24), Label: descriptorpb.FieldDescriptorProto_LABEL_REPEATED.Enum(), Type: descriptorpb.FieldDescriptorProto_TYPE_FIXED32.Enum()},
					{Name: proto.String("rep_fixed64"), Number: proto.Int32(25), Label: descriptorpb.FieldDescriptorProto_LABEL_REPEATED.Enum(), Type: descriptorpb.FieldDescriptorProto_TYPE_FIXED64.Enum()},
				},
				NestedType: []*descriptorpb.DescriptorProto{
					{
						Name:    proto.String("ScalarMapEntry"),
						Options: &descriptorpb.MessageOptions{MapEntry: proto.Bool(true)},
						Field: []*descriptorpb.FieldDescriptorProto{
							{Name: proto.String("key"), Number: proto.Int32(1), Label: descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum(), Type: descriptorpb.FieldDescriptorProto_TYPE_STRING.Enum()},
							{Name: proto.String("value"), Number: proto.Int32(2), Label: descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum(), Type: descriptorpb.FieldDescriptorProto_TYPE_INT64.Enum()},
						},
					},
					{
						Name:    proto.String("MsgMapEntry"),
						Options: &descriptorpb.MessageOptions{MapEntry: proto.Bool(true)},
						Field: []*descriptorpb.FieldDescriptorProto{
							{Name: proto.String("key"), Number: proto.Int32(1), Label: descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum(), Type: descriptorpb.FieldDescriptorProto_TYPE_INT32.Enum()},
							{Name: proto.String("value"), Number: proto.Int32(2), Label: descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum(), Type: descriptorpb.FieldDescriptorProto_TYPE_MESSAGE.Enum(), TypeName: proto.String(".testpkg.Sub")},
						},
					},
					{
						Name: proto.String("MyGroup"),
						Field: []*descriptorpb.FieldDescriptorProto{
							{Name: proto.String("tag"), Number: proto.Int32(1), Label: descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum(), Type: descriptorpb.FieldDescriptorProto_TYPE_STRING.Enum()},
						},
					},
					{
						Name: proto.String("RepGroup"),
						Field: []*descriptorpb.FieldDescriptorProto{
							{Name: proto.String("n"), Number: proto.Int32(1), Label: descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum(), Type: descriptorpb.FieldDescriptorProto_TYPE_INT32.Enum()},
						},
					},
				},
			},
		},
	}
	fd, err := protodesc.NewFile(fdp, nil)
	if err != nil {
		t.Fatalf("protodesc.NewFile: %v", err)
	}
	return fd
}

func allKindsConfig(t *testing.T) Config {
	t.Helper()
	fd := allKindsFileDescriptor(t)
	return Config{
		Package: "protowiregen",
		Header:  "Code generated by TestGenerate_AllKindsUpToDate; DO NOT EDIT.",
		Encode:  []protoreflect.MessageDescriptor{fd.Messages().ByName("AllKinds")},
		Decode:  []protoreflect.MessageDescriptor{fd.Messages().ByName("AllKinds")},
		Enums:   []protoreflect.EnumDescriptor{fd.Enums().ByName("KindEnum")},
		MessageName: func(md protoreflect.MessageDescriptor) string {
			if md.Name() == "Sub" {
				return "SubItem"
			}
			return ""
		},
	}
}

func TestGenerate_AllKindsUpToDate(t *testing.T) {
	got, err := Generate(allKindsConfig(t))
	if err != nil {
		t.Fatalf("Generate: %v", err)
	}
	const path = "allkindswire_test.go"
	if os.Getenv("UPDATE_GOLDEN") == "1" {
		if err := os.WriteFile(path, got, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	if !bytes.Equal(got, want) {
		t.Fatalf("%s is out of date; re-run with UPDATE_GOLDEN=1", path)
	}
}

func TestAllKinds_RoundTrip(t *testing.T) {
	fd := allKindsFileDescriptor(t)
	allMD := fd.Messages().ByName("AllKinds")

	var b []byte
	b = appendAllKindsFBool(b, true)
	b = appendAllKindsFInt32(b, -12)
	b = appendAllKindsFInt64(b, -3456789)
	b = appendAllKindsFUint32(b, 42)
	b = appendAllKindsFUint64(b, 9999999999)
	b = appendAllKindsFSint32(b, -77)
	b = appendAllKindsFSint64(b, -888888)
	b = appendAllKindsFFixed32(b, 0x12345678)
	b = appendAllKindsFSfixed32(b, -99)
	b = appendAllKindsFFixed64(b, 0x1122334455667788)
	b = appendAllKindsFSfixed64(b, -1234567890)
	b = appendAllKindsFFloat(b, float32(math.Copysign(0, -1))) // -0.0 preserved
	b = appendAllKindsFDouble(b, 3.25)
	b = appendAllKindsFString(b, strings.Repeat("h", 200)) // >128 B exercises multi-byte varint length
	b = appendAllKindsFBytes(b, bytes.Repeat([]byte{0xde, 0xad}, 100))
	b = appendAllKindsFEnum(b, kindOne)

	b = appendAllKindsRepInt64(b, 10)
	var packed []byte
	packed = protowire.AppendVarint(packed, 20)
	packed = protowire.AppendVarint(packed, 30)
	b = protowire.AppendTag(b, 17, protowire.BytesType)
	b = protowire.AppendBytes(b, packed)

	b = appendAllKindsRepStr(b, "a")
	b = appendAllKindsRepStr(b, "b")

	// Nested message > 16 KiB exercises 3-byte varint expansion in endMessage.
	largeLabel := strings.Repeat("x", 17000)
	var pos int
	b, pos = beginAllKindsRepSub(b)
	b = appendSubItemLabel(b, largeLabel)
	b = endMessage(b, pos)

	b = appendAllKindsScalarMapEntry(b, "k1", 100)
	b = appendAllKindsScalarMapEntry(b, "k2", -200)

	var entryPos, valPos int
	b, entryPos, valPos = beginAllKindsMsgMapEntry(b, 7)
	b = appendSubItemLabel(b, "seven")
	b = endMessage(endMessage(b, valPos), entryPos)

	b = beginAllKindsMygroup(b)
	b = appendMyGroupTag(b, "grp")
	b = endAllKindsMygroup(b)

	b = beginAllKindsRepgroup(b)
	b = appendRepGroupN(b, 1)
	b = endAllKindsRepgroup(b)
	b = beginAllKindsRepgroup(b)
	b = appendRepGroupN(b, 2)
	b = endAllKindsRepgroup(b)

	// Packed fixed32 and fixed64 exercise pre-grow paths in decodeAllKindsInto.
	var p32, p64 []byte
	p32 = protowire.AppendFixed32(p32, 11)
	p32 = protowire.AppendFixed32(p32, 22)
	b = protowire.AppendTag(b, 24, protowire.BytesType)
	b = protowire.AppendBytes(b, p32)
	p64 = protowire.AppendFixed64(p64, 111)
	p64 = protowire.AppendFixed64(p64, 222)
	b = protowire.AppendTag(b, 25, protowire.BytesType)
	b = protowire.AppendBytes(b, p64)

	// Unknown field + wrong wire type for known field must be skipped cleanly.
	b = protowire.AppendTag(b, 99, protowire.VarintType)
	b = protowire.AppendVarint(b, 12345)
	b = protowire.AppendTag(b, 1, protowire.Fixed64Type) // field 1 is bool (Varint), not Fixed64
	b = protowire.AppendFixed64(b, 0)

	dyn := dynamicpb.NewMessage(allMD)
	if err := proto.Unmarshal(b, dyn); err != nil {
		t.Fatalf("official dynamicpb proto.Unmarshal failed: %v", err)
	}
	officialBytes, err := proto.Marshal(dyn)
	if err != nil {
		t.Fatalf("official proto.Marshal failed: %v", err)
	}
	got, ok := decodeAllKinds(officialBytes)
	if !ok {
		t.Fatal("decodeAllKinds(officialBytes) returned ok=false")
	}

	if !got.FBool || got.FInt32 != -12 || got.FInt64 != -3456789 ||
		got.FUint32 != 42 || got.FUint64 != 9999999999 ||
		got.FSint32 != -77 || got.FSint64 != -888888 ||
		got.FFixed32 != 0x12345678 || got.FSfixed32 != -99 ||
		got.FFixed64 != 0x1122334455667788 || got.FSfixed64 != -1234567890 ||
		math.Float32bits(got.FFloat) != math.Float32bits(float32(math.Copysign(0, -1))) ||
		got.FDouble != 3.25 ||
		got.FString != strings.Repeat("h", 200) ||
		!bytes.Equal(got.FBytes, bytes.Repeat([]byte{0xde, 0xad}, 100)) ||
		got.FEnum != kindOne {
		t.Fatalf("scalar round-trip mismatch: %+v", got)
	}
	if !slices.Equal(got.RepInt64, []int64{10, 20, 30}) {
		t.Fatalf("RepInt64 = %v, want [10 20 30]", got.RepInt64)
	}
	if !slices.Equal(got.RepStr, []string{"a", "b"}) {
		t.Fatalf("RepStr = %v, want [a b]", got.RepStr)
	}
	if len(got.RepSub) != 1 || got.RepSub[0].Label != largeLabel {
		t.Fatalf("RepSub len=%d label_len=%d", len(got.RepSub), len(got.RepSub[0].Label))
	}
	if got.ScalarMap["k1"] != 100 || got.ScalarMap["k2"] != -200 {
		t.Fatalf("ScalarMap = %+v", got.ScalarMap)
	}
	if got.MsgMap[7].Label != "seven" {
		t.Fatalf("MsgMap = %+v", got.MsgMap)
	}
	if got.Mygroup.Tag != "grp" {
		t.Fatalf("Mygroup = %+v", got.Mygroup)
	}
	if len(got.Repgroup) != 2 || got.Repgroup[0].N != 1 || got.Repgroup[1].N != 2 {
		t.Fatalf("Repgroup = %+v", got.Repgroup)
	}
	if !slices.Equal(got.RepFixed32, []uint32{11, 22}) || !slices.Equal(got.RepFixed64, []uint64{111, 222}) {
		t.Fatalf("RepFixed = (%v, %v)", got.RepFixed32, got.RepFixed64)
	}

	gotDirect, ok := decodeAllKinds(b)
	if !ok || !slices.Equal(gotDirect.RepInt64, []int64{10, 20, 30}) {
		t.Fatalf("direct decode failed: ok=%v rep=%v", ok, gotDirect.RepInt64)
	}

	// Malformed wire inputs must return ok=false cleanly.
	malformed := [][]byte{
		{0x80},                              // truncated tag
		{0x08, 0x80},                        // truncated varint on field 1
		{0x72, 0x10, 'a'},                   // truncated string on field 14
		{0x9a, 0x01, 0x05, 0x0a, 0x10, 'x'}, // nested Sub with truncated string
		{0xc2, 0x01, 0x02, 0x01, 0x02},      // truncated packed fixed32 (2 bytes)
	}
	for i, bad := range malformed {
		if _, ok := decodeAllKinds(bad); ok {
			t.Errorf("malformed[%d] decoded with ok=true", i)
		}
	}

	// Over-32-bit sint32 varints must be masked to 32 bits before ZigZag decoding,
	// matching google.golang.org/protobuf.
	for _, tc := range []struct {
		raw  uint64
		want int32
	}{
		{0x1_0000_0000, 0},
		{0x1_0000_0001, -1},
	} {
		var wire []byte
		wire = protowire.AppendTag(wire, 6, protowire.VarintType)
		wire = protowire.AppendVarint(wire, tc.raw)
		dec, ok := decodeAllKinds(wire)
		if !ok || dec.FSint32 != tc.want {
			t.Fatalf("sint32(0x%x) = (%d, %v), want (%d, true)", tc.raw, dec.FSint32, ok, tc.want)
		}
	}
}

func TestGenerate_Errors(t *testing.T) {
	fd := allKindsFileDescriptor(t)
	subMD := fd.Messages().ByName("Sub")
	enumED := fd.Enums().ByName("KindEnum")

	cases := []struct {
		name string
		cfg  Config
	}{
		{"empty Package", Config{}},
		{"blank Package", Config{Package: "_"}},
		{"keyword Package", Config{Package: "func"}},
		{"invalid Package", Config{Package: "123bad"}},
		{"multiline Header", Config{Package: "p", Header: "line1\nline2"}},
		{"nil Encode", Config{Package: "p", Encode: []protoreflect.MessageDescriptor{nil}}},
		{"nil Decode", Config{Package: "p", Decode: []protoreflect.MessageDescriptor{nil}}},
		{"nil Enum", Config{Package: "p", Enums: []protoreflect.EnumDescriptor{nil}}},
		{"keyword MessageName", Config{
			Package:     "p",
			Decode:      []protoreflect.MessageDescriptor{subMD},
			MessageName: func(protoreflect.MessageDescriptor) string { return "Type" },
		}},
		{"blank MessageName", Config{
			Package:     "p",
			Decode:      []protoreflect.MessageDescriptor{subMD},
			MessageName: func(protoreflect.MessageDescriptor) string { return "_" },
		}},
		{"init MessageName", Config{
			Package:     "p",
			Decode:      []protoreflect.MessageDescriptor{subMD},
			MessageName: func(protoreflect.MessageDescriptor) string { return "Init" },
		}},
		{"main MessageName in package main", Config{
			Package:     "main",
			Decode:      []protoreflect.MessageDescriptor{subMD},
			MessageName: func(protoreflect.MessageDescriptor) string { return "Main" },
		}},
		{"protowire import collision", Config{
			Package:     "p",
			Decode:      []protoreflect.MessageDescriptor{subMD},
			MessageName: func(protoreflect.MessageDescriptor) string { return "Protowire" },
		}},
		{"math import collision", Config{
			Package: "p",
			Decode:  []protoreflect.MessageDescriptor{fd.Messages().ByName("AllKinds")},
			MessageName: func(md protoreflect.MessageDescriptor) string {
				if md.Name() == "Sub" {
					return "Math"
				}
				return ""
			},
		}},
		{"decoder local variable collision", Config{
			Package:     "p",
			Decode:      []protoreflect.MessageDescriptor{subMD},
			MessageName: func(protoreflect.MessageDescriptor) string { return "Raw" },
		}},
		{"unexported MessageName when Exported", Config{
			Package:     "p",
			Exported:    true,
			Decode:      []protoreflect.MessageDescriptor{subMD},
			MessageName: func(protoreflect.MessageDescriptor) string { return "sub" },
		}},
		{"unexported FieldName when Exported", Config{
			Package:   "p",
			Exported:  true,
			Decode:    []protoreflect.MessageDescriptor{subMD},
			FieldName: func(protoreflect.FieldDescriptor) string { return "label" },
		}},
		{"unexported EnumValueName when Exported", Config{
			Package:       "p",
			Exported:      true,
			Enums:         []protoreflect.EnumDescriptor{enumED},
			EnumValueName: func(protoreflect.EnumValueDescriptor) string { return "ok" },
		}},
		{"predeclared EnumValueName", Config{
			Package:       "p",
			Enums:         []protoreflect.EnumDescriptor{enumED},
			EnumValueName: func(protoreflect.EnumValueDescriptor) string { return "Byte" },
		}},
		{"invalid FieldName", Config{
			Package:   "p",
			Decode:    []protoreflect.MessageDescriptor{subMD},
			FieldName: func(protoreflect.FieldDescriptor) string { return "123bad" },
		}},
		{"blank FieldName", Config{
			Package:   "p",
			Decode:    []protoreflect.MessageDescriptor{subMD},
			FieldName: func(protoreflect.FieldDescriptor) string { return "_" },
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := Generate(tc.cfg); err == nil {
				t.Fatalf("Generate(%s) succeeded, want error", tc.name)
			}
		})
	}
}

func TestGenerate_EdgeCases(t *testing.T) {
	// Test:
	// - Enum in proto package "math" must NOT emit unused `import "math"` from comment `// Enum math.Status.`.
	// - Single-word ALL_CAPS enum value ERROR -> Error.
	// - Direct and mutual recursion (A -> B -> A) plus non-target cycle (A -> C -> D -> C) in canReachSingular.
	// - Proto3 float/double uses math.Float32bits/Float64bits so -0.0 is preserved.
	// - Map with bool key/value and fixed64/double value.
	fdp := &descriptorpb.FileDescriptorProto{
		Name:    proto.String("edge.proto"),
		Package: proto.String("math"),
		Syntax:  proto.String("proto3"),
		EnumType: []*descriptorpb.EnumDescriptorProto{{
			Name: proto.String("Status"),
			Value: []*descriptorpb.EnumValueDescriptorProto{
				{Name: proto.String("UNKNOWN"), Number: proto.Int32(0)},
				{Name: proto.String("ERROR"), Number: proto.Int32(1)},
			},
		}},
		MessageType: []*descriptorpb.DescriptorProto{
			{
				Name: proto.String("EmptyMsg"),
			},
			{
				Name: proto.String("CycleA"),
				Field: []*descriptorpb.FieldDescriptorProto{
					{Name: proto.String("b"), Number: proto.Int32(1), Label: descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum(), Type: descriptorpb.FieldDescriptorProto_TYPE_MESSAGE.Enum(), TypeName: proto.String(".math.CycleB")},
					{Name: proto.String("c"), Number: proto.Int32(2), Label: descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum(), Type: descriptorpb.FieldDescriptorProto_TYPE_MESSAGE.Enum(), TypeName: proto.String(".math.CycleC")},
					{Name: proto.String("items"), Number: proto.Int32(3), Label: descriptorpb.FieldDescriptorProto_LABEL_REPEATED.Enum(), Type: descriptorpb.FieldDescriptorProto_TYPE_MESSAGE.Enum(), TypeName: proto.String(".math.CycleA")},
				},
			},
			{
				Name: proto.String("CycleB"),
				Field: []*descriptorpb.FieldDescriptorProto{
					{Name: proto.String("a"), Number: proto.Int32(1), Label: descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum(), Type: descriptorpb.FieldDescriptorProto_TYPE_MESSAGE.Enum(), TypeName: proto.String(".math.CycleA")},
				},
			},
			{
				Name: proto.String("CycleC"),
				Field: []*descriptorpb.FieldDescriptorProto{
					{Name: proto.String("d"), Number: proto.Int32(1), Label: descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum(), Type: descriptorpb.FieldDescriptorProto_TYPE_MESSAGE.Enum(), TypeName: proto.String(".math.CycleD")},
					{Name: proto.String("tags"), Number: proto.Int32(2), Label: descriptorpb.FieldDescriptorProto_LABEL_REPEATED.Enum(), Type: descriptorpb.FieldDescriptorProto_TYPE_STRING.Enum()},
				},
			},
			{
				Name: proto.String("CycleD"),
				Field: []*descriptorpb.FieldDescriptorProto{
					{Name: proto.String("c"), Number: proto.Int32(1), Label: descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum(), Type: descriptorpb.FieldDescriptorProto_TYPE_MESSAGE.Enum(), TypeName: proto.String(".math.CycleC")},
				},
			},
			{
				Name: proto.String("FloatsAndMap"),
				Field: []*descriptorpb.FieldDescriptorProto{
					{Name: proto.String("f32"), Number: proto.Int32(1), Label: descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum(), Type: descriptorpb.FieldDescriptorProto_TYPE_FLOAT.Enum()},
					{Name: proto.String("f64"), Number: proto.Int32(2), Label: descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum(), Type: descriptorpb.FieldDescriptorProto_TYPE_DOUBLE.Enum()},
					{Name: proto.String("flags"), Number: proto.Int32(3), Label: descriptorpb.FieldDescriptorProto_LABEL_REPEATED.Enum(), Type: descriptorpb.FieldDescriptorProto_TYPE_MESSAGE.Enum(), TypeName: proto.String(".math.FloatsAndMap.FlagsEntry")},
					{Name: proto.String("scores"), Number: proto.Int32(4), Label: descriptorpb.FieldDescriptorProto_LABEL_REPEATED.Enum(), Type: descriptorpb.FieldDescriptorProto_TYPE_MESSAGE.Enum(), TypeName: proto.String(".math.FloatsAndMap.ScoresEntry")},
				},
				NestedType: []*descriptorpb.DescriptorProto{
					{
						Name:    proto.String("FlagsEntry"),
						Options: &descriptorpb.MessageOptions{MapEntry: proto.Bool(true)},
						Field: []*descriptorpb.FieldDescriptorProto{
							{Name: proto.String("key"), Number: proto.Int32(1), Label: descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum(), Type: descriptorpb.FieldDescriptorProto_TYPE_BOOL.Enum()},
							{Name: proto.String("value"), Number: proto.Int32(2), Label: descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum(), Type: descriptorpb.FieldDescriptorProto_TYPE_BOOL.Enum()},
						},
					},
					{
						Name:    proto.String("ScoresEntry"),
						Options: &descriptorpb.MessageOptions{MapEntry: proto.Bool(true)},
						Field: []*descriptorpb.FieldDescriptorProto{
							{Name: proto.String("key"), Number: proto.Int32(1), Label: descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum(), Type: descriptorpb.FieldDescriptorProto_TYPE_FIXED64.Enum()},
							{Name: proto.String("value"), Number: proto.Int32(2), Label: descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum(), Type: descriptorpb.FieldDescriptorProto_TYPE_DOUBLE.Enum()},
						},
					},
				},
			},
		},
	}
	fd, err := protodesc.NewFile(fdp, nil)
	if err != nil {
		t.Fatal(err)
	}

	// 1. Enum-only file in package "math" must NOT import "math".
	enumSrc, err := Generate(Config{
		Package:  "edge",
		Exported: true,
		Enums:    []protoreflect.EnumDescriptor{fd.Enums().ByName("Status")},
	})
	if err != nil {
		t.Fatalf("Generate enum: %v", err)
	}
	typeCheckGo(t, "enum.go", enumSrc)
	enumCode := string(enumSrc)
	if strings.Contains(enumCode, `"math"`) {
		t.Fatalf("unused math import emitted from comment:\n%s", enumCode)
	}
	if !strings.Contains(enumCode, "Error   = 1") && !strings.Contains(enumCode, "Error = 1") {
		t.Fatalf("ALL_CAPS single-word enum value ERROR not converted to Error:\n%s", enumCode)
	}

	// 2. Mutual recursion (CycleA -> CycleB -> CycleA) and non-target cycle (CycleC <-> CycleD).
	cycleSrc, err := Generate(Config{
		Package: "edge",
		Decode:  []protoreflect.MessageDescriptor{fd.Messages().ByName("CycleA"), fd.Messages().ByName("EmptyMsg")},
	})
	if err != nil {
		t.Fatalf("Generate CycleA: %v", err)
	}
	typeCheckGo(t, "cycle.go", cycleSrc)
	cycleCode := string(cycleSrc)
	if !strings.Contains(cycleCode, "B     *cycleB") || !strings.Contains(cycleCode, "C     cycleC") {
		t.Fatalf("unexpected cycle pointer breaking:\n%s", cycleCode)
	}
	if !strings.Contains(cycleCode, "func decodeCycleAIntoDepth(b []byte, dst *cycleA, depth int) bool") ||
		!strings.Contains(cycleCode, "if depth <= 0 {") ||
		!strings.Contains(cycleCode, "depth-1") {
		t.Fatalf("cyclic decode graph missing recursion depth limit:\n%s", cycleCode)
	}
	// Depth helper collision is rejected.
	if _, err := Generate(Config{
		Package: "edge",
		Decode:  []protoreflect.MessageDescriptor{fd.Messages().ByName("CycleA")},
		Enums:   []protoreflect.EnumDescriptor{fd.Enums().ByName("Status")},
		EnumValueName: func(vd protoreflect.EnumValueDescriptor) string {
			if vd.Number() == 0 {
				return "DecodeCycleAIntoDepth"
			}
			return ""
		},
	}); err == nil || !strings.Contains(err.Error(), "collision") {
		t.Fatalf("expected depth helper collision error, got %v", err)
	}

	// 3. Proto3 float/double -0.0 and bool/fixed64->double maps (acyclic: no depth helper).
	fmSrc, err := Generate(Config{
		Package: "edge",
		Encode:  []protoreflect.MessageDescriptor{fd.Messages().ByName("FloatsAndMap")},
		Decode:  []protoreflect.MessageDescriptor{fd.Messages().ByName("FloatsAndMap")},
	})
	if err != nil {
		t.Fatalf("Generate FloatsAndMap: %v", err)
	}
	typeCheckGo(t, "fm.go", fmSrc)
	fmCode := string(fmSrc)
	if strings.Contains(fmCode, "IntoDepth") {
		t.Fatalf("acyclic decode graph should not emit depth helper:\n%s", fmCode)
	}
	if !strings.Contains(fmCode, "math.Float32bits(v)") || !strings.Contains(fmCode, "math.Float64bits(v)") {
		t.Fatalf("float/double should use Float32bits/Float64bits for -0.0:\n%s", fmCode)
	}
	if strings.Contains(fmCode, "if !(!k)") || strings.Contains(fmCode, "} else {") {
		t.Fatalf("bool map entry emitted redundant negation or dead else:\n%s", fmCode)
	}
}

func TestGoIdent(t *testing.T) {
	tests := []struct {
		in   string
		want string
	}{
		{"trace_id", "TraceID"},
		{"schema_url", "SchemaURL"},
		{"http_rpc_json", "HTTPRPCJSON"},
		{"STATUS_CODE_OK", "StatusCodeOK"},
		{"SPAN_FLAGS_CONTEXT_HAS_IS_REMOTE_MASK", "SpanFlagsContextHasIsRemoteMask"},
		{"ResourceSpans", "ResourceSpans"},
		{"ERROR", "Error"},
		{"OK", "OK"},
		{"id", "ID"},
		{"_leading__double_", "LeadingDouble"},
		{"", ""},
	}
	for _, tt := range tests {
		if got := goIdent(tt.in); got != tt.want {
			t.Errorf("goIdent(%q) = %q, want %q", tt.in, got, tt.want)
		}
	}

	lowerTests := []struct {
		in   string
		want string
	}{
		{"HTTPServer", "httpServer"},
		{"XMLHTTPRequest", "xmlHTTPRequest"},
		{"OTLPExporter", "otlpExporter"},
		{"FOOBar", "fooBar"},
		{"ID", "id"},
		{"SpanFlags", "spanFlags"},
		{"", ""},
	}
	for _, tt := range lowerTests {
		if got := lowerCamel(tt.in); got != tt.want {
			t.Errorf("lowerCamel(%q) = %q, want %q", tt.in, got, tt.want)
		}
	}
}

func FuzzGoIdent(f *testing.F) {
	for _, seed := range []string{"", "trace_id", "HTTPServer", "OTLPExporter", "__a__b__", "STATUS_CODE_OK", "123"} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, s string) {
		g := goIdent(s)
		_ = lowerCamel(g)
	})
}

func FuzzDecodeAllKinds(f *testing.F) {
	var valid []byte
	valid = appendAllKindsFString(valid, "hello")
	valid = appendAllKindsFInt64(valid, -42)
	valid = appendAllKindsScalarMapEntry(valid, "k", 7)
	f.Add(valid)
	f.Add([]byte{})
	f.Add([]byte{0x08, 0x01})
	f.Add([]byte{0x80})

	f.Fuzz(func(t *testing.T, data []byte) {
		// Must never panic on arbitrary input.
		_, _ = decodeAllKinds(data)
	})
}

func BenchmarkGenerate_AllKinds(b *testing.B) {
	fdp := &descriptorpb.FileDescriptorProto{
		Name:    proto.String("bench.proto"),
		Package: proto.String("bench"),
		Syntax:  proto.String("proto3"),
		MessageType: []*descriptorpb.DescriptorProto{{
			Name: proto.String("Record"),
			Field: []*descriptorpb.FieldDescriptorProto{
				{Name: proto.String("id"), Number: proto.Int32(1), Label: descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum(), Type: descriptorpb.FieldDescriptorProto_TYPE_BYTES.Enum()},
				{Name: proto.String("name"), Number: proto.Int32(2), Label: descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum(), Type: descriptorpb.FieldDescriptorProto_TYPE_STRING.Enum()},
				{Name: proto.String("code"), Number: proto.Int32(3), Label: descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum(), Type: descriptorpb.FieldDescriptorProto_TYPE_INT32.Enum()},
			},
		}},
	}
	fd, err := protodesc.NewFile(fdp, nil)
	if err != nil {
		b.Fatal(err)
	}
	cfg := Config{
		Package: "bench",
		Encode:  []protoreflect.MessageDescriptor{fd.Messages().ByName("Record")},
		Decode:  []protoreflect.MessageDescriptor{fd.Messages().ByName("Record")},
	}
	b.ReportAllocs()
	for b.Loop() {
		if _, err := Generate(cfg); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkAllKinds_EncodeDecode(b *testing.B) {
	var buf []byte
	b.Run("Encode", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			buf = buf[:0]
			buf = appendAllKindsFBool(buf, true)
			buf = appendAllKindsFInt64(buf, -123456)
			buf = appendAllKindsFString(buf, "hello world")
			buf = appendAllKindsFBytes(buf, []byte("0123456789abcdef"))
			buf = appendAllKindsScalarMapEntry(buf, "k", 99)
		}
	})
	var payload []byte
	payload = appendAllKindsFBool(payload, true)
	payload = appendAllKindsFInt64(payload, -123456)
	payload = appendAllKindsFString(payload, "hello world")
	payload = appendAllKindsFBytes(payload, []byte("0123456789abcdef"))
	payload = appendAllKindsScalarMapEntry(payload, "k", 99)
	b.Run("Decode", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			if _, ok := decodeAllKinds(payload); !ok {
				b.Fatal("decode failed")
			}
		}
	})
}
