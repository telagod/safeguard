//go:build !unix

package localfiles

import "os"

// Non-Unix staging inherits the protected data directory's ACL.
func PrivateDirectory(info os.FileInfo) bool { return info.IsDir() && info.Mode()&os.ModeSymlink == 0 }
