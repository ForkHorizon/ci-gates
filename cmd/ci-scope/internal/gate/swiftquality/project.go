// Finds what to build: an Xcode workspace or project and its scheme, or a Swift package.
package swiftquality

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"
)

const (
	swiftPackage   = "spm"
	xcodeWorkspace = "xcode-workspace"
	xcodeProject   = "xcode-project"
)

// project is what the tools are told; a Swift package has a kind only.
type project struct{ kind, path, scheme, destination, configuration string }

// detectProject takes the workspace or the project of the settings, else the only one in the root folder.
func (g *gate) detectProject() (project, error) {
	if err := g.developerDir(); err != nil {
		return project{}, err
	}
	for _, kind := range []string{xcodeWorkspace, xcodeProject} {
		name := strings.Replace(kind, "-", "_", 1)
		if path := g.stripped(name); path != "" {
			if full := joinPath(g.root, path); !exists(full) {
				return project{}, g.fail(name + " points to a missing path: " + full)
			}
			return g.xcode(kind, path)
		}
	}
	workspaces, projects := g.folders(".xcworkspace"), g.folders(".xcodeproj")
	switch {
	case len(workspaces) == 1:
		return g.xcode(xcodeWorkspace, workspaces[0])
	case len(projects) == 1:
		return g.xcode(xcodeProject, projects[0])
	case len(workspaces)+len(projects) > 1:
		return project{}, g.fail("Multiple Xcode projects/workspaces found. Set xcode_workspace or xcode_project in .swift-quality-gate.json.")
	case exists(joinPath(g.root, "Package.swift")):
		return project{kind: swiftPackage}, nil
	}
	return project{}, g.fail("No SwiftPM package or root Xcode project/workspace found.")
}

// folders are the folders in the root whose name ends so.
func (g *gate) folders(ending string) []string {
	entries, _ := os.ReadDir(g.root) // a root that is not there has none
	var found []string
	for _, entry := range entries {
		if info, err := os.Stat(filepath.Join(g.root, entry.Name())); err == nil && info.IsDir() && strings.HasSuffix(entry.Name(), ending) {
			found = append(found, entry.Name())
		}
	}
	return found
}

func (g *gate) xcode(kind, path string) (project, error) {
	found := project{kind: kind, path: path, scheme: g.stripped("xcode_scheme"), destination: g.setting("xcode_destination"),
		configuration: g.setting("xcode_configuration")}
	if found.configuration == "" {
		found.configuration = "Debug"
	}
	var err error
	if found.scheme == "" {
		found.scheme, err = g.detectScheme(strings.TrimPrefix(kind, "xcode-"), path)
	}
	return found, err
}

// detectScheme is the only shared scheme of a workspace or a project.
func (g *gate) detectScheme(container, path string) (string, error) {
	code, stdout, stderr, err := g.capture(g.root, "xcodebuild", "-list", "-json", "-"+container, path)
	if err != nil {
		return "", err
	}
	if !utf8.ValidString(stdout) || !utf8.ValidString(stderr) {
		return "", fmt.Errorf("xcodebuild -list: %w", errNotUTF8)
	}
	if code != 0 {
		return "", g.fail(orElse(newlines(stdout+stderr), "Unable to inspect schemes for "+path+"."))
	}
	value, err := parseJSON(newlines(stdout))
	var invalid syntaxError
	if errors.As(err, &invalid) {
		return "", g.fail("Unable to parse xcodebuild scheme list for " + path + ".")
	}
	if err != nil {
		return "", err
	}
	schemes, err := schemesIn(value, container)
	switch {
	case err != nil:
		return "", fmt.Errorf("the scheme list of %s: %w", path, err)
	case len(schemes) == 1:
		return text(schemes[0]), nil
	case len(schemes) == 0:
		return "", g.fail("No shared schemes found for " + path + ". Set xcode_scheme in .swift-quality-gate.json.")
	}
	names := make([]string, len(schemes))
	for index, scheme := range schemes {
		names[index] = text(scheme)
	}
	return "", g.fail("Multiple schemes found for " + path + ": " + strings.Join(names, ", ") + ". Set xcode_scheme in .swift-quality-gate.json.")
}

// schemesIn reads {"<container>": {"schemes": [...]}}, where either may be missing. Another form is an error.
func schemesIn(value any, container string) ([]any, error) {
	for _, name := range []string{container, "schemes"} {
		outer, isObject := value.(*object)
		if !isObject {
			return nil, errors.New(repr(value) + " is not an object")
		}
		inner, known := outer.values[name]
		if !known {
			return nil, nil
		}
		value = inner
	}
	if single, isObject := value.(*object); isObject && len(single.names) == 1 {
		return nil, errors.New(repr(value) + " is not a list")
	}
	return list(value)
}

// xcodebuildCommand keeps DerivedData in the checkout's .build: the agent's disk guard counts it and git clean removes it.
func xcodebuildCommand(found project, root string) []string {
	argv := []string{"xcodebuild", "-derivedDataPath", joinPath(realPath("/", root), ".build/DerivedData")}
	if found.kind == xcodeWorkspace {
		argv = append(argv, "-workspace", found.path)
	} else {
		argv = append(argv, "-project", found.path)
	}
	argv = append(argv, "-scheme", found.scheme)
	if found.configuration != "" {
		argv = append(argv, "-configuration", found.configuration)
	}
	if found.destination != "" {
		argv = append(argv, "-destination", found.destination)
	}
	return append(argv, "CODE_SIGNING_ALLOWED=NO")
}
