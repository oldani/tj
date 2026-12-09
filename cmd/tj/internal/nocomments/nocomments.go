package nocomments

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"strings"
)

type Violation struct {
	Pos token.Position
}

func (v Violation) String() string {
	return fmt.Sprintf("%s:%d:%d: comments are not allowed", v.Pos.Filename, v.Pos.Line, v.Pos.Column)
}

var allowedPrefixes = []string{"//go:", "//nolint:"}

func Check(root string) ([]Violation, error) {
	fset := token.NewFileSet()
	var found []Violation
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if path != root && skipDir(d.Name()) {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, ".go") {
			return nil
		}
		f, err := parser.ParseFile(fset, path, nil, parser.ParseComments|parser.SkipObjectResolution)
		if err != nil {
			return err
		}
		if ast.IsGenerated(f) {
			return nil
		}
		for _, g := range f.Comments {
			for _, c := range g.List {
				if !allowed(c.Text) {
					found = append(found, Violation{Pos: fset.Position(c.Slash)})
				}
			}
		}
		return nil
	})
	return found, err
}

func skipDir(name string) bool {
	switch name {
	case "vendor", "node_modules", "testdata":
		return true
	}
	return strings.HasPrefix(name, ".") || strings.HasPrefix(name, "_")
}

func allowed(text string) bool {
	for _, p := range allowedPrefixes {
		if strings.HasPrefix(text, p) {
			return true
		}
	}
	return false
}
