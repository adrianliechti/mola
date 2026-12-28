//go:build !amd64

package shell

import _ "embed"

// The guest's root for ARM64 hosts, see assets_amd64.go.
//
//go:embed assets/debian-arm64.erofs.zst
var debianImage string
