package protowiregen

import (
	"bytes"
	"fmt"
	"go/format"
	"strings"

	"google.golang.org/protobuf/encoding/protowire"
	"google.golang.org/protobuf/reflect/protoreflect"
)

const defaultRecursionLimit = 10000

type codeWriter struct {
	buf bytes.Buffer
}

func (w *codeWriter) p(format string, args ...any) {
	fmt.Fprintf(&w.buf, format, args...)
	w.buf.WriteByte('\n')
}

func (w *codeWriter) nl() {
	w.buf.WriteByte('\n')
}

func render(m *fileModel) ([]byte, error) {
	var w codeWriter
	if m.Header != "" {
		w.p("// %s", m.Header)
		w.nl()
	}
	w.p("package %s", m.Package)
	w.nl()

	switch {
	case m.NeedsMath && m.NeedsProtowire:
		w.p("import (")
		w.p(`"math"`)
		w.nl()
		w.p(`"google.golang.org/protobuf/encoding/protowire"`)
		w.p(")")
		w.nl()
	case m.NeedsProtowire:
		w.p(`import "google.golang.org/protobuf/encoding/protowire"`)
		w.nl()
	}
	for _, em := range m.Enums {
		renderEnum(&w, em)
	}
	for _, f := range m.EncodeFields {
		renderEncodeField(&w, f, m.Exported)
	}
	renderHelpers(&w, m.Helpers, m.Exported)
	for _, dm := range m.DecodeMsgs {
		renderDecodeMsg(&w, dm, m.HasDecodeCycle)
	}

	formatted, err := format.Source(w.buf.Bytes())
	if err != nil {
		return nil, fmt.Errorf("protowiregen: format generated code: %w\n%s", err, w.buf.String())
	}
	return formatted, nil
}

func tagLiteral(num protoreflect.FieldNumber, typ protowire.Type) string {
	raw := protowire.AppendTag(nil, num, typ)
	parts := make([]string, len(raw))
	for i, b := range raw {
		parts[i] = fmt.Sprintf("0x%02x", b)
	}
	return strings.Join(parts, ", ")
}

func renderEnum(w *codeWriter, em enumModel) {
	w.p("// Enum %s.", em.FullName)
	w.p("const (")
	for _, v := range em.Values {
		w.p("%s = %d", v.Name, v.Number)
	}
	w.p(")")
	w.nl()
}

// scalarHelperCall emits a compact single-statement expression for a 1-byte
// tag non-bool scalar field using the shared inlineable wire helpers.
func scalarHelperCall(num protoreflect.FieldNumber, spec kindSpec, varName string, emitZero bool) string {
	tag := tagLiteral(num, spec.WireNum)
	switch spec.Kind {
	case protoreflect.StringKind:
		if emitZero {
			return fmt.Sprintf("appendString(b, %s, %s)", tag, varName)
		}
		return fmt.Sprintf("appendOptString(b, %s, %s)", tag, varName)
	case protoreflect.BytesKind:
		if emitZero {
			return fmt.Sprintf("appendBytes(b, %s, %s)", tag, varName)
		}
		return fmt.Sprintf("appendOptBytes(b, %s, %s)", tag, varName)
	}
	switch spec.WireNum {
	case protowire.VarintType:
		uExpr := spec.uint64Expr(varName)
		if emitZero {
			return fmt.Sprintf("appendVarint(b, %s, %s)", tag, uExpr)
		}
		return fmt.Sprintf("appendOptVarint(b, %s, %s)", tag, uExpr)
	case protowire.Fixed32Type:
		fExpr := spec.fixed32Expr(varName)
		if emitZero {
			return fmt.Sprintf("protowire.AppendFixed32(append(b, %s), %s)", tag, fExpr)
		}
		return fmt.Sprintf("appendOptFixed32(b, %s, %s)", tag, fExpr)
	default:
		fExpr := spec.fixed64Expr(varName)
		if emitZero {
			return fmt.Sprintf("protowire.AppendFixed64(append(b, %s), %s)", tag, fExpr)
		}
		return fmt.Sprintf("appendOptFixed64(b, %s, %s)", tag, fExpr)
	}
}

