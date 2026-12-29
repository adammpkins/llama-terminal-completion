package repomap

import (
	"strings"
	"sync"
	"unicode"
	"unicode/utf8"

	ts "github.com/odvcencio/gotreesitter"
	gc "github.com/odvcencio/gotreesitter/grammars/c"
	gcpp "github.com/odvcencio/gotreesitter/grammars/cpp"
	ggo "github.com/odvcencio/gotreesitter/grammars/go"
	gj "github.com/odvcencio/gotreesitter/grammars/java"
	gjs "github.com/odvcencio/gotreesitter/grammars/javascript"
	gphp "github.com/odvcencio/gotreesitter/grammars/php"
	gpy "github.com/odvcencio/gotreesitter/grammars/python"
	grb "github.com/odvcencio/gotreesitter/grammars/ruby"
	grs "github.com/odvcencio/gotreesitter/grammars/rust"
	gtsx "github.com/odvcencio/gotreesitter/grammars/tsx"
	gts "github.com/odvcencio/gotreesitter/grammars/typescript"
)

// maxDisplayBytes caps one definition's signature text.
const maxDisplayBytes = 160

// langSpec describes one supported source language: how to build its
// tree-sitter language, which tag query to run, and whether signatures
// end at the line end (Python and Ruby have no opening brace).
type langSpec struct {
	id  string
	eol bool
	l   func() *ts.Language
	q   string
}

// langIndex maps a lower-case file extension to its language box.
var langIndex = map[string]int{
	".go":   langGo,
	".py":   langPy,
	".js":   langJS,
	".jsx":  langJS,
	".mjs":  langJS,
	".cjs":  langJS,
	".ts":   langTS,
	".mts":  langTS,
	".cts":  langTS,
	".tsx":  langTSX,
	".java": langJava,
	".c":    langC,
	".h":    langC,
	".cc":   langCPP,
	".cpp":  langCPP,
	".cxx":  langCPP,
	".hpp":  langCPP,
	".hh":   langCPP,
	".rs":   langRS,
	".php":  langPHP,
	".rb":   langRB,
}

const (
	langGo = iota
	langPy
	langJS
	langTS
	langTSX
	langJava
	langC
	langCPP
	langRS
	langPHP
	langRB
	langCount
)

