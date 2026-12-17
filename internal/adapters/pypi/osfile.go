package pypi

import "os"

func openOSFile(p string) (*os.File, error) {
	return os.Open(p)
}
