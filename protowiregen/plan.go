package protowiregen

import (
	"errors"
	"fmt"
	"go/token"

	"google.golang.org/protobuf/encoding/protowire"
	"google.golang.org/protobuf/reflect/protoreflect"
)

// predeclaredUsed contains predeclared Go identifiers referenced by generated
// wire code; package-level declarations must not shadow them.
var predeclaredUsed = map[string]bool{
	"append": true, "bool": true, "byte": true, "copy": true,
	"false": true, "float32": true, "float64": true, "int": true,
	"int32": true, "int64": true, "len": true, "make": true,
	"new": true, "nil": true, "string": true, "true": true,
	"uint32": true, "uint64": true,
}

// decoderLocalNames contains parameter and local variable names emitted inside
// generated decoder functions; unexported decoded struct names must not collide
// with them because the local would shadow the type name.
var decoderLocalNames = map[string]bool{
	"b": true, "depth": true, "dst": true, "elem": true, "m": true,
	"mk": true, "mv": true, "n": true, "num": true, "ok": true,
	"out": true, "raw": true, "typ": true,
}

type planner struct {
	cfg   Config
	model fileModel

	encodeSeen  map[protoreflect.FullName]bool
	decodeSeen  map[protoreflect.FullName]bool
	enumSeen    map[protoreflect.FullName]bool
	decodeRoot  map[protoreflect.FullName]bool
	decodeEdges map[protoreflect.FullName][]protoreflect.FullName
}

func plan(cfg Config) (*fileModel, error) {
	for _, ed := range cfg.Enums {
		if ed == nil {
			return nil, errors.New("protowiregen: nil Enum descriptor")
		}
	}
	for _, md := range cfg.Encode {
		if md == nil {
			return nil, errors.New("protowiregen: nil Encode message descriptor")
		}
	}
	for _, md := range cfg.Decode {
		if md == nil {
			return nil, errors.New("protowiregen: nil Decode message descriptor")
		}
	}

	p := &planner{
		cfg: cfg,
		model: fileModel{
			Package:  cfg.Package,
			Header:   cfg.Header,
			Exported: cfg.Exported,
		},
		encodeSeen:  make(map[protoreflect.FullName]bool),
		decodeSeen:  make(map[protoreflect.FullName]bool),
		enumSeen:    make(map[protoreflect.FullName]bool),
		decodeRoot:  make(map[protoreflect.FullName]bool, len(cfg.Decode)),
		decodeEdges: make(map[protoreflect.FullName][]protoreflect.FullName),
	}

	for _, ed := range cfg.Enums {
		p.planEnum(ed)
	}
	for _, md := range cfg.Encode {
		p.planEncode(md)
	}
	for _, md := range cfg.Decode {
		p.decodeRoot[md.FullName()] = true
	}
	for _, md := range cfg.Decode {
		p.planDecode(md)
	}
	if len(p.model.DecodeMsgs) > 0 {
		p.model.NeedsProtowire = true
		if hasDecodeCycle(p.model.DecodeMsgs, p.decodeEdges) {
			p.model.HasDecodeCycle = true
			for i := range p.model.DecodeMsgs {
				dm := &p.model.DecodeMsgs[i]
				dm.DepthFuncName = formatIdent(dm.IntoFuncName+"Depth", false)
				for j := range dm.Fields {
					if dm.Fields[j].SubIntoFn != "" {
						dm.Fields[j].SubDepthFn = formatIdent(dm.Fields[j].SubIntoFn+"Depth", false)
					}
				}
			}
		}
	}
	if err := validateModel(&p.model); err != nil {
		return nil, err
	}
	return &p.model, nil
}

func (p *planner) includeField(fd protoreflect.FieldDescriptor) bool {
	return p.cfg.IncludeField == nil || p.cfg.IncludeField(fd)
}

func (p *planner) includeEnumValue(vd protoreflect.EnumValueDescriptor) bool {
	return p.cfg.IncludeEnumValue == nil || p.cfg.IncludeEnumValue(vd)
}

func (p *planner) messageName(md protoreflect.MessageDescriptor) string {
	if p.cfg.MessageName != nil {
		if name := p.cfg.MessageName(md); name != "" {
			return name
		}
	}
	return goIdent(string(md.Name()))
}