var langSpecs = [langCount]langSpec{
	langGo: {id: "go", l: ggo.Language, q: strings.Join([]string{
		"(function_declaration name: (identifier) @name) @definition.function",
		"(method_declaration name: (field_identifier) @name) @definition.method",
		"(type_spec name: (type_identifier) @name type: (struct_type)) @definition.struct",
		"(type_spec name: (type_identifier) @name type: (interface_type)) @definition.interface",
		"(type_spec name: (type_identifier) @name type: [(type_identifier) (qualified_type) (generic_type) (pointer_type) (array_type) (slice_type) (map_type) (channel_type) (function_type) (parenthesized_type)]) @definition.type",
		"(type_alias name: (type_identifier) @name) @definition.type",
		"(method_elem name: (field_identifier) @name) @definition.method",
		"(call_expression function: (identifier) @name) @reference.call",
		"(call_expression function: (selector_expression field: (field_identifier) @name)) @reference.call",
		"(pointer_type (type_identifier) @name) @reference.type",
		"(generic_type (type_identifier) @name) @reference.type",
		"(qualified_type (type_identifier) @name) @reference.type",
		"(composite_literal (type_identifier) @name) @reference.type",
		"(map_type (type_identifier) @name) @reference.type",
		"(slice_type (type_identifier) @name) @reference.type",
		"(field_declaration (type_identifier) @name) @reference.type",
	}, "\n")},
	langPy: {id: "python", eol: true, l: gpy.Language, q: strings.Join([]string{
		"(function_definition (identifier) @name) @definition.function",
		"(class_definition (identifier) @name) @definition.class",
		"(call (identifier) @name) @reference.call",
		"(call (attribute (identifier) @name)) @reference.call",
		"(attribute (identifier) @name) @reference.read",
		"(typed_parameter (type (identifier) @name)) @reference.type",
		"(function_definition (type (identifier) @name)) @reference.type",
	}, "\n")},
	langJS: {id: "javascript", l: gjs.Language, q: strings.Join([]string{
		"(function_declaration (identifier) @name) @definition.function",
		"(method_definition (property_identifier) @name) @definition.method",
		"(class_declaration (identifier) @name) @definition.class",
		"(call_expression (identifier) @name) @reference.call",
		"(call_expression (member_expression (property_identifier) @name)) @reference.call",
		"(member_expression (property_identifier) @name) @reference.read",
		"(new_expression (identifier) @name) @reference.call",
		"(class_heritage (identifier) @name) @reference.type",
	}, "\n")},
	langTS: {id: "typescript", l: gts.Language, q: strings.Join([]string{
		"(function_declaration (identifier) @name) @definition.function",
		"(method_definition (property_identifier) @name) @definition.method",
		"(class_declaration (type_identifier) @name) @definition.class",
		"(interface_declaration (type_identifier) @name) @definition.interface",
		"(enum_declaration (identifier) @name) @definition.enum",
		"(type_alias_declaration (type_identifier) @name) @definition.type",
		"(call_expression (identifier) @name) @reference.call",
		"(call_expression (member_expression (property_identifier) @name)) @reference.call",
		"(member_expression (property_identifier) @name) @reference.read",
		"(new_expression (identifier) @name) @reference.call",
		"(type_annotation (type_identifier) @name) @reference.type",
		"(nested_type_identifier (identifier) . (type_identifier) @name) @reference.type",
		"(extends_clause (identifier) @name) @reference.type",
		"(implements_clause (type_identifier) @name) @reference.type",
	}, "\n")},
	langTSX: {id: "tsx", l: gtsx.Language, q: strings.Join([]string{
		"(function_declaration (identifier) @name) @definition.function",
		"(method_definition (property_identifier) @name) @definition.method",
		"(class_declaration (type_identifier) @name) @definition.class",
		"(interface_declaration (type_identifier) @name) @definition.interface",
		"(enum_declaration (identifier) @name) @definition.enum",
		"(type_alias_declaration (type_identifier) @name) @definition.type",
		"(call_expression (identifier) @name) @reference.call",
		"(call_expression (member_expression (property_identifier) @name)) @reference.call",
		"(member_expression (property_identifier) @name) @reference.read",
		"(new_expression (identifier) @name) @reference.call",
		"(type_annotation (type_identifier) @name) @reference.type",
		"(nested_type_identifier (identifier) . (type_identifier) @name) @reference.type",
		"(extends_clause (identifier) @name) @reference.type",
		"(implements_clause (type_identifier) @name) @reference.type",
		"(jsx_opening_element (identifier) @name) @reference.call",
		"(jsx_self_closing_element (identifier) @name) @reference.call",
	}, "\n")},
	langJava: {id: "java", l: gj.Language, q: strings.Join([]string{
		"(class_declaration (identifier) @name) @definition.class",
		"(interface_declaration (identifier) @name) @definition.interface",
		"(enum_declaration (identifier) @name) @definition.enum",
		"(method_declaration (identifier) @name) @definition.method",
		"(method_invocation (identifier) @name) @reference.call",
		"(object_creation_expression (type_identifier) @name) @reference.call",
		"(scoped_type_identifier (type_identifier) @name) @reference.type",
	}, "\n")},
	langC: {id: "c", l: gc.Language, q: strings.Join([]string{
		"(function_definition (function_declarator (identifier) @name)) @definition.function",
		"(struct_specifier (type_identifier) @name) @definition.struct",
		"(union_specifier (type_identifier) @name) @definition.struct",
		"(enum_specifier (type_identifier) @name) @definition.enum",
		"(type_definition (type_identifier) @name) @definition.type",
		"(call_expression (identifier) @name) @reference.call",
		"(call_expression (field_expression (field_identifier) @name)) @reference.call",
		"(cast_expression (type_descriptor (type_identifier) @name)) @reference.type",
	}, "\n")},
	langCPP: {id: "cpp", l: gcpp.Language, q: strings.Join([]string{
		"(function_definition (function_declarator (identifier) @name)) @definition.function",
		"(function_definition (function_declarator (field_identifier) @name)) @definition.function",
		"(class_specifier (type_identifier) @name) @definition.class",
		"(struct_specifier (type_identifier) @name) @definition.struct",
		"(enum_specifier (type_identifier) @name) @definition.enum",
		"(namespace_definition (namespace_identifier) @name) @definition.module",
		"(call_expression (identifier) @name) @reference.call",
		"(call_expression (field_expression (field_identifier) @name)) @reference.call",
		"(qualified_identifier (type_identifier) @name) @reference.type",
	}, "\n")},
	langRS: {id: "rust", l: grs.Language, q: strings.Join([]string{
		"(function_item (identifier) @name) @definition.function",
		"(struct_item (type_identifier) @name) @definition.struct",
		"(trait_item (type_identifier) @name) @definition.trait",
		"(enum_item (type_identifier) @name) @definition.enum",
		"(mod_item (identifier) @name) @definition.module",
		"(type_item (type_identifier) @name) @definition.type",
		"(call_expression (identifier) @name) @reference.call",
		"(call_expression (field_expression (field_identifier) @name)) @reference.call",
		"(call_expression (scoped_identifier (identifier) @name)) @reference.call",
		"(generic_type (type_identifier) @name) @reference.type",
		"(function_item (type_identifier) @name) @reference.type",
		"(scoped_identifier (identifier) @name) @reference.read",
	}, "\n")},
	langPHP: {id: "php", l: gphp.Language, q: strings.Join([]string{
		"(function_definition (name) @name) @definition.function",
		"(method_declaration (name) @name) @definition.method",
		"(class_declaration (name) @name) @definition.class",
		"(interface_declaration (name) @name) @definition.interface",
		"(trait_declaration (name) @name) @definition.trait",
		"(enum_declaration (name) @name) @definition.enum",
		"(function_call_expression (name) @name) @reference.call",
		"(member_call_expression (name) @name) @reference.call",
		"(object_creation_expression (name) @name) @reference.call",
		"(scoped_call_expression (name) @name) @reference.call",
		"(simple_parameter (named_type (name) @name)) @reference.type",
	}, "\n")},
	langRB: {id: "ruby", eol: true, l: grb.Language, q: strings.Join([]string{
		"(class (constant) @name) @definition.class",
		"(module (constant) @name) @definition.module",
		"(method (identifier) @name) @definition.method",
		"(singleton_method (identifier) @name) @definition.method",
		"(call (identifier) @name) @reference.call",
		"(call (constant) @name) @reference.type",
	}, "\n")},
}

