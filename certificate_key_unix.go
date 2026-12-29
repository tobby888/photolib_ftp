//go:build !windows

package main

import "os"

// Owner-only or a dedicated read-only group/ACL. Caddy may own the file.
func privateKeyAccessOK(_ *os.File, info os.FileInfo) bool {
	return info.Mode().Perm()&0137 == 0
}