func (p *planner) fieldName(fd protoreflect.FieldDescriptor) string {
	if p.cfg.FieldName != nil {
		if name := p.cfg.FieldName(fd); name != "" {
			return name
		}
	}
	return goIdent(string(fd.Name()))
}

func (p *planner) enumValueName(vd protoreflect.EnumValueDescriptor) string {
	if p.cfg.EnumValueName != nil {
		if name := p.cfg.EnumValueName(vd); name != "" {
			return name
		}
	}
	return goIdent(string(vd.Name()))
}

func (p *planner) ident(pascal string) string {
	return formatIdent(pascal, p.cfg.Exported)
}

func (p *planner) planEnum(ed protoreflect.EnumDescriptor) {
	if p.enumSeen[ed.FullName()] {
		return
	}
	p.enumSeen[ed.FullName()] = true

	em := enumModel{FullName: ed.FullName()}
	vals := ed.Values()
	for i := range vals.Len() {
		vd := vals.Get(i)
		if !p.includeEnumValue(vd) {
			continue
		}
		em.Values = append(em.Values, enumValueModel{
			Name:     p.ident(p.enumValueName(vd)),
			FullName: vd.FullName(),
			Number:   vd.Number(),
		})
	}
	if len(em.Values) > 0 {
		p.model.Enums = append(p.model.Enums, em)
	}
}

func (p *planner) planEncode(md protoreflect.MessageDescriptor) {
	if p.encodeSeen[md.FullName()] {
		return
	}
	p.encodeSeen[md.FullName()] = true

	msgName := p.messageName(md)
	var nested []protoreflect.MessageDescriptor

	fields := md.Fields()
	for i := range fields.Len() {
		fd := fields.Get(i)
		if !p.includeField(fd) {
			continue
		}
		fieldName := p.fieldName(fd)

		if fd.IsMap() {
			p.model.Helpers |= helperEndMsg
			ef, sub := p.planEncodeMap(msgName, fieldName, fd)
			p.model.EncodeFields = append(p.model.EncodeFields, ef)
			if sub != nil {
				nested = append(nested, sub)
			}
			continue
		}

		switch fd.Kind() {
		case protoreflect.MessageKind:
			p.model.Helpers |= helperEndMsg
			p.model.EncodeFields = append(p.model.EncodeFields, encodeFieldModel{
				Kind:     encodeMessage,
				FuncName: p.ident("Begin" + msgName + fieldName),
				FullName: fd.FullName(),
				Number:   fd.Number(),
			})
			nested = append(nested, fd.Message())
		case protoreflect.GroupKind:
			p.model.EncodeFields = append(p.model.EncodeFields, encodeFieldModel{
				Kind:     encodeGroup,
				FuncName: p.ident("Begin" + msgName + fieldName),
				EndName:  p.ident("End" + msgName + fieldName),
				FullName: fd.FullName(),
				Number:   fd.Number(),
			})
			nested = append(nested, fd.Message())
		default:
			spec := kindSpecs[fd.Kind()]
			emitZero := fd.IsList() || fd.HasPresence()
			p.recordScalarImports(spec, false)
			if isSingleByteTag(fd.Number()) {
				p.recordScalarHelpers(spec, emitZero)
			}
			p.model.EncodeFields = append(p.model.EncodeFields, encodeFieldModel{
				Kind:     encodeScalar,
				FuncName: p.ident("Append" + msgName + fieldName),
				FullName: fd.FullName(),
				Number:   fd.Number(),
				// Repeated elements and explicit-presence fields (including proto3
				// oneof branches) must always emit even when the value is zero.
				EmitZero: emitZero,
				Spec:     spec,
			})
		}
	}

	for _, sub := range nested {
		p.planEncode(sub)
	}
}

func (p *planner) recordScalarImports(spec kindSpec, decode bool) {
	if spec.Kind == protoreflect.FloatKind || spec.Kind == protoreflect.DoubleKind {
		p.model.NeedsMath = true
	}
	if !decode && (spec.Kind == protoreflect.Sint32Kind ||
		spec.Kind == protoreflect.Sint64Kind ||
		spec.WireNum == protowire.Fixed32Type ||
		spec.WireNum == protowire.Fixed64Type) {
		p.model.NeedsProtowire = true
	}
}

