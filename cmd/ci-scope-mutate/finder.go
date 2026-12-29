// Finds the places to change in the syntax tree of one file.
package main

import (
	"go/ast"
	"go/token"
	"strconv"
	"strings"
)

var flipped = map[token.Token]string{
	token.EQL: "!=", token.NEQ: "==", token.LSS: ">=", token.GEQ: "<", token.GTR: "<=", token.LEQ: ">",
}

type finder struct {
	fset  *token.FileSet
	file  *source
	types *typeScope
	sites []site
}

// walk looks through root, whose return statements return results. names are those of the outermost function.
func (f *finder) walk(root ast.Node, results *ast.FieldList, names *localNames) {
	ast.Inspect(root, func(node ast.Node) bool {
		switch node := node.(type) {
		case *ast.FuncDecl:
			if node.Body != nil {
				inside := namesIn(node)
				f.walk(node.Body, node.Type.Results, &inside)
			}
			return false
		case *ast.FuncLit:
			inside := names
			if inside == nil {
				found := namesIn(node)
				inside = &found
			}
			f.walk(node.Body, node.Type.Results, inside)
			return false
		case *ast.BinaryExpr:
			if operator, ok := flipped[node.Op]; ok && f.oneLine(node) {
				f.add(comparison, node.OpPos, node.OpPos+token.Pos(len(node.Op.String())), operator)
			}
		case *ast.IfStmt:
			f.negate(node.Cond)
		case *ast.ForStmt:
			f.negate(node.Cond)
		case *ast.Ident:
			if swapped := map[string]string{"true": "false", "false": "true"}[node.Name]; swapped != "" {
				f.add(boolean, node.Pos(), node.End(), swapped)
			}
		case *ast.ReturnStmt:
			f.drop(node, results, names)
		}
		return true
	})
}

func (f *finder) add(kind string, start, end token.Pos, text string) {
	from := f.fset.PositionFor(start, false)
	f.sites = append(f.sites, site{f.file, from.Line, kind, from.Offset, f.fset.PositionFor(end, false).Offset, text, ""})
}

// oneLine: like mutate.py, only a place inside one line is changed, so before and after show the whole change.
func (f *finder) oneLine(node ast.Node) bool {
	return f.fset.PositionFor(node.Pos(), false).Line == f.fset.PositionFor(node.End(), false).Line
}

func (f *finder) textOf(node ast.Node) string {
	return f.file.text[f.fset.PositionFor(node.Pos(), false).Offset:f.fset.PositionFor(node.End(), false).Offset]
}

func (f *finder) negate(cond ast.Expr) {
	if cond == nil || !f.oneLine(cond) {
		return
	}
	if text := f.textOf(cond); text != "true" && text != "false" { // the swap of true and false is that change
		f.add(condition, cond.Pos(), cond.End(), "!("+text+")")
	}
}

// drop replaces each returned value by the zero value of its type, or a call that gives all of them by all zeros.
func (f *finder) drop(statement *ast.ReturnStmt, results *ast.FieldList, names *localNames) {
	var types []ast.Expr
	if results != nil {
		for _, field := range results.List {
			for range max(1, len(field.Names)) {
				types = append(types, field.Type)
			}
		}
	}
	values := statement.Results
	if len(values) == 1 && len(types) > 1 {
		if f.oneLine(values[0]) {
			f.addZeros(values[0], types, names)
		}
		return
	}
	if len(values) != len(types) {
		return // a bare return, or code that does not compile
	}
	for i, value := range values {
		if f.oneLine(value) && !unchanged(value, f.textOf(value), f.form(types[i], names)) {
			f.addZeros(value, types[i:i+1], names)
		}
	}
}

func (f *finder) addZeros(value ast.Expr, types []ast.Expr, names *localNames) {
	zeros, tail := make([]string, 0, len(types)), ""
	for i, of := range types {
		zero, helper := f.zero(of, names, "ciScopeMutateZero"+strconv.Itoa(i))
		zeros, tail = append(zeros, zero), tail+helper
	}
	f.add(returned, value.Pos(), value.End(), strings.Join(zeros, ", "))
	f.sites[len(f.sites)-1].tail = tail
}

func (f *finder) form(of ast.Expr, names *localNames) string {
	if names.local(of) {
		return unknown
	}
	return f.types.form(of)
}

// zero is the zero value of a type, written as text in the source. Where a variable hides the type's name, a function
// at the end of the file gives the value.
func (f *finder) zero(of ast.Expr, names *localNames, helper string) (string, string) {
	form, text := f.form(of, names), f.textOf(of)
	if form != composite && form != unknown {
		return form, ""
	}
	hidden := mentions(of, names.values) || form == unknown && names.values["new"]
	switch {
	case hidden && !mentions(of, names.types):
		return helper + "()", "\nfunc " + helper + "() (zero " + text + ") { return }\n"
	case form == composite:
		return text + "{}", ""
	default:
		return "*new(" + text + ")", ""
	}
}

// unchanged: replacing the value by its zero value would change nothing, or do what the swap of true does already.
func unchanged(value ast.Expr, text, form string) bool {
	switch text {
	case "nil":
		return true
	case "0", `""`, "``", "false", "true":
		return form != "nil" // in an interface these are values, not its zero
	}
	literal, ok := value.(*ast.CompositeLit)
	return ok && len(literal.Elts) == 0 && form == composite
}
