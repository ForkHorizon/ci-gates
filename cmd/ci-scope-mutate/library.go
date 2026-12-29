// The types declared in a package and in those it imports.
package main

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path"
	"path/filepath"
	"strconv"
)

// library looks types up in the imported packages. Each is read when a type of it is first needed.
type library struct {
	packages map[string]listed
	read     map[string]map[string]declared
}

// scope adds the types of a file to own, those of its package, and gives the scope of the file.
func (l *library) scope(file *ast.File, own map[string]declared) *typeScope {
	scope := &typeScope{own, map[string]string{}, l}
	for _, spec := range file.Imports {
		imported, err := strconv.Unquote(spec.Path.Value)
		if err != nil {
			continue
		}
		name := path.Base(imported)
		if found, ok := l.packages[imported]; ok {
			name = found.Name
		}
		if spec.Name != nil {
			name = spec.Name.Name
		}
		scope.imports[name] = imported
	}
	for _, declaration := range file.Decls {
		group, ok := declaration.(*ast.GenDecl)
		if !ok {
			continue
		}
		for _, spec := range group.Specs {
			if spec, ok := spec.(*ast.TypeSpec); ok {
				own[spec.Name.Name] = declared{spec.Type, scope}
			}
		}
	}
	return scope
}

// types are the top-level types of an imported package; none when it cannot be read.
func (l *library) types(imported string) map[string]declared {
	if types, ok := l.read[imported]; ok {
		return types
	}
	types := map[string]declared{}
	l.read[imported] = types
	found := l.packages[imported]
	for _, name := range found.files() {
		file := filepath.Join(found.Dir, name)
		text, err := os.ReadFile(file)
		if err != nil {
			continue
		}
		if tree, err := parser.ParseFile(token.NewFileSet(), file, text, parser.SkipObjectResolution); err == nil {
			l.scope(tree, types)
		}
	}
	return types
}
