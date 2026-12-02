package cmd

import "os"

// lockDrawer only opens the file: the drawers are Linux layer-shell panels.
func lockDrawer(path string) (*os.File, error) {
	return os.OpenFile(path, os.O_CREATE|os.O_WRONLY, 0o600)
}