func (p *planner) recordScalarHelpers(spec kindSpec, emitZero bool) {
	switch spec.Kind {
	case protoreflect.BoolKind:
		return
	case protoreflect.StringKind:
		p.model.Helpers |= helperString
		if !emitZero {
			p.model.Helpers |= helperOptString
		}
		return
	case protoreflect.BytesKind:
		p.model.Helpers |= helperBytes
		if !emitZero {
			p.model.Helpers |= helperOptBytes
		}
		return
	}
	switch spec.WireNum {
	case protowire.VarintType:
		p.model.Helpers |= helperVarint
		if !emitZero {
			p.model.Helpers |= helperOptVarint
		}
	case protowire.Fixed32Type:
		if !emitZero {
			p.model.Helpers |= helperOptFixed32
		}
	case protowire.Fixed64Type:
		if !emitZero {
			p.model.Helpers |= helperOptFixed64
		}
	}
}

func (p *planner) planEncodeMap(
	msgName, fieldName string,
	fd protoreflect.FieldDescriptor,
) (encodeFieldModel, protoreflect.MessageDescriptor) {
	kSpec := kindSpecs[fd.MapKey().Kind()]
	p.recordScalarImports(kSpec, false)
	p.recordScalarHelpers(kSpec, false)

	valFD := fd.MapValue()
	if valFD.Kind() == protoreflect.MessageKind {
		return encodeFieldModel{
			Kind:     encodeMapMessage,
			FuncName: p.ident("Begin" + msgName + fieldName + "Entry"),
			FullName: fd.FullName(),
			Number:   fd.Number(),
			KeySpec:  kSpec,
		}, valFD.Message()
	}

	vSpec := kindSpecs[valFD.Kind()]
	p.recordScalarImports(vSpec, false)
	p.recordScalarHelpers(vSpec, false)
	return encodeFieldModel{
		Kind:     encodeMapScalar,
		FuncName: p.ident("Append" + msgName + fieldName + "Entry"),
		FullName: fd.FullName(),
		Number:   fd.Number(),
		KeySpec:  kSpec,
		Spec:     vSpec,
	}, nil
}

func (p *planner) planDecode(md protoreflect.MessageDescriptor) {
	if p.decodeSeen[md.FullName()] {
		return
	}
	p.decodeSeen[md.FullName()] = true

	msgName := p.messageName(md)
	structName := p.ident(msgName)
	intoFn := p.ident("Decode" + msgName + "Into")
	var decodeFn string
	if p.decodeRoot[md.FullName()] {
		decodeFn = p.ident("Decode" + msgName)
	}

	dm := decodeMsgModel{
		FullName:       md.FullName(),
		StructName:     structName,
		DecodeFuncName: decodeFn,
		IntoFuncName:   intoFn,
	}
	var nested []protoreflect.MessageDescriptor

	fields := md.Fields()
	for i := range fields.Len() {
		fd := fields.Get(i)
		if !p.includeField(fd) {
			continue
		}
		fieldName := p.fieldName(fd)

		if fd.IsMap() {
			df, sub := p.planDecodeMap(fieldName, fd)
			dm.Fields = append(dm.Fields, df)
			if sub != nil {
				p.decodeEdges[md.FullName()] = append(p.decodeEdges[md.FullName()], sub.FullName())
				nested = append(nested, sub)
			}
			continue
		}

		if fd.Kind() == protoreflect.MessageKind || fd.Kind() == protoreflect.GroupKind {
			subName := p.messageName(fd.Message())
			subStruct := p.ident(subName)
			goType := subStruct
			recursive := false
			if fd.IsList() {
				goType = "[]" + subStruct
			} else if p.canReachSingular(fd.Message(), md, make(map[protoreflect.FullName]bool)) {
				recursive = true
				goType = "*" + subStruct
			}
			kind := decodeMessage
			if fd.Kind() == protoreflect.GroupKind {
				kind = decodeGroup
			}
			dm.Fields = append(dm.Fields, decodeFieldModel{
				Kind:      kind,
				FieldName: fieldName,
				FullName:  fd.FullName(),
				GoType:    goType,
				Number:    fd.Number(),
				Repeated:  fd.IsList(),
				Recursive: recursive,
				SubStruct: subStruct,
				SubIntoFn: p.ident("Decode" + subName + "Into"),
			})
			p.decodeEdges[md.FullName()] = append(p.decodeEdges[md.FullName()], fd.Message().FullName())
			nested = append(nested, fd.Message())
			continue
		}

		spec := kindSpecs[fd.Kind()]
		p.recordScalarImports(spec, true)
		goType := spec.GoType
		if fd.IsList() {
			goType = "[]" + goType
		}
		dm.Fields = append(dm.Fields, decodeFieldModel{
			Kind:      decodeScalar,
			FieldName: fieldName,
			FullName:  fd.FullName(),
			GoType:    goType,
			Number:    fd.Number(),
			Repeated:  fd.IsList(),
			Spec:      spec,
		})
	}

	p.model.DecodeMsgs = append(p.model.DecodeMsgs, dm)
	for _, sub := range nested {
		p.planDecode(sub)
	}
}

