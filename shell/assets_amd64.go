package shell

import _ "embed"

// The guest's read-only root: Debian for the host's processor, whose programs
// Roomette runs fastest. assets/build.sh builds it with Docker from the
// Dockerfile there and compresses it. The guest gets the image's bytes; what
// it reads is decompressed here, from the executable. The kernel is the one
// Roomette embeds, and runs programs of both processors.
//
//go:embed assets/debian-amd64.erofs.zst
var debianImage string