// langBox is one language's parser and tagger. Neither may be used by two
// goroutines at once.
type langBox struct {
	parser *ts.Parser
	tagger *ts.Tagger
}

// langPools keeps idle boxes: building one means compiling its query.
var langPools [langCount]sync.Pool

// newLangBox builds a box. A query that does not compile leaves the tagger
// nil, so the language simply yields no tags.
func newLangBox(i int) *langBox {
	spec := &langSpecs[i]
	b := &langBox{parser: ts.NewParser(spec.l())}
	b.tagger, _ = ts.NewTagger(spec.l(), spec.q)
	return b
}

// tags parses src and returns its tags. A grammar panic on one odd file
// must not end the program, so panics are recovered per file and treated
// as having no tags. Files with syntax errors still yield whatever tags
// were found: a partial tree is tagged directly, and only when parsing
// fails outright does the lenient strict path re-parse the source.
func (b *langBox) tags(src []byte) (out []ts.Tag) {
	if b.tagger == nil || b.parser == nil {
		return nil
	}
	defer func() {
		if recover() != nil {
			out = nil
		}
	}()
	tree, err := b.parser.Parse(src)
	if err == nil && tree != nil && tree.RootNode() != nil {
		return b.tagger.TagTree(tree)
	}
	tags, _ := b.tagger.TagStrict(src)
	return tags
}

// tagFile extracts the definitions and reference counts of one file.
func tagFile(i int, src []byte) ([]fileDef, map[string]int) {
	box, ok := langPools[i].Get().(*langBox)
	if !ok {
		box = newLangBox(i)
	}
	tags := box.tags(src)
	langPools[i].Put(box)
	var defs []ts.Tag
	refs := map[string]int{}
	for _, t := range tags {
		if strings.HasPrefix(t.Kind, "definition.") {
			defs = append(defs, t)
		} else {
			refs[t.Name]++
		}
	}
	nest := nestings(defs)
	out := make([]fileDef, 0, len(defs))
	for k, t := range defs {
		out = append(out, fileDef{
			name:  t.Name,
			row:   int(t.Range.StartPoint.Row),
			start: int(t.Range.StartByte),
			text:  displayText(src, t, langSpecs[i].eol, nest[k]),
		})
	}
	return out, refs
}

// nestings reports, for each definition, how many other definitions in the
// same file strictly enclose it.
func nestings(defs []ts.Tag) []int {
	n := make([]int, len(defs))
	for i := range defs {
		for j := range defs {
			if i == j {
				continue
			}
			if defs[j].Range.StartByte < defs[i].Range.StartByte &&
				defs[i].Range.EndByte <= defs[j].Range.EndByte {
				n[i]++
			}
		}
	}
	return n
}

// displayText renders a definition's signature: from the start of the line
// where the node starts to the body's opening brace (or the end of the
// line for brace-less languages), whitespace collapsed, capped at
// maxDisplayBytes, indented two spaces per enclosing definition.
func displayText(src []byte, t ts.Tag, eol bool, nesting int) string {
	start := int(t.Range.StartByte)
	lineStart := start
	for lineStart > 0 && src[lineStart-1] != '\n' {
		lineStart--
	}
	end := start
	for end < len(src) && src[end] != '\n' {
		end++
	}
	if !eol {
		// Cut at the body's opening brace, if the signature has one.
		from := int(t.NameRange.EndByte)
		if from > end {
			from = end
		}
		stop := int(t.Range.EndByte)
		if stop > len(src) {
			stop = len(src)
		}
		for i := from; i < stop; i++ {
			if src[i] == '{' {
				end = i
				break
			}
		}
	}
	var b strings.Builder
	prevSpace := true // leading indentation is replaced by the nesting indent
	for _, r := range string(src[lineStart:end]) {
		if r == '\r' || unicode.IsSpace(r) {
			if !prevSpace {
				b.WriteByte(' ')
				prevSpace = true
			}
		} else {
			b.WriteRune(r)
			prevSpace = false
		}
	}
	s := strings.TrimRight(b.String(), " ")
	if len(s) > maxDisplayBytes {
		cut := maxDisplayBytes
		for cut > 0 && !utf8.RuneStart(s[cut]) {
			cut--
		}
		s = s[:cut]
	}
	return strings.Repeat("  ", nesting) + s
}