func (p *planner) planDecodeMap(
	fieldName string,
	fd protoreflect.FieldDescriptor,
) (decodeFieldModel, protoreflect.MessageDescriptor) {
	kSpec := kindSpecs[fd.MapKey().Kind()]
	valFD := fd.MapValue()
	if valFD.Kind() == protoreflect.MessageKind {
		subName := p.messageName(valFD.Message())
		subStruct := p.ident(subName)
		return decodeFieldModel{
			Kind:      decodeMapMessage,
			FieldName: fieldName,
			FullName:  fd.FullName(),
			GoType:    fmt.Sprintf("map[%s]%s", kSpec.GoType, subStruct),
			Number:    fd.Number(),
			KeySpec:   kSpec,
			SubStruct: subStruct,
			SubIntoFn: p.ident("Decode" + subName + "Into"),
		}, valFD.Message()
	}

	vSpec := kindSpecs[valFD.Kind()]
	p.recordScalarImports(vSpec, true)
	return decodeFieldModel{
		Kind:      decodeMapScalar,
		FieldName: fieldName,
		FullName:  fd.FullName(),
		GoType:    fmt.Sprintf("map[%s]%s", kSpec.GoType, vSpec.GoType),
		Number:    fd.Number(),
		KeySpec:   kSpec,
		Spec:      vSpec,
	}, nil
}

// canReachSingular reports whether target is reachable from start along
// included singular message/group fields (which would form an illegal Go
// value-type cycle unless broken by a pointer).
func (p *planner) canReachSingular(
	start, target protoreflect.MessageDescriptor,
	visited map[protoreflect.FullName]bool,
) bool {
	if start.FullName() == target.FullName() {
		return true
	}
	if visited[start.FullName()] {
		return false
	}
	visited[start.FullName()] = true

	fields := start.Fields()
	for i := range fields.Len() {
		fd := fields.Get(i)
		if !p.includeField(fd) || fd.IsList() || fd.IsMap() {
			continue
		}
		if fd.Kind() == protoreflect.MessageKind || fd.Kind() == protoreflect.GroupKind {
			if p.canReachSingular(fd.Message(), target, visited) {
				return true
			}
		}
	}
	return false
}

// hasDecodeCycle reports whether the decode message graph contains any cycle
// (including repeated and map message edges). Iterating in planned DecodeMsgs
// order keeps DFS traversal deterministic.
func hasDecodeCycle(
	msgs []decodeMsgModel,
	edges map[protoreflect.FullName][]protoreflect.FullName,
) bool {
	const (
		unvisited = 0
		visiting  = 1
		done      = 2
	)
	state := make(map[protoreflect.FullName]uint8, len(msgs))
	var dfs func(protoreflect.FullName) bool
	dfs = func(u protoreflect.FullName) bool {
		state[u] = visiting
		for _, v := range edges[u] {
			switch state[v] {
			case visiting:
				return true
			case unvisited:
				if dfs(v) {
					return true
				}
			}
		}
		state[u] = done
		return false
	}
	for i := range msgs {
		u := msgs[i].FullName
		if state[u] == unvisited && dfs(u) {
			return true
		}
	}
	return false
}

