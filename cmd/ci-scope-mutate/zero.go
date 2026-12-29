// The zero value of a returned type, written as source text.
package main

import (
	"go/ast"
)

// Forms of a zero value that are not literals.
const (
	composite = "{}" // T{}
	unknown   = "?"  // a type parameter, or a type that cannot be looked up: *new(T) is the zero value of any type
)

var builtinZeros = map[string]string{
	"bool": "false", "string": `""`, "error": "nil", "any": "nil",
	"int": "0", "int8": "0", "int16": "0", "int32": "0", "int64": "0", "rune": "0", "byte": "0",
	"uint": "0", "uint8": "0", "uint16": "0", "uint32": "0", "uint64": "0", "uintptr": "0",
	"float32": "0", "float64": "0", "complex64": "0", "complex128": "0",
}

// typeScope is where a file's type names are looked up: the package's own types and the file's imports.
type typeScope struct {
	own     map[string]declared
	imports map[string]string // path by the name used in the file
	library *library
}

// declared is a top-level type: what it is declared as, and the names that uses.
type declared struct {
	as ast.Expr
	in *typeScope
}

// form is the zero value of a type as a literal, or composite or unknown.
func (s *typeScope) form(of ast.Expr) string {
	switch of := of.(type) {
	case *ast.ParenExpr:
		return s.form(of.X)
	case *ast.StarExpr, *ast.MapType, *ast.ChanType, *ast.FuncType, *ast.InterfaceType:
		return "nil"
	case *ast.ArrayType:
		if of.Len == nil {
			return "nil"
		}
		return composite
	case *ast.StructType:
		return composite
	case *ast.IndexExpr: // a generic type
		return s.form(of.X)
	case *ast.IndexListExpr:
		return s.form(of.X)
	case *ast.SelectorExpr:
		if from, ok := of.X.(*ast.Ident); ok {
			if found, ok := s.library.types(s.imports[from.Name])[of.Sel.Name]; ok {
				return found.in.form(found.as)
			}
		}
	case *ast.Ident:
		if found, ok := s.own[of.Name]; ok {
			return found.in.form(found.as)
		}
		if literal, ok := builtinZeros[of.Name]; ok {
			return literal
		}
	}
	return unknown
}
