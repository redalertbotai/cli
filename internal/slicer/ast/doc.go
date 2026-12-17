// Package ast hosts the Tree-sitter binding (CGO) used by the slicer.
//
// It is the only package in the module allowed to import
// github.com/smacker/go-tree-sitter or its grammar packages. The rest of the
// slicer and the domain layer stay free of C dependencies.
package ast
