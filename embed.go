// Package aster holds the files that ship inside the aster binary. It sits at the root of the repository because
// the go:embed directive cannot reach parent folders.
package aster

import "embed"

// Toolchain holds std/ and runtime/. The compiler unpacks them into the cache when it finds no copy on disk, so the
// aster binary works on its own.
//
//go:embed std runtime
var Toolchain embed.FS
