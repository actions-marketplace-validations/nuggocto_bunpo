// Package atomicfile replaces files within the caller's root.
package atomicfile

import (
	"fmt"
	"os"
)

// Write syncs a temporary file before renaming it over name. The caller
// supplies a random suffix so queue runs can use their injected entropy.
func Write(root *os.Root, name, suffix string, data []byte) (err error) {
	tmp := fmt.Sprintf(".%s.%s.tmp", name, suffix)
	f, err := root.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		return err
	}
	defer func() {
		if err != nil {
			f.Close()
			root.Remove(tmp)
		}
	}()

	if _, err = f.Write(data); err != nil {
		return err
	}

	if err = f.Sync(); err != nil {
		return err
	}

	if err = f.Close(); err != nil {
		return err
	}

	return root.Rename(tmp, name)
}
