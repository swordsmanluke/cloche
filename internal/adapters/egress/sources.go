package egress

import "embed"

// Sources are the files of this package that are built into the network
// sidecar image. The daemon writes them out, checks them against the checksums
// compiled into it and builds the image from them; see internal/sidecar.
//
//go:embed egress.go record.go dns.go
var Sources embed.FS
