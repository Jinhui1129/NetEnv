// Package guard embeds the proxy policy for existing guard images.
package guard

import _ "embed"

//go:embed guard.sh
var Script string

//go:embed Dockerfile
var Dockerfile string