func renderLenPrefixedBody(w *codeWriter, tagExpr, valExpr string) {
	w.p("if len(%s) < 0x80 {", valExpr)
	w.p("return append(append(b, %s, byte(len(%s))), %s...)", tagExpr, valExpr, valExpr)
	w.p("}")
	w.p("b = append(b, %s)", tagExpr)
	w.p("n := len(%s)", valExpr)
	w.p("for n >= 0x80 {")
	w.p("b = append(b, byte(n)|0x80)")
	w.p("n >>= 7")
	w.p("}")
	w.p("return append(append(b, byte(n)), %s...)", valExpr)
}

func renderVarintBody(w *codeWriter, tagExpr, varName string) {
	w.p("if %s < 0x80 {", varName)
	w.p("return append(b, %s, byte(%s))", tagExpr, varName)
	w.p("}")
	w.p("b = append(b, %s)", tagExpr)
	w.p("for %s >= 0x80 {", varName)
	w.p("b = append(b, byte(%s)|0x80)", varName)
	w.p("%s >>= 7", varName)
	w.p("}")
	w.p("return append(b, byte(%s))", varName)
}

func renderMultiByteScalar(w *codeWriter, num protoreflect.FieldNumber, spec kindSpec, varName string) {
	tag := tagLiteral(num, spec.WireNum)
	if spec.Kind == protoreflect.StringKind || spec.Kind == protoreflect.BytesKind {
		renderLenPrefixedBody(w, tag, varName)
		return
	}
	switch spec.WireNum {
	case protowire.VarintType:
		w.p("u := %s", spec.uint64Expr(varName))
		renderVarintBody(w, tag, "u")
	case protowire.Fixed32Type:
		w.p("return protowire.AppendFixed32(append(b, %s), %s)", tag, spec.fixed32Expr(varName))
	default:
		w.p("return protowire.AppendFixed64(append(b, %s), %s)", tag, spec.fixed64Expr(varName))
	}
}

func renderEncodeField(w *codeWriter, f encodeFieldModel, exported bool) {
	endMsgFn := formatIdent("EndMessage", exported)

	switch f.Kind {
	case encodeMessage:
		tag := tagLiteral(f.Number, protowire.BytesType)
		w.p("func %s(b []byte) ([]byte, int) {", f.FuncName)
		w.p("b = append(b, %s, 0)", tag)
		w.p("return b, len(b) - 1")
		w.p("}")
	case encodeGroup:
		startTag := tagLiteral(f.Number, protowire.StartGroupType)
		endTag := tagLiteral(f.Number, protowire.EndGroupType)
		w.p("func %s(b []byte) []byte {", f.FuncName)
		w.p("return append(b, %s)", startTag)
		w.p("}")
		w.nl()
		w.p("func %s(b []byte) []byte {", f.EndName)
		w.p("return append(b, %s)", endTag)
		w.p("}")
	case encodeScalar:
		if f.Spec.GoType == "[]byte" {
			w.p("func %s(b, v []byte) []byte {", f.FuncName)
		} else {
			w.p("func %s(b []byte, v %s) []byte {", f.FuncName, f.Spec.GoType)
		}
		if f.Spec.Kind == protoreflect.BoolKind {
			tag := tagLiteral(f.Number, f.Spec.WireNum)
			if f.EmitZero {
				w.p("if v {")
				w.p("return append(b, %s, 1)", tag)
				w.p("}")
				w.p("return append(b, %s, 0)", tag)
			} else {
				w.p("if !v {")
				w.p("return b")
				w.p("}")
				w.p("return append(b, %s, 1)", tag)
			}
			w.p("}")
			w.nl()
			return
		}
		if isSingleByteTag(f.Number) {
			w.p("return %s", scalarHelperCall(f.Number, f.Spec, "v", f.EmitZero))
			w.p("}")
			w.nl()
			return
		}
		if !f.EmitZero {
			w.p("if %s {", f.Spec.zeroCond("v"))
			w.p("return b")
			w.p("}")
		}
		renderMultiByteScalar(w, f.Number, f.Spec, "v")
		w.p("}")
	case encodeMapScalar:
		entryTag := tagLiteral(f.Number, protowire.BytesType)
		if f.KeySpec.GoType == f.Spec.GoType {
			w.p("func %s(b []byte, k, v %s) []byte {", f.FuncName, f.Spec.GoType)
		} else {
			w.p("func %s(b []byte, k %s, v %s) []byte {", f.FuncName, f.KeySpec.GoType, f.Spec.GoType)
		}
		w.p("b = append(b, %s, 0)", entryTag)
		w.p("pos := len(b) - 1")
		renderAppendMapField(w, 1, f.KeySpec, "k")
		renderAppendMapField(w, 2, f.Spec, "v")
		w.p("return %s(b, pos)", endMsgFn)
		w.p("}")
	case encodeMapMessage:
		entryTag := tagLiteral(f.Number, protowire.BytesType)
		valTag := tagLiteral(2, protowire.BytesType)
		w.p("func %s(b []byte, k %s) ([]byte, int, int) {", f.FuncName, f.KeySpec.GoType)
		w.p("b = append(b, %s, 0)", entryTag)
		w.p("entryPos := len(b) - 1")
		renderAppendMapField(w, 1, f.KeySpec, "k")
		w.p("b = append(b, %s, 0)", valTag)
		w.p("valPos := len(b) - 1")
		w.p("return b, entryPos, valPos")
		w.p("}")
	}
	w.nl()
}

