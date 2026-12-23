//go:build !windows

package prepare

// systemFile is for Windows alone: no other system has the runtime that reads
// the attribute.
func systemFile(string) error {
	return nil
}
