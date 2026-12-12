//go:build !windows

package core

// longComponentName has no counterpart outside Windows: an 8.3 alias is a
// Windows feature, and every other platform lists the name the entry has.
func longComponentName(dir, want string) (string, bool) {
	return "", false
}
