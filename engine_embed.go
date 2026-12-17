//go:build !noengine

package main

import _ "embed"

// The llama.cpp server for this OS, built by build/build-engine.sh.
//
//go:embed engine/engine.zip
var engineZip []byte