// validateModel performs a single pass over all planned declarations and struct
// fields to reject invalid Go identifiers, shadowed predeclared/imported names,
// unexported overrides under Exported mode, and name collisions.
func validateModel(m *fileModel) error {
	decls := make(map[string]protoreflect.FullName)
	claim := func(name string, owner protoreflect.FullName, hint string, userDecl bool) error {
		if !token.IsIdentifier(name) || token.IsKeyword(name) || name == "_" ||
			predeclaredUsed[name] || name == "init" ||
			(m.Package == "main" && name == "main") ||
			(m.NeedsMath && name == "math") ||
			(m.NeedsProtowire && name == "protowire") {
			return fmt.Errorf("protowiregen: invalid Go identifier %q for %s (use %s to override)", name, owner, hint)
		}
		if userDecl && m.Exported && !token.IsExported(name) {
			return fmt.Errorf("protowiregen: identifier %q for %s must be exported when Config.Exported is true (use %s to override)", name, owner, hint)
		}
		if prev, exists := decls[name]; exists {
			return fmt.Errorf("protowiregen: identifier collision on %q between %s and %s (use %s to disambiguate)", name, prev, owner, hint)
		}
		decls[name] = owner
		return nil
	}

	for _, em := range m.Enums {
		for _, v := range em.Values {
			if err := claim(v.Name, v.FullName, "Config.EnumValueName", true); err != nil {
				return err
			}
		}
	}
	for _, f := range m.EncodeFields {
		if err := claim(f.FuncName, f.FullName, "Config.MessageName or Config.FieldName", true); err != nil {
			return err
		}
		if f.Kind == encodeGroup {
			if err := claim(f.EndName, f.FullName, "Config.MessageName or Config.FieldName", true); err != nil {
				return err
			}
		}
	}
	for _, dm := range m.DecodeMsgs {
		if decoderLocalNames[dm.StructName] {
			return fmt.Errorf("protowiregen: decoded struct name %q for %s conflicts with generated local variable (use Config.MessageName to override)", dm.StructName, dm.FullName)
		}
		if err := claim(dm.StructName, dm.FullName, "Config.MessageName", true); err != nil {
			return err
		}
		if err := claim(dm.IntoFuncName, dm.FullName, "Config.MessageName", true); err != nil {
			return err
		}
		if dm.DecodeFuncName != "" {
			if err := claim(dm.DecodeFuncName, dm.FullName, "Config.MessageName", true); err != nil {
				return err
			}
		}
		if dm.DepthFuncName != "" {
			if err := claim(dm.DepthFuncName, dm.FullName, "Config.MessageName", false); err != nil {
				return err
			}
		}
		fieldDecls := make(map[string]protoreflect.FullName, len(dm.Fields))
		for _, f := range dm.Fields {
			if !token.IsIdentifier(f.FieldName) || token.IsKeyword(f.FieldName) || f.FieldName == "_" {
				return fmt.Errorf("protowiregen: invalid Go field identifier %q for %s (use Config.FieldName to override)", f.FieldName, f.FullName)
			}
			if m.Exported && !token.IsExported(f.FieldName) {
				return fmt.Errorf("protowiregen: struct field %q for %s must be exported when Config.Exported is true (use Config.FieldName to override)", f.FieldName, f.FullName)
			}
			if prev, exists := fieldDecls[f.FieldName]; exists {
				return fmt.Errorf("protowiregen: struct field collision on %q between %s and %s (use Config.FieldName to disambiguate)", f.FieldName, prev, f.FullName)
			}
			fieldDecls[f.FieldName] = f.FullName
		}
	}

	for _, h := range emittedHelpers(m.Helpers, m.Exported) {
		if err := claim(h.name, h.owner, "Config.MessageName, Config.FieldName, or Config.EnumValueName", false); err != nil {
			return err
		}
	}
	return nil
}

type helperDecl struct {
	name  string
	owner protoreflect.FullName
}

func emittedHelpers(flags helperFlags, exported bool) []helperDecl {
	var out []helperDecl
	add := func(flag helperFlags, name string) {
		if flags&flag != 0 {
			out = append(out, helperDecl{name: name, owner: protoreflect.FullName("protowiregen." + name)})
		}
	}
	add(helperEndMsg, formatIdent("EndMessage", exported))
	add(helperString, "appendString")
	add(helperOptString, "appendOptString")
	add(helperBytes, "appendBytes")
	add(helperOptBytes, "appendOptBytes")
	add(helperVarint, "appendVarint")
	add(helperOptVarint, "appendOptVarint")
	add(helperOptFixed32, "appendOptFixed32")
	add(helperOptFixed64, "appendOptFixed64")
	return out
}

// isSingleByteTag reports whether a field tag fits in one varint byte (num <= 15).
func isSingleByteTag(num protoreflect.FieldNumber) bool {
	return protowire.SizeTag(protowire.Number(num)) == 1
}