func renderAppendMapField(w *codeWriter, num protoreflect.FieldNumber, spec kindSpec, varName string) {
	if spec.Kind == protoreflect.BoolKind {
		w.p("if %s {", varName)
		w.p("b = append(b, %s, 1)", tagLiteral(num, spec.WireNum))
		w.p("}")
		return
	}
	w.p("b = %s", scalarHelperCall(num, spec, varName, false))
}

func renderHelpers(w *codeWriter, flags helperFlags, exported bool) {
	if flags&helperEndMsg != 0 {
		endMsgFn := formatIdent("EndMessage", exported)
		// Single-function backpatch kept under Go's inline cost budget (cost 76 <= 80)
		// so short (<128 B) messages inline directly at every call site.
		w.p("func %s(b []byte, lenPos int) []byte {", endMsgFn)
		w.p("n := len(b) - lenPos - 1")
		w.p("if n >= 0x80 {")
		w.p("s := lenPos + 1")
		w.p("for v := n; v >= 0x80; v >>= 7 {")
		w.p("b = append(b, 0)")
		w.p("s++")
		w.p("}")
		w.p("copy(b[s:], b[lenPos+1:])")
		w.p("for n >= 0x80 {")
		w.p("b[lenPos] = byte(n) | 0x80")
		w.p("n >>= 7")
		w.p("lenPos++")
		w.p("}")
		w.p("}")
		w.p("b[lenPos] = byte(n)")
		w.p("return b")
		w.p("}")
		w.nl()
	}
	if flags&helperString != 0 {
		w.p("func appendString(b []byte, tag byte, v string) []byte {")
		renderLenPrefixedBody(w, "tag", "v")
		w.p("}")
		w.nl()
	}
	if flags&helperOptString != 0 {
		w.p("func appendOptString(b []byte, tag byte, v string) []byte {")
		w.p(`if v == "" {`)
		w.p("return b")
		w.p("}")
		w.p("return appendString(b, tag, v)")
		w.p("}")
		w.nl()
	}
	if flags&helperBytes != 0 {
		w.p("func appendBytes(b []byte, tag byte, v []byte) []byte {")
		renderLenPrefixedBody(w, "tag", "v")
		w.p("}")
		w.nl()
	}
	if flags&helperOptBytes != 0 {
		w.p("func appendOptBytes(b []byte, tag byte, v []byte) []byte {")
		w.p("if len(v) == 0 {")
		w.p("return b")
		w.p("}")
		w.p("return appendBytes(b, tag, v)")
		w.p("}")
		w.nl()
	}
	if flags&helperVarint != 0 {
		w.p("func appendVarint(b []byte, tag byte, v uint64) []byte {")
		renderVarintBody(w, "tag", "v")
		w.p("}")
		w.nl()
	}
	if flags&helperOptVarint != 0 {
		w.p("func appendOptVarint(b []byte, tag byte, v uint64) []byte {")
		w.p("if v == 0 {")
		w.p("return b")
		w.p("}")
		w.p("return appendVarint(b, tag, v)")
		w.p("}")
		w.nl()
	}
	if flags&helperOptFixed32 != 0 {
		w.p("func appendOptFixed32(b []byte, tag byte, v uint32) []byte {")
		w.p("if v == 0 {")
		w.p("return b")
		w.p("}")
		w.p("return protowire.AppendFixed32(append(b, tag), v)")
		w.p("}")
		w.nl()
	}
	if flags&helperOptFixed64 != 0 {
		w.p("func appendOptFixed64(b []byte, tag byte, v uint64) []byte {")
		w.p("if v == 0 {")
		w.p("return b")
		w.p("}")
		w.p("return protowire.AppendFixed64(append(b, tag), v)")
		w.p("}")
		w.nl()
	}
}

