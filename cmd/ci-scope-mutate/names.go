// The names inside a function that change what a type's name means there.
package main

import (
	"go/ast"
	"go/token"
)

// localNames are the names a function declares that change what a type's name means inside it.
type localNames struct {
	types  map[string]bool // type parameters and types of its own
	values map[string]bool // parameters, results and variables: they hide a type of the same name
}

// namesIn finds them anywhere in the function. A name that is declared later or in another block counts too: then
// the zero value is only written in a longer way than needed.
func namesIn(function ast.Node) localNames {
	names := localNames{map[string]bool{}, map[string]bool{}}
	note := func(set map[string]bool, found ...ast.Expr) {
		for _, one := range found {
			if name, ok := one.(*ast.Ident); ok {
				set[name.Name] = true
			}
		}
	}
	ast.Inspect(function, func(node ast.Node) bool {
		switch node := node.(type) {
		case *ast.FuncDecl:
			note(names.values, fieldNames(node.Recv)...)
			if node.Recv != nil {
				note(names.types, typeArguments(node.Recv.List[0].Type)...)
			}
		case *ast.FuncType:
			note(names.types, fieldNames(node.TypeParams)...)
			note(names.values, fieldNames(node.Params)...)
			note(names.values, fieldNames(node.Results)...)
		case *ast.TypeSpec:
			note(names.types, node.Name)
		case *ast.AssignStmt:
			if node.Tok == token.DEFINE {
				note(names.values, node.Lhs...)
			}
		case *ast.RangeStmt:
			if node.Tok == token.DEFINE {
				note(names.values, node.Key, node.Value)
			}
		case *ast.ValueSpec:
			for _, name := range node.Names {
				note(names.values, name)
			}
		}
		return true
	})
	return names
}

func fieldNames(fields *ast.FieldList) []ast.Expr {
	var names []ast.Expr
	if fields != nil {
		for _, field := range fields.List {
			for _, name := range field.Names {
				names = append(names, name)
			}
		}
	}
	return names
}

// typeArguments are K and V of a receiver *Map[K, V].
func typeArguments(of ast.Expr) []ast.Expr {
	switch of := of.(type) {
	case *ast.ParenExpr:
		return typeArguments(of.X)
	case *ast.StarExpr:
		return typeArguments(of.X)
	case *ast.IndexExpr:
		return []ast.Expr{of.Index}
	case *ast.IndexListExpr:
		return of.Indices
	}
	return nil
}

// local: the type is one of the function's own type parameters or types. Nothing outside knows it.
func (n localNames) local(of ast.Expr) bool {
	switch of := of.(type) {
	case *ast.ParenExpr:
		return n.local(of.X)
	case *ast.IndexExpr:
		return n.local(of.X)
	case *ast.IndexListExpr:
		return n.local(of.X)
	case *ast.Ident:
		return n.types[of.Name]
	}
	return false
}

// mentions: a name in the type is one of the set.
func mentions(of ast.Expr, set map[string]bool) bool {
	found := false
	ast.Inspect(of, func(node ast.Node) bool {
		if name, ok := node.(*ast.Ident); ok {
			found = found || set[name.Name]
		}
		return !found
	})
	return found
}