func renderDecodeMsg(w *codeWriter, dm decodeMsgModel, cyclic bool) {
	w.p("type %s struct {", dm.StructName)
	for _, f := range dm.Fields {
		w.p("%s %s", f.FieldName, f.GoType)
	}
	w.p("}")
	w.nl()

	if dm.DecodeFuncName != "" {
		w.p("func %s(b []byte) (%s, bool) {", dm.DecodeFuncName, dm.StructName)
		w.p("var out %s", dm.StructName)
		if cyclic {
			w.p("ok := %s(b, &out, %d)", dm.DepthFuncName, defaultRecursionLimit)
		} else {
			w.p("ok := %s(b, &out)", dm.IntoFuncName)
		}
		w.p("return out, ok")
		w.p("}")
		w.nl()
	}

	if cyclic {
		w.p("func %s(b []byte, dst *%s) bool {", dm.IntoFuncName, dm.StructName)
		w.p("return %s(b, dst, %d)", dm.DepthFuncName, defaultRecursionLimit)
		w.p("}")
		w.nl()
		w.p("func %s(b []byte, dst *%s, depth int) bool {", dm.DepthFuncName, dm.StructName)
		w.p("if depth <= 0 {")
		w.p("return false")
		w.p("}")
	} else {
		w.p("func %s(b []byte, dst *%s) bool {", dm.IntoFuncName, dm.StructName)
	}
	w.p("for len(b) > 0 {")
	w.p("num, typ, n := protowire.ConsumeTag(b)")
	w.p("if n < 0 {")
	w.p("return false")
	w.p("}")
	w.p("b = b[n:]")
	switch len(dm.Fields) {
	case 0:
	case 1:
		w.p("if num == %d {", dm.Fields[0].Number)
		renderDecodeField(w, dm.Fields[0], cyclic)
		w.p("}")
	default:
		w.p("switch num {")
		for _, f := range dm.Fields {
			w.p("case %d:", f.Number)
			renderDecodeField(w, f, cyclic)
		}
		w.p("}")
	}
	w.p("m := protowire.ConsumeFieldValue(num, typ, b)")
	w.p("if m < 0 {")
	w.p("return false")
	w.p("}")
	w.p("b = b[m:]")
	w.p("}")
	w.p("return true")
	w.p("}")
	w.nl()
}

func renderDecodeField(w *codeWriter, f decodeFieldModel, cyclic bool) {
	subCall := func(rawArg, dstArg string) string {
		if cyclic {
			return fmt.Sprintf("%s(%s, %s, depth-1)", f.SubDepthFn, rawArg, dstArg)
		}
		return fmt.Sprintf("%s(%s, %s)", f.SubIntoFn, rawArg, dstArg)
	}

	switch f.Kind {
	case decodeMessage, decodeGroup:
		if f.Kind == decodeGroup {
			w.p("if typ == protowire.StartGroupType {")
			w.p("raw, m := protowire.ConsumeGroup(num, b)")
		} else {
			w.p("if typ == protowire.BytesType {")
			w.p("raw, m := protowire.ConsumeBytes(b)")
		}
		w.p("if m < 0 {")
		w.p("return false")
		w.p("}")
		w.p("b = b[m:]")
		switch {
		case f.Repeated:
			w.p("var elem %s", f.SubStruct)
			w.p("if !%s {", subCall("raw", "&elem"))
			w.p("return false")
			w.p("}")
			w.p("dst.%s = append(dst.%s, elem)", f.FieldName, f.FieldName)
		case f.Recursive:
			w.p("if dst.%s == nil {", f.FieldName)
			w.p("dst.%s = new(%s)", f.FieldName, f.SubStruct)
			w.p("}")
			w.p("if !%s {", subCall("raw", "dst."+f.FieldName))
			w.p("return false")
			w.p("}")
		default:
			w.p("if !%s {", subCall("raw", "&dst."+f.FieldName))
			w.p("return false")
			w.p("}")
		}
		w.p("continue")
		w.p("}")

	case decodeScalar:
		w.p("if typ == %s {", f.Spec.wireTypeName())
		w.p("v, m := %s", f.Spec.consumeCall("b"))
		w.p("if m < 0 {")
		w.p("return false")
		w.p("}")
		if f.Repeated {
			w.p("dst.%s = append(dst.%s, %s)", f.FieldName, f.FieldName, f.Spec.assignExpr())
		} else {
			w.p("dst.%s = %s", f.FieldName, f.Spec.assignExpr())
		}
		w.p("b = b[m:]")
		w.p("continue")
		w.p("}")

		if f.Repeated && f.Spec.packable() {
			w.p("if typ == protowire.BytesType {")
			w.p("raw, m := protowire.ConsumeBytes(b)")
			w.p("if m < 0 {")
			w.p("return false")
			w.p("}")
			w.p("b = b[m:]")
			switch f.Spec.WireNum {
			case protowire.Fixed32Type:
				w.p("if len(dst.%s) == 0 && len(raw) >= 4 {", f.FieldName)
				w.p("dst.%s = make(%s, 0, len(raw)/4)", f.FieldName, f.GoType)
				w.p("}")
			case protowire.Fixed64Type:
				w.p("if len(dst.%s) == 0 && len(raw) >= 8 {", f.FieldName)
				w.p("dst.%s = make(%s, 0, len(raw)/8)", f.FieldName, f.GoType)
				w.p("}")
			}
			w.p("for len(raw) > 0 {")
			w.p("v, pm := %s", f.Spec.consumeCall("raw"))
			w.p("if pm < 0 {")
			w.p("return false")
			w.p("}")
			w.p("dst.%s = append(dst.%s, %s)", f.FieldName, f.FieldName, f.Spec.assignExpr())
			w.p("raw = raw[pm:]")
			w.p("}")
			w.p("continue")
			w.p("}")
		}

	case decodeMapScalar, decodeMapMessage:
		valType := f.Spec.GoType
		if f.Kind == decodeMapMessage {
			valType = f.SubStruct
		}
		w.p("if typ == protowire.BytesType {")
		w.p("raw, m := protowire.ConsumeBytes(b)")
		w.p("if m < 0 {")
		w.p("return false")
		w.p("}")
		w.p("b = b[m:]")
		w.p("var mk %s", f.KeySpec.GoType)
		w.p("var mv %s", valType)
		w.p("for len(raw) > 0 {")
		w.p("entryNum, entryTyp, en := protowire.ConsumeTag(raw)")
		w.p("if en < 0 {")
		w.p("return false")
		w.p("}")
		w.p("raw = raw[en:]")
		w.p("switch entryNum {")
		w.p("case 1:")
		w.p("if entryTyp == %s {", f.KeySpec.wireTypeName())
		w.p("v, em := %s", f.KeySpec.consumeCall("raw"))
		w.p("if em < 0 {")
		w.p("return false")
		w.p("}")
		w.p("mk = %s", f.KeySpec.assignExpr())
		w.p("raw = raw[em:]")
		w.p("continue")
		w.p("}")
		w.p("case 2:")
		if f.Kind == decodeMapMessage {
			w.p("if entryTyp == protowire.BytesType {")
			w.p("valRaw, em := protowire.ConsumeBytes(raw)")
			w.p("if em < 0 {")
			w.p("return false")
			w.p("}")
			w.p("raw = raw[em:]")
			w.p("if !%s {", subCall("valRaw", "&mv"))
			w.p("return false")
			w.p("}")
			w.p("continue")
			w.p("}")
		} else {
			w.p("if entryTyp == %s {", f.Spec.wireTypeName())
			w.p("v, em := %s", f.Spec.consumeCall("raw"))
			w.p("if em < 0 {")
			w.p("return false")
			w.p("}")
			w.p("mv = %s", f.Spec.assignExpr())
			w.p("raw = raw[em:]")
			w.p("continue")
			w.p("}")
		}
		w.p("}")
		w.p("em := protowire.ConsumeFieldValue(entryNum, entryTyp, raw)")
		w.p("if em < 0 {")
		w.p("return false")
		w.p("}")
		w.p("raw = raw[em:]")
		w.p("}")
		w.p("if dst.%s == nil {", f.FieldName)
		w.p("dst.%s = make(%s)", f.FieldName, f.GoType)
		w.p("}")
		w.p("dst.%s[mk] = mv", f.FieldName)
		w.p("continue")
		w.p("}")
	}
}
